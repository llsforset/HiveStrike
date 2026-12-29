package egress

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

var commandName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// DefaultForwardCommands lists raw-socket scanners that ignore HTTP/SOCKS
// proxy variables and benefit from transparent jump-host execution.
var DefaultForwardCommands = []string{
	"nmap", "masscan", "naabu", "zmap", "rustscan", "nping", "hping3", "ping",
}

// ParseCommands normalizes and validates a forwarding command list.
func ParseCommands(items []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, raw := range items {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\n' || r == '\t'
		}) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if part == "bash" || part == "sh" {
				return nil, fmt.Errorf("%s cannot be listed directly for selective forwarding", part)
			}
			if !commandName.MatchString(part) {
				return nil, fmt.Errorf("invalid command name %q", part)
			}
			if !seen[part] {
				seen[part] = true
				out = append(out, part)
			}
		}
	}
	return out, nil
}

// ForwardPlan describes how listed commands in one Bash call execute remotely.
type ForwardPlan struct {
	On       bool
	Commands []string
	ServerID string
	Bin      string
	Data     string
	Cmds     string
}

const remoteHookName = "blacklance-remote-hook.bash"

// Env returns extra environment overrides for a Bash subprocess. Empty when off.
func (p ForwardPlan) Env(currentPath string) []string {
	if !p.On || p.ServerID == "" || p.Bin == "" || len(p.Commands) == 0 {
		return nil
	}
	if currentPath == "" {
		currentPath = os.Getenv("PATH")
	}
	hookPath := filepath.Join(p.Cmds, remoteHookName)
	return []string{
		"BLACKLANCE_REMOTE_SERVER=" + p.ServerID,
		"BLACKLANCE_REMOTE_BIN=" + p.Bin,
		"BLACKLANCE_DATA=" + p.Data,
		"BLACKLANCE_REMOTE_LIST=1",
		"BLACKLANCE_REMOTE_CMDS=" + strings.Join(p.Commands, " "),
		"BLACKLANCE_REMOTE_HOOK=" + hookPath,
		"BASH_ENV=" + hookPath,
		"BLACKLANCE_LOCAL_PATH=" + currentPath,
		"PATH=" + p.Cmds + string(os.PathListSeparator) + currentPath,
	}
}

// RemoteHook is sourced via BASH_ENV so absolute paths (e.g. /usr/bin/nmap)
// are intercepted in addition to PATH wrappers.
const RemoteHook = `set -T
shopt -s extdebug
blacklance_remote_debug() {
  local raw=$BASH_COMMAND
  local first=${raw%%[[:space:]]*}
  first=${first#\"}
  first=${first%\"}
  first=${first#\'}
  first=${first%\'}
  local base=${first##*/}
  case " $BLACKLANCE_REMOTE_CMDS " in
    *" $base "*)
      local q wd bin data srv
      printf -v q '%q' "$raw"
      printf -v wd '%q' "$PWD"
      printf -v bin '%q' "$BLACKLANCE_REMOTE_BIN"
      printf -v data '%q' "$BLACKLANCE_DATA"
      printf -v srv '%q' "$BLACKLANCE_REMOTE_SERVER"
      BASH_COMMAND="$bin remote-exec --server $srv --data $data --workdir $wd -- /bin/bash -c $q"
      ;;
  esac
}
trap 'blacklance_remote_debug' DEBUG
`

// CommandWrapper generates one PATH wrapper script for name.
func CommandWrapper(name string) string {
	return fmt.Sprintf(`#!/bin/sh
if [ "$BLACKLANCE_REMOTE_LIST" = "1" ] && [ -n "$BLACKLANCE_REMOTE_BIN" ]; then
  exec "$BLACKLANCE_REMOTE_BIN" remote-exec --server "$BLACKLANCE_REMOTE_SERVER" --data "$BLACKLANCE_DATA" --workdir "$PWD" -- %s "$@"
  echo "BLACKLANCE: remote-exec failed" >&2
  exit 1
fi
if [ -n "$BLACKLANCE_LOCAL_PATH" ]; then
  PATH="$BLACKLANCE_LOCAL_PATH"
  export PATH
fi
exec %s "$@"
`, name, name)
}

