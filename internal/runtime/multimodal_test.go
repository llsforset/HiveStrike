package runtime

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/skills"
)

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDetectSupportedImageMimeType(t *testing.T) {
	pngBytes := makeTinyPNG(t)
	if got := DetectSupportedImageMimeType(pngBytes); got != "image/png" {
		t.Fatalf("expected image/png, got %q", got)
	}

	// Animated PNG (acTL chunk before IDAT) must be rejected per Pi mime.ts.
	apng := append([]byte(nil), pngSignature...)
	// 13-byte IHDR chunk + 4-byte CRC
	ihdr := make([]byte, 4+4+13+4)
	binary.BigEndian.PutUint32(ihdr[0:4], 13)
	copy(ihdr[4:8], "IHDR")
	apng = append(apng, ihdr...)
	actl := make([]byte, 4+4+8+4)
	binary.BigEndian.PutUint32(actl[0:4], 8)
	copy(actl[4:8], "acTL")
	apng = append(apng, actl...)
	if got := DetectSupportedImageMimeType(apng); got != "" {
		t.Fatalf("APNG must be rejected, got %q", got)
	}

	// Standard JPEG vs JPEG-LS (0xFF 0xD8 0xFF 0xF7).
	if got := DetectSupportedImageMimeType([]byte{0xff, 0xd8, 0xff, 0xe0}); got != "image/jpeg" {
		t.Fatalf("expected image/jpeg, got %q", got)
	}
	if got := DetectSupportedImageMimeType([]byte{0xff, 0xd8, 0xff, 0xf7}); got != "" {
		t.Fatalf("JPEG-LS must be rejected, got %q", got)
	}

	// GIF89a & WebP.
	if got := DetectSupportedImageMimeType([]byte("GIF89a\x01\x00")); got != "image/gif" {
		t.Fatalf("expected image/gif, got %q", got)
	}
	if got := DetectSupportedImageMimeType([]byte("RIFF\x24\x00\x00\x00WEBP")); got != "image/webp" {
		t.Fatalf("expected image/webp, got %q", got)
	}

	// Valid 24-bit BMP.
	bmp := make([]byte, 54)
	copy(bmp[0:2], "BM")
	binary.LittleEndian.PutUint32(bmp[2:6], 54+12)
	binary.LittleEndian.PutUint32(bmp[10:14], 54)
	binary.LittleEndian.PutUint32(bmp[14:18], 40)
	binary.LittleEndian.PutUint16(bmp[26:28], 1)
	binary.LittleEndian.PutUint16(bmp[28:30], 24)
	if got := DetectSupportedImageMimeType(bmp); got != "image/bmp" {
		t.Fatalf("expected image/bmp, got %q", got)
	}
	// Malformed BMP with invalid planes must be rejected.
	bmp[26] = 2
	if got := DetectSupportedImageMimeType(bmp); got != "" {
		t.Fatalf("malformed BMP must be rejected, got %q", got)
	}
}

func TestReadFileMultimodalAndSessionAttachment(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "chart.png")
	if err := os.WriteFile(imgPath, makeTinyPNG(t), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without visionEnabled, ReadFileTool returns metadata + clear non-vision hint.
	plainRead := NewReadFileToolWithVision(false, dir)
	plainOut, err := plainRead.ExecuteRich(context.Background(), `{"path":"chart.png"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(plainOut.Images) != 0 || !strings.Contains(plainOut.Text, "2x2") || !strings.Contains(plainOut.Text, "supports_vision") {
		t.Fatalf("unexpected non-vision read result: %+v", plainOut)
	}

	// With visionEnabled, ReadFileTool attaches base64 PNG and Session forwards it to the model.
	var sawImageBlock bool
	turns := 0
	model := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		turns++
		for _, m := range req.Messages {
			if m.Role == "user" && len(m.Images) == 1 && m.Images[0].MimeType == "image/png" && m.Images[0].Data != "" {
				sawImageBlock = true
			}
		}
		if turns == 1 {
			return &llm.CompletionResponse{
				ToolCalls: []llm.ToolCall{{ID: "img1", Name: "read_file", Arguments: `{"path":"chart.png"}`}},
			}, nil
		}
		return &llm.CompletionResponse{Content: `{"done":true}`, FinishReason: "stop"}, nil
	})

	sess := NewSession(SessionConfig{
		ChallengeID:   "wb1",
		OperatorID:    "op1",
		Tier:          "code",
		SystemPrompt:  "sys",
		VisionEnabled: true,
		RunBudget:     5 * time.Second,
		Completer:     model,
		Tools:         []Tool{NewReadFileToolWithVision(true, dir)},
	})
	if _, err := sess.Run(context.Background(), "inspect chart.png"); err != nil {
		t.Fatalf("session run failed: %v", err)
	}
	if !sawImageBlock {
		t.Fatalf("expected session to attach multimodal ImageBlock for vision-enabled model")
	}
}

func TestReadFileOffsetLimitAliasesAndLoadSkillTool(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "lines.txt"), []byte("L1\nL2\nL3\nL4\n"), 0o644)
	out, err := NewReadFileTool(dir).Execute(context.Background(), `{"path":"lines.txt","offset":2,"limit":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "[lines 2-3 of 5]") || !strings.Contains(out, "L2\nL3") {
		t.Fatalf("offset/limit alias failed: %s", out)
	}

	skDir := filepath.Join(dir, "my-skill")
	_ = os.MkdirAll(skDir, 0o755)
	_ = os.WriteFile(filepath.Join(skDir, "SKILL.md"), []byte("---\nname: my-skill\ndescription: Demo skill\n---\n# Steps\nDo exact check.\n"), 0o644)
	loaded := skills.LoadSkills(skills.LoadOptions{Paths: []string{dir}})
	tool := NewLoadSkillTool(loaded.Skills)
	skOut, err := tool.Execute(context.Background(), `{"name":"my-skill"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(skOut, `name="my-skill"`) || !strings.Contains(skOut, "Do exact check.") {
		t.Fatalf("unexpected load_skill output:\n%s", skOut)
	}
}
