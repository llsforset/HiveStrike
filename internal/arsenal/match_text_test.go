package arsenal

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMatchTextFindsPostCutoffCVEs(t *testing.T) {
	cat, err := LoadCatalog(filepath.Join("..", "..", "arsenal", "catalog.yaml"))
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	cases := []struct {
		text   string
		wantID string
	}{
		{"Target runs Dify frontend built on Next.js 15.5.6 App Router", "NEXTJS-CVE-2025-55182"},
		{"ComfyUI 0.9.2 with ComfyUI-Manager V3.37 exposed on 8188", "COMFYUI-CVE-2025-67303"},
		{"Standalone Dify 1.9.2 web portal on port 3000", "DIFY-VER-002"},
		{"Langflow version 1.2.0 unauthenticated API", "LANGFLOW-CVE-2025-3248"},
		{"Downloaded validator: ELF 64-bit LSB pie executable, stripped", "BINARY-O2-DCE-001"},
		{"Response header Set-Cookie: session=eyJ1c2VyIjoiZ3Vlc3QifQ.sig", "FLASK-SESSION-001"},
		{"Foothold /etc/hosts lists 172.18.0.3 file-server and 172.18.0.4 core", "INTRANET-PIVOT-001"},
	}
	for _, tc := range cases {
		hits := cat.MatchText(tc.text, 4)
		found := false
		for _, h := range hits {
			if h.ID == tc.wantID {
				found = true
				break
			}
		}
		if !found {
			var ids []string
			for _, h := range hits {
				ids = append(ids, h.ID)
			}
			t.Errorf("MatchText(%q) = [%s], want %s", tc.text, strings.Join(ids, ", "), tc.wantID)
		}
	}
}