// InstallCommandWrappers replaces dir with wrappers for names plus RemoteHook.
func InstallCommandWrappers(dir string, names []string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(CommandWrapper(name)), 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, remoteHookName), []byte(RemoteHook), 0o644)
}

// ProbeCommand returns a shell snippet checking whether every command in
// commands resolves on the jump host.
func ProbeCommand(commands []string) (string, error) {
	commands, err := ParseCommands(commands)
	if err != nil {
		return "", err
	}
	if len(commands) == 0 {
		return "bash -c 'echo ok'", nil
	}
	var b strings.Builder
	b.WriteString("missing=\n")
	for _, name := range commands {
		fmt.Fprintf(&b, "command -v %s >/dev/null 2>&1 || missing=\"$missing %s\"\n", shellQuote(name), shellQuote(name))
	}
	b.WriteString("if [ -n \"$missing\" ]; then echo \"$missing\"; exit 1; fi\n")
	return b.String(), nil
}

const maxStageFileBytes = 64 << 20

// RunRemote executes argv on the jump host, staging any regular local file
// arguments into a temporary remote directory cleaned up after exit.
func RunRemote(client *ssh.Client, workdir string, argv []string, in io.Reader, out, errOut io.Writer) (int, error) {
	if client == nil {
		return 1, fmt.Errorf("no jump host connection")
	}
	if len(argv) == 0 {
		return 1, fmt.Errorf("missing command")
	}
	remote := fmt.Sprintf("/tmp/blacklance-run-%d", os.Getpid())
	if err := sshRun(client, "mkdir -p "+shellQuote(remote), nil, nil, nil); err != nil {
		return 1, err
	}
	defer func() { _ = sshRun(client, "rm -rf "+shellQuote(remote), nil, nil, nil) }()
	rewritten, err := stageArgFiles(client, workdir, remote, argv)
	if err != nil {
		return 1, err
	}
	err = sshRun(client, joinQuoted(rewritten), in, out, errOut)
	if err == nil {
		return 0, nil
	}
	if ee, ok := err.(*ssh.ExitError); ok {
		return ee.ExitStatus(), nil
	}
	return 1, err
}

func localFileArg(workdir, arg string) (string, bool) {
	if arg == "" || arg == "-" || strings.HasPrefix(arg, "-") {
		return "", false
	}
	candidate := arg
	if !filepath.IsAbs(arg) && workdir != "" {
		candidate = filepath.Join(workdir, arg)
	}
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return "", false
	}
	return candidate, true
}

func stageArgFiles(client *ssh.Client, workdir, remote string, argv []string) ([]string, error) {
	out := append([]string(nil), argv...)
	for i, arg := range argv {
		local, ok := localFileArg(workdir, arg)
		if !ok {
			continue
		}
		info, err := os.Stat(local)
		if err != nil {
			return nil, err
		}
		if info.Size() > maxStageFileBytes {
			return nil, fmt.Errorf("%s is larger than %dMB", arg, maxStageFileBytes>>20)
		}
		name := fmt.Sprintf("%d-%s", i, filepath.Base(local))
		target := remote + "/" + name
		if err := uploadFile(client, local, target); err != nil {
			return nil, err
		}
		out[i] = target
	}
	return out, nil
}

func uploadFile(client *ssh.Client, local, remote string) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	return sshRun(client, "cat > "+shellQuote(remote), f, nil, nil)
}

