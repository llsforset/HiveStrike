package firewall

import (
	"os"
	"path/filepath"
	"strings"
)

// The paths a command writes out start a word, or follow one of these: a
// redirection, an assignment, a quote, an option that takes a path. A slash
// in the middle of a word is not the start of a path: http://host/a/b and
// a/b in a URL of the target are the target's business.
//
// The fence reads the text of the command, so a path that a program builds
// for itself is not seen. What is seen is every path a bee wrote out, which
// is what the blitz bees of the second real run did eight times, in
// search of the name of an endpoint in the transcripts of other bees.

// closedPathError is what a bee is told when its command names a file of the
// engine: why it was refused, and what to use instead.
const engineFileRefusal = "the engine's own files are not for the bees: read an earlier output back with read_artifact, and another bee's conclusions with board_read."

// pathsInCommand lists the paths a command writes out, each cleaned and
// made absolute. A relative path is read from the working directory of a
// command, which is the workspace of a challenge: workParent/<a challenge>/.
func pathsInCommand(cmd, workParent string) []string {
	var out []string
	seen := map[string]struct{}{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		// A path ends where the shell would end the word.
		if i := strings.IndexAny(p, " \t\n\"'`;|&<>"); i >= 0 {
			p = p[:i]
		}
		p = strings.TrimRight(p, ",:)")
		if p == "" {
			return
		}
		if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "./") && !strings.HasPrefix(p, "../") && p != "." && p != ".." {
			// A word such as "exploit.py" or "notes": a file of the workspace.
			// It is inside an open directory, so it is not looked at further.
			return
		}
		if !filepath.IsAbs(p) {
			if workParent == "" {
				return
			}
			p = filepath.Join(workParent, "challenge", p)
		}
		p = filepath.Clean(p)
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	tokens := strings.FieldsFunc(cmd, func(r rune) bool {
		return strings.ContainsRune(" \t\n", r)
	})
	for _, tok := range tokens {
		// URLs and HTTP query strings carry parameters for the remote target,
		// never local paths of the engine: do not split them on '=', ':' or ','.
		if !strings.Contains(tok, "://") && !strings.Contains(tok, "?") {
			// The word after a redirection or an assignment is a path by itself.
			for _, mark := range []string{">", "="} {
				if i := strings.LastIndex(tok, mark); i >= 0 && i+1 < len(tok) {
					add(tok[i+1:])
				}
			}
			// Colon and comma appear heavily in JSON, Python slices, and curl
			// bodies (e.g. {"path":"../x"}, "a:.."). Only treat a suffix after
			// ':' or ',' as a filesystem path when it is an absolute path ('/').
			for _, mark := range []string{":", ","} {
				if i := strings.LastIndex(tok, mark); i >= 0 && i+1 < len(tok) {
					sub := strings.TrimLeft(tok[i+1:], "\"'")
					if strings.HasPrefix(sub, "/") {
						add(sub)
					}
				}
			}
			if strings.HasPrefix(tok, "-") && strings.Contains(tok, "=") {
				// An option that takes a path, such as --output=/data/x.
				add(strings.SplitN(tok, "=", 2)[1])
			}
		}
		for _, q := range []string{"'", "\""} {
			if strings.HasPrefix(tok, q) {
				add(strings.TrimPrefix(tok, q))
			}
		}
		add(tok)
	}
	return out
}

