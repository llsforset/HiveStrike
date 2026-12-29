package runtime

import (
	"log"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
)

// Everything a model can steer (bash tools, background processes, MCP servers)
// is launched through this prefix. When the engine runs as root the children
// become the unprivileged operator user, so the arena token, the model keys, the
// blackboard database and the engine's own /proc/<pid>/environ are out of reach
// by file permission rather than by a pattern list.
type execDrop struct {
	uid, gid int
	prefix   []string
}

var (
	dropOnce sync.Once
	drop     *execDrop
)

// Network capabilities handed to the operator user as ambient capabilities, so raw
// sockets and tunnel interfaces keep working without root.
var defaultOperatorCaps = []string{"net_admin", "net_raw", "net_bind_service"}

// InitExecDrop resolves the privilege prefix once. When the user is missing,
// setpriv is absent, or the process cannot switch user, children run unchanged.
func InitExecDrop(name string, caps []string) {
	dropOnce.Do(func() {
		if name == "" || os.Geteuid() != 0 {
			return
		}
		u, err := user.Lookup(name)
		if err != nil {
			log.Printf("[exec] operator user %q not found, model subprocesses keep the engine uid", name)
			return
		}
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		if uid == 0 {
			log.Printf("[exec] operator user %q is root, no privilege drop", name)
			return
		}
		if len(caps) == 0 {
			caps = defaultOperatorCaps
		}
		base := []string{"setpriv", "--reuid=" + u.Uid, "--regid=" + u.Gid, "--clear-groups"}
		// The container's bounding set decides which capabilities exist; keep the ones granted.
		granted := make([]string, 0, len(caps))
		for _, c := range caps {
			if probeDrop(base, []string{c}, u.Uid) {
				granted = append(granted, c)
			}
		}
		prefix := append([]string(nil), base...)
		if len(granted) > 0 {
			list := "+" + strings.Join(granted, ",+")
			prefix = append(prefix, "--inh-caps="+list, "--ambient-caps="+list)
		}
		if !probeDrop(prefix, nil, u.Uid) {
			log.Printf("[exec] setpriv could not switch to %q, model subprocesses keep the engine uid", name)
			return
		}
		prefix = append(prefix, "--")
		drop = &execDrop{uid: uid, gid: gid, prefix: prefix}
		log.Printf("[exec] model subprocesses run as %s (uid=%d) with capabilities %v", name, uid, granted)
	})
}

func probeDrop(prefix, extra []string, wantUID string) bool {
	args := append(append([]string(nil), prefix...), extra...)
	args = append(args, "--", "id", "-u")
	out, err := exec.Command(args[0], args[1:]...).Output()
	return err == nil && strings.TrimSpace(string(out)) == wantUID
}

// ExecWrap returns argv with the privilege prefix in front.
func ExecWrap(argv []string) []string {
	if drop == nil || len(argv) == 0 {
		return argv
	}
	return append(append([]string(nil), drop.prefix...), argv...)
}

// DropActive reports whether model subprocesses run as a different user.
func DropActive() bool { return drop != nil }

// OwnDir makes a directory writable by the operator user.
func OwnDir(dir string) {
	if drop != nil {
		_ = os.Chown(dir, drop.uid, drop.gid)
	}
}

func ownFile(path string) {
	if drop != nil {
		_ = os.Chown(path, drop.uid, drop.gid)
	}
}
