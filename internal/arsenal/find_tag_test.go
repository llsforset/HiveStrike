package arsenal

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// find_tag.py stands in for the HTML library the container does not install,
// so the four scripts that used it run offline. It is Python, so it is checked
// by running it: a parse that is only read is not known to work.
func TestFindTagFindsWhatTheScriptsAskOfIt(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed here; the check needs it")
	}
	root := ExploitsRoot(filepath.Join("..", "..", "arsenal", "exploits.yaml"))
	if _, err := os.Stat(filepath.Join(root, "find_tag.py")); err != nil {
		t.Skipf("find_tag.py is not in this checkout: %v", err)
	}
	// -B: importing find_tag.py must not leave a __pycache__ directory in the
	// source tree, which the Dockerfile would copy into the image.
	out, err := exec.Command(python, "-I", "-B", filepath.Join("testdata", "find_tag_check.py"), root).CombinedOutput()
	if err != nil {
		t.Fatalf("find_tag.py did not pass its checks: %v\n%s", err, out)
	}
	// The check imported the helper: it must have left the tree as it found it.
	if _, err := os.Stat(filepath.Join(root, "__pycache__")); !os.IsNotExist(err) {
		t.Fatalf("the check left a __pycache__ directory under %s (err=%v); it would be copied into the image", root, err)
	}
	t.Logf("%s", out)
}