// enginePathsOf answers the paths of a command that lie in the engine's own
// directories and in none of the directories a bee was given. Symlinks are
// followed: a link inside a closed directory that leads elsewhere is still
// refused, as a link inside an open one that leads into the engine's files.
func enginePathsOf(cmd string, closed, open []string, workParent string) []string {
	if len(closed) == 0 {
		return nil
	}
	paths := pathsInCommand(cmd, workParent)
	sentinel := ""
	workParentExists := false
	if workParent != "" {
		sentinel = filepath.Join(workParent, "challenge")
		if fi, err := os.Stat(workParent); err == nil && fi.IsDir() {
			workParentExists = true
		}
	}
	var hit []string
	for _, p := range paths {
		if !inAnyDir(p, closed) {
			continue
		}
		if isBeeRecords(p, workParent) {
			// The engine writes the transcript of every bee to
			// <workspace>/.bees/, inside the open workspace. It is the
			// engine's: a bee reads an output back with read_artifact, and
			// does not read its own conversation or another bee's.
			hit = append(hit, p)
			continue
		}
		if sentinel != "" && inAnyDir(p, []string{sentinel}) {
			// A relative path (such as ".", "./script.py") that cleaned inside
			// the placeholder workspace stays within the bee's own working dir.
			continue
		}
		if inAnyDir(p, open) {
			// Inside an open directory: a link to a closed one is still refused.
			if resolved, err := filepath.EvalSymlinks(p); err == nil && inAnyDir(resolved, closed) && !inAnyDir(resolved, open) {
				hit = append(hit, p)
			}
			continue
		}
		// When the workspaces directory exists on disk, a traversal string like
		// "../zh" or "../services" in a remote payload resolves to a nonexistent
		// sibling under workParent (not an actual challenge workspace). Allow it
		// unless that sibling workspace directory actually exists on disk.
		if workParentExists && p != workParent && strings.HasPrefix(p, workParent+string(os.PathSeparator)) {
			rest := strings.TrimPrefix(p, workParent+string(os.PathSeparator))
			first := rest
			if i := strings.IndexByte(rest, os.PathSeparator); i >= 0 {
				first = rest[:i]
			}
			if first != beeRecordsDir {
				if _, err := os.Stat(filepath.Join(workParent, first)); os.IsNotExist(err) {
					continue
				}
			}
		}
		// Similarly, a two-level relative traversal payload such as
		// "../../etc/passwd" or "../../config.php" resolves to a nonexistent
		// path under dataDir (filepath.Dir(workParent)). Allow it when dataDir
		// exists on disk, the first segment is neither an existing file/dir nor
		// a reserved engine entry (db, log, env, config.yaml, workspaces, etc.).
		if workParentExists {
			dataDir := filepath.Dir(workParent)
			sep := string(os.PathSeparator)
			if dataDir != "" && dataDir != sep && p != dataDir && strings.HasPrefix(p, dataDir+sep) {
				rest := strings.TrimPrefix(p, dataDir+sep)
				first := rest
				if i := strings.IndexByte(rest, os.PathSeparator); i >= 0 {
					first = rest[:i]
				}
				if !isReservedEngineEntry(first) {
					if _, err := os.Stat(filepath.Join(dataDir, first)); os.IsNotExist(err) {
						continue
					}
				}
			}
		}
		hit = append(hit, p)
	}
	return hit
}

func isReservedEngineEntry(name string) bool {
	low := strings.ToLower(name)
	switch low {
	case "workspaces", "artifacts", "hivestrike.db", "hivestrike.db-wal", "hivestrike.db-shm",
		"config.yaml", "config.yml", "engine.log", ".env", beeRecordsDir:
		return true
	}
	for _, suf := range []string{".db", ".db-wal", ".db-shm", ".sqlite", ".sqlite3", ".log", ".ovpn"} {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return strings.HasPrefix(low, ".env")
}

// beeRecordsDir is the directory the engine writes a bee's records to,
// inside the workspace of its challenge.
const beeRecordsDir = ".bees"

// isBeeRecords says whether path lies in the directory of the bees' records
// of some workspace: <workParent>/<challenge>/.bees/...
func isBeeRecords(path, workParent string) bool {
	if workParent == "" || !strings.HasPrefix(path, workParent+string(os.PathSeparator)) {
		return false
	}
	rest := strings.TrimPrefix(path, workParent+string(os.PathSeparator))
	i := strings.Index(rest, string(os.PathSeparator))
	if i < 0 {
		return false
	}
	rest = rest[i+1:]
	return rest == beeRecordsDir || strings.HasPrefix(rest, beeRecordsDir+string(os.PathSeparator))
}

// inAnyDir says whether path is the directory dir itself or lies inside it.
func inAnyDir(path string, dirs []string) bool {
	for _, dir := range dirs {
		if path == dir || strings.HasPrefix(path, dir+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// enginePaths answers the paths of a command that lie in the engine's own
// directories and in none of those a bee was given.
func (s *Scope) enginePaths(cmd string) []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	closed, open, workParent := s.closedDirs, s.openDirs, s.workParent
	s.mu.RUnlock()
	return enginePathsOf(cmd, closed, open, workParent)
}

// commandPaths lists the paths a command writes out, cleaned and absolute,
// as the fence reads them for every rule that is about files.
func (s *Scope) commandPaths(cmd string) []string {
	if s == nil {
		// Without a scope no workspace was named, so a relative path is not
		// resolved; an absolute one is read as it is written.
		return pathsInCommand(cmd, "")
	}
	s.mu.RLock()
	workParent := s.workParent
	s.mu.RUnlock()
	return pathsInCommand(cmd, workParent)
}