func missingCommands(client *ssh.Client, commands []string) ([]string, error) {
	script, err := ProbeCommand(commands)
	if err != nil {
		return nil, err
	}
	var buf strings.Builder
	err = sshRun(client, script, nil, &buf, &buf)
	if err == nil {
		return nil, nil
	}
	msg := strings.TrimSpace(buf.String())
	if msg == "" {
		return nil, fmt.Errorf("jump host command check failed: %w", err)
	}
	var missing []string
	for _, name := range strings.Fields(msg) {
		if commandName.MatchString(name) {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil, fmt.Errorf("jump host command check failed: %s", msg)
	}
	return missing, nil
}

func joinQuoted(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = shellQuote(a)
	}
	return strings.Join(parts, " ")
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sshRun(client *ssh.Client, command string, in io.Reader, out, errOut io.Writer) error {
	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	if in != nil {
		sess.Stdin = in
	}
	if out == nil {
		out = io.Discard
	}
	if errOut == nil {
		errOut = io.Discard
	}
	sess.Stdout = out
	sess.Stderr = errOut
	return sess.Run(command)
}

const (
	frameStdout byte = 1
	frameStderr byte = 2
	frameExit   byte = 3
	frameErr    byte = 4
)

// ExecSocket returns the short Unix domain socket path for dataDir (macOS caps
// sun_path at 104 bytes).
func ExecSocket(dataDir string) string {
	sum := sha256.Sum256([]byte(dataDir))
	return filepath.Join(os.TempDir(), fmt.Sprintf("blacklance-e-%x.sock", sum[:4]))
}

type execRequest struct {
	ServerID string   `json:"server_id"`
	Workdir  string   `json:"workdir"`
	Argv     []string `json:"argv"`
}

// ExecFunc runs argv on a jump host and streams stdout/stderr.
type ExecFunc func(serverID, workdir string, argv []string, out, errOut io.Writer) (int, error)

// ServeExec handles one forwarded command RPC over conn.
func ServeExec(conn net.Conn, run ExecFunc) error {
	req, err := readExecRequest(conn)
	if err != nil {
		return err
	}
	mu := &sync.Mutex{}
	out := &frameWriter{conn: conn, kind: frameStdout, mu: mu}
	errOut := &frameWriter{conn: conn, kind: frameStderr, mu: mu}
	code, runErr := run(req.ServerID, req.Workdir, req.Argv, out, errOut)
	if runErr != nil {
		_ = writeFrame(mu, conn, frameErr, []byte(runErr.Error()))
		return runErr
	}
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], uint32(code))
	return writeFrame(mu, conn, frameExit, buf[:])
}

// CallExec connects to the engine's Unix socket to run argv on serverID.
func CallExec(sock, serverID, workdir string, argv []string, out, errOut io.Writer) (int, error) {
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return 1, fmt.Errorf("command forwarder is not available: %w", err)
	}
	defer conn.Close()
	body, err := json.Marshal(execRequest{ServerID: serverID, Workdir: workdir, Argv: argv})
	if err != nil {
		return 1, err
	}
	if err := writeFrame(nil, conn, 0, body); err != nil {
		return 1, err
	}
	for {
		kind, payload, err := readFrame(conn)
		if err != nil {
			return 1, err
		}
		switch kind {
		case frameStdout:
			if out != nil && len(payload) > 0 {
				if _, err := out.Write(payload); err != nil {
					return 1, err
				}
			}
		case frameStderr:
			if errOut != nil && len(payload) > 0 {
				if _, err := errOut.Write(payload); err != nil {
					return 1, err
				}
			}
		case frameExit:
			if len(payload) != 4 {
				return 1, fmt.Errorf("bad exit frame")
			}
			return int(int32(binary.BigEndian.Uint32(payload))), nil
		case frameErr:
			return 1, fmt.Errorf("%s", payload)
		default:
			return 1, fmt.Errorf("bad exec frame %d", kind)
		}
	}
}

// ListenExec serves forwarded commands on a local Unix socket.
func ListenExec(dataDir string, run ExecFunc) (net.Listener, error) {
	path := ExecSocket(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = ServeExec(conn, run)
			}(conn)
		}
	}()
	return ln, nil
}

func readExecRequest(r io.Reader) (execRequest, error) {
	kind, payload, err := readFrame(r)
	if err != nil {
		return execRequest{}, err
	}
	if kind != 0 {
		return execRequest{}, fmt.Errorf("bad exec request")
	}
	var req execRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return execRequest{}, err
	}
	if req.ServerID == "" || len(req.Argv) == 0 {
		return execRequest{}, fmt.Errorf("missing jump host or command")
	}
	return req, nil
}

type frameWriter struct {
	conn net.Conn
	kind byte
	mu   *sync.Mutex
}

func (w *frameWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := writeFrame(w.mu, w.conn, w.kind, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func writeFrame(mu *sync.Mutex, w io.Writer, kind byte, payload []byte) error {
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	var hdr [5]byte
	hdr[0] = kind
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > 8<<20 {
		return 0, nil, fmt.Errorf("exec frame too large")
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return hdr[0], payload, nil
}
