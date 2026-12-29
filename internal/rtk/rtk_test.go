package rtk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

func TestRTKCompressionAndArtifactPreservation(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	b, err := board.Open(filepath.Join(tmp, "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	_ = b.UpsertChallenge(ctx, board.Challenge{ID: "c01", Title: "t"})

	var raw strings.Builder
	for i := 0; i < 400; i++ {
		raw.WriteString("[Status: 404, Size: 153, Words: 12, Lines: 5] /noise_path\n")
	}
	raw.WriteString("[Status: 200, Size: 2048, Words: 99, Lines: 20] /admin/backup.zip\n")
	raw.WriteString("leaked: flag{rtk_verbatim_ok}\n")

	f := NewFilter(b, filepath.Join(tmp, "artifacts"), 4000)
	res, err := f.Process(ctx, "c01", "bash", "ffuf -u http://10.0.1.5/FUZZ", raw.String())
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if float64(len(res.Compressed)) > float64(len(raw.String()))*0.35 {
		t.Fatalf("insufficient compression: raw=%d compressed=%d", len(raw.String()), len(res.Compressed))
	}
	if !strings.Contains(res.WrappedForLLM, "/admin/backup.zip") || !strings.Contains(res.WrappedForLLM, "untrusted_output") {
		t.Fatalf("missing signal or nonce wrapper: %s", res.WrappedForLLM)
	}
	if len(res.DetectedFlags) != 1 || res.DetectedFlags[0] != "flag{rtk_verbatim_ok}" {
		t.Fatalf("expected detected flag, got %+v", res.DetectedFlags)
	}
	disk, err := os.ReadFile(res.ArtifactPath)
	if err != nil || len(disk) != len(raw.String()) {
		t.Fatalf("raw artifact mismatch: err=%v len=%d", err, len(disk))
	}
}

// The inline script of a challenge page is often the vulnerability itself.
func TestHTMLDenoiseKeepsInlineLogic(t *testing.T) {
	page := `<html>
<head>
<script src="/static/jquery.min.js"></script>
<script>
const CHECK = "secret_token_xyz";
function verify(t) { return t === atob(CHECK); }
</script>
<style>.a{color:red}</style>
</head>
<body>
<a href="/admin">admin</a>
<form action="/login">
<input type="hidden" name="csrf" value="abc123">
<div onclick="load('/api/debug')">go</div>
<img src="data:image/png;base64,iVBORw0KGgo=">
</form>
</body>
</html>`
	out := compressByCommand("curl -s http://10.0.1.5/", page)
	for _, want := range []string{"secret_token_xyz", "atob(CHECK)", `onclick=load('/api/debug')`, `name="csrf"`, `href="/admin"`, "jquery.min.js"} {
		if !strings.Contains(out, want) {
			t.Errorf("denoised HTML lost %q:\n%s", want, out)
		}
	}
	for _, noise := range []string{"color:red", "base64,iVBOR"} {
		if strings.Contains(out, noise) {
			t.Errorf("denoised HTML kept %q", noise)
		}
	}
}

func TestEchoedFlagIsNotACapture(t *testing.T) {
	detected, echoed := splitEchoedFlags([]string{"flag{placeholder_example}", "flag{from_the_target}"}, `echo "placeholder flag{placeholder_example}"; curl -s http://10.0.1.5/`)
	if len(detected) != 1 || detected[0] != "flag{from_the_target}" {
		t.Fatalf("only the flag that came from the target may be detected, got %v", detected)
	}
	if len(echoed) != 1 || echoed[0] != "flag{placeholder_example}" {
		t.Fatalf("the echoed candidate must be reported separately, got %v", echoed)
	}

	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	_ = b.UpsertChallenge(context.Background(), board.Challenge{ID: "c01", Title: "t"})
	f := NewFilter(b, filepath.Join(t.TempDir(), "artifacts"), 4000)
	res, err := f.Process(context.Background(), "c01", "bash", `echo "flag{placeholder_example}"`, "flag{placeholder_example}\n")
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	sidecar, err := os.ReadFile(res.ArtifactPath + ".echoed")
	if err != nil || !strings.Contains(string(sidecar), "flag{placeholder_example}") {
		t.Fatalf("expected .echoed sidecar with echoed candidate, got err=%v body=%q", err, string(sidecar))
	}
}

// The rtk switch asks for raw output, not for a operator without artifacts: a flag
// is only ever accepted when it is on disk. With the denoising off, the raw
// text is what gets archived, scanned and wrapped.
func TestWithoutCompressionKeepsTheArtifactAndTheFlagScan(t *testing.T) {
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	_ = b.UpsertChallenge(context.Background(), board.Challenge{ID: "c01", Title: "t"})
	var noisy strings.Builder
	for i := 0; i < 60; i++ {
		noisy.WriteString("[Status: 404, Size: 153, Words: 12, Lines: 5] /noise_path\n")
	}
	noisy.WriteString("[Status: 200, Size: 2048, Words: 99, Lines: 20] /admin/backup.zip\nleaked: flag{raw_output_1234}\n")
	raw := noisy.String()
	const command = "ffuf -u http://10.0.1.5/FUZZ"
	on := NewFilter(b, filepath.Join(t.TempDir(), "artifacts"), 16000)
	off := on.WithoutCompression()

	denoised, err := on.Process(context.Background(), "c01", "bash", command, raw)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	plain, err := off.Process(context.Background(), "c01", "bash", command, raw)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if plain.Compressed != raw {
		t.Fatalf("with the denoising off the model must read the raw output, got %q", plain.Compressed)
	}
	if denoised.Compressed == raw || len(denoised.Compressed) >= len(raw)/2 {
		t.Fatalf("with the denoising on the noise should be gone: raw=%d compressed=%d", len(raw), len(denoised.Compressed))
	}
	for name, res := range map[string]FilteredResult{"on": denoised, "off": plain} {
		if res.ArtifactID == "" || res.ArtifactPath == "" {
			t.Fatalf("%s: the output must be archived", name)
		}
		saved, err := os.ReadFile(res.ArtifactPath)
		if err != nil || string(saved) != raw {
			t.Fatalf("%s: the artifact must hold the raw bytes: %v", name, err)
		}
		if len(res.DetectedFlags) != 1 || res.DetectedFlags[0] != "flag{raw_output_1234}" {
			t.Fatalf("%s: the flag must be found in the raw bytes: %v", name, res.DetectedFlags)
		}
		if !strings.Contains(res.WrappedForLLM, "<untrusted_output") || !strings.Contains(res.WrappedForLLM, res.ArtifactID) {
			t.Fatalf("%s: the model must still get the wrapper and the artifact id", name)
		}
	}
	// The switch is a copy: the shared filter keeps denoising.
	again, _ := on.Process(context.Background(), "c01", "bash", command, raw)
	if again.Compressed == raw {
		t.Fatal("WithoutCompression must not change the filter it was called on")
	}
}
