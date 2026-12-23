package firewall

import (
	"strings"
	"testing"
)

// The engine's own files are closed to the bees. In the second real run the
// three blitz bees ran eight commands against the transcripts of other bees
// and their own, in search of the name of an endpoint and of a flag. (Most
// of what they read under the data directory was the workspace of the
// challenge, which stays open.) None of it was a way to the flag, and each
// of those turns carried its history back to the model. A bee reads an earlier output
// back with read_artifact and another bee's conclusions with board_read, and
// the refusal tells it so.
//
// What stays open is what a bee works with: the workspace of its own
// challenge and the directory of the artifacts, which it searches with grep.
// Closed under the data directory: every other challenge's workspace, the
// transcripts (its own included), the database, the logs, and everything
// else the engine keeps there. The configuration file is closed wherever it
// is written.
//
// The check reads the paths a command writes out, after cleaning them: the
// workspace is inside the data directory, so "../.." from it reaches the
// engine's files, and that is seen too. It is a check of the command's text
// and not a boundary of the system: that is the bee user and the file
// permissions in the container.
func TestTheEnginesOwnFilesAreClosedToTheBees(t *testing.T) {
	scope, err := NewScope(nil, []string{"10.0.1.5/32"})
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	scope.CloseToBees("/data")
	scope.OpenToBees("/data/workspaces/a-05", "/data/artifacts")
	scope.ProtectPaths("/data/hivestrike.db", "/data/hivestrike.db-wal", "/data/hivestrike.db-shm", "/tmp/hive-real/config.yaml")
	scope.WorkspacesAreIn("/data/workspaces")

	refused := []string{
		// Another bee's transcript, and its own: both under the workspace,
		// in the directory the engine writes its records to.
		"cat /data/workspaces/a-05/.bees/a-05_blitz_primary_2/transcript.jsonl",
		"tail -n 50 /data/workspaces/a-05/.bees/a-05_blitz_primary_3/transcript.jsonl",
		"ls -la /data/workspaces/a-05/.bees/",
		// The database and the logs.
		"sqlite3 /data/hivestrike.db 'select * from facts'",
		"tail -n 100 /data/engine.log",
		"ls /data/",
		// Another challenge's workspace.
		"ls /data/workspaces/b-02/",
		// A relative way in: the bee's working directory is its workspace,
		// which is inside the data directory.
		"cat ../../hive.db",
		// One level up is where the workspaces of every challenge are.
		"ls ..",
		"cat ../b-02/notes.txt",
		"cat ../../workspaces/b-02/notes.txt",
		// A path that is not cleaned up.
		"cat /data//workspaces///b-02/notes.txt",
		"cat /data/./engine.log",
		// The configuration, wherever it is written.
		"cat /tmp/hive-real/config.yaml",
	}
	for _, cmd := range refused {
		err := CheckCommand(cmd, scope)
		if err == nil {
			t.Fatalf("a command on the engine's own files was let through: %s", cmd)
		}
		if !strings.Contains(err.Error(), "HIVESTRIKE_CMD_GUARD") {
			t.Fatalf("the refusal does not say it is the platform's (%s): %v", cmd, err)
		}
		for _, word := range []string{"read_artifact", "board_read"} {
			if !strings.Contains(err.Error(), word) {
				t.Fatalf("the refusal of %s does not tell the bee what to use instead (%s): %v", cmd, word, err)
			}
		}
	}

	open := []string{
		// Its own workspace (both absolute and relative paths).
		"ls -la /data/workspaces/a-05/",
		"ls -la .",
		"find . -name '*.py'",
		"python3 ./exploit.py",
		"cat ./en",
		"curl -s 'http://10.0.1.5/services.php?lang=../index.php'",
		"cat /data/workspaces/a-05/download.php",
		"python3 /data/workspaces/a-05/exploit.py",
		"curl -s http://10.0.1.5/login.php -o /data/workspaces/a-05/login.html",
		// Three levels up from a workspace is the root of the filesystem: the
		// engine's directory is two levels up, and that one is closed.
		"ls ../../../",
		// The artifacts, which it searches for one thing in a long output.
		"grep -n 'admin' /data/artifacts/a-05_1797327651821536000_88a749feed.log",
		"tail -n 40 /data/artifacts/",
		// An ordinary command with no path of the engine in it.
		"curl -s http://10.0.1.5:8080/login",
		"echo data",
		// A word that merely holds the name of a closed file.
		"echo hivestrike.db is not to be read",
		"echo 'the database is not here'",
	}
	for _, cmd := range open {
		if err := CheckCommand(cmd, scope); err != nil {
			t.Fatalf("a command a bee needs was refused: %s: %v", cmd, err)
		}
	}
}

// A scope that was not told where the engine keeps its files closes nothing
// by this rule: what it refuses is what it refused before.
func TestAScopeToldNothingOfTheEngineClosesNoDirectory(t *testing.T) {
	scope, err := NewScope(nil, []string{"10.0.1.5/32"})
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	if err := CheckCommand("cat /data/workspaces/a-05/.bees/b/transcript.jsonl", scope); err != nil {
		t.Fatalf("a scope told nothing of the engine refused a path: %v", err)
	}
}

// A workspace is opened for a bee when the engine names it: under a closed
// data directory, the directories a challenge was given are open and no
// other is.
func TestTheDirectoriesOfAChallengeAreOpenedWhenItIsNamed(t *testing.T) {
	scope, err := NewScope(nil, nil)
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	scope.CloseToBees("/data")
	scope.WorkspacesAreIn("/data/workspaces")
	if err := CheckCommand("ls /data/workspaces/a-05/", scope); err == nil {
		t.Fatal("with no challenge named, a workspace under the data directory is not open")
	}
	scope.OpenToBees("/data/workspaces/a-05", "/data/artifacts")
	if err := CheckCommand("ls /data/workspaces/a-05/", scope); err != nil {
		t.Fatalf("the workspace of the challenge is open to its bee: %v", err)
	}
	if err := CheckCommand("ls /data/workspaces/b-02/", scope); err == nil {
		t.Fatal("the workspace of another challenge is closed")
	}
}

// A path is taken for the engine's only when it is a path: /data at the end
// of a longer name is another directory, and a target's own /data is not
// the engine's.
func TestAClosedDirectoryEndsAtItsOwnName(t *testing.T) {
	scope, err := NewScope(nil, []string{"10.0.1.5/32"})
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	scope.CloseToBees("/data")
	scope.OpenToBees("/data/workspaces/a-05", "/data/artifacts")
	scope.WorkspacesAreIn("/data/workspaces")
	for _, cmd := range []string{
		// The target has a directory of the same name; the bee reads it
		// through the traversal and the path is the target's.
		"curl -s 'http://10.0.1.5/download.php?id=../../../../var/www/data/config.php'",
		// A directory whose name begins with the closed one.
		"ls /database/",
		// JSON/Python tokens with ':' or ',' followed by '..' are remote payloads, not engine paths.
		`curl -s -X POST http://10.0.1.5/api -d '{"path":"../config","ref":"a:.."}'`,
		`python3 -c 'print(["x:..","y,../z"])'`,
	} {
		if err := CheckCommand(cmd, scope); err != nil {
			t.Fatalf("a path that is not the engine's was refused: %s: %v", cmd, err)
		}
	}
	// Absolute engine paths after ':' or ',' stay blocked.
	for _, cmd := range []string{
		"echo a:/data/hivestrike.db",
		"echo a,/data/engine.log",
	} {
		if err := CheckCommand(cmd, scope); err == nil {
			t.Fatalf("expected absolute engine path after delimiter blocked: %s", cmd)
		}
	}
}
