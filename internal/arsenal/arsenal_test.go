package arsenal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExactMatchArsenalNoNoiseOnMiss(t *testing.T) {
	yamlContent := `
entries:
  - id: "TEST-APP-001"
    product: "demo-gateway"
    versions: ["2.4.50", "2.4.49"]
    fingerprint: "Server: demo-gateway/2.4.50"
    verify_template: "curl -sS http://{target}/health-check-demo"
    success_oracle: "EXPECTED_DIAGNOSTIC_MARKER"
    pitfall: "Check URL normalization before concluding patched."
`
	p := filepath.Join(t.TempDir(), "catalog.yaml")
	if err := os.WriteFile(p, []byte(yamlContent), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	cat, err := LoadCatalog(p)
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	tool := cat.LookupTool()
	hit, err := tool.Execute(context.Background(), `{"product":"demo-gateway","version":"2.4.50"}`)
	if err != nil || !strings.Contains(hit, "TEST-APP-001") || len(hit) > 2000 {
		t.Fatalf("expected exact match hit, got len=%d out=%q err=%v", len(hit), hit, err)
	}
	debian, err := tool.Execute(context.Background(), `{"product":"demo-gateway","version":"2.4.50-Debian"}`)
	if err != nil || !strings.Contains(debian, "TEST-APP-001") {
		t.Fatalf("build suffix should still match 2.4.50, got %q err=%v", debian, err)
	}
	miss, err := tool.Execute(context.Background(), `{"product":"demo-gateway","version":"2.4.62"}`)
	if err != nil || !strings.Contains(miss, "NO_EXACT_MATCH") {
		t.Fatalf("version mismatch must return NO_EXACT_MATCH, got %q", miss)
	}
}

func TestSeedCatalogExactnessAndSize(t *testing.T) {
	cat, err := LoadCatalog(filepath.Join("..", "..", "arsenal", "catalog.yaml"))
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	if len(cat.Entries) < 150 {
		t.Fatalf("the contest catalog has %d entries, the target is at least 150", len(cat.Entries))
	}
	ids := map[string]bool{}
	for _, e := range cat.Entries {
		if ids[e.ID] {
			t.Fatalf("id %s is used twice", e.ID)
		}
		ids[e.ID] = true
		if strings.Contains(strings.ToLower(e.VerifyTemplate+e.Pitfall), "select load_file") || strings.Contains(e.VerifyTemplate, "{{constructor") {
			t.Fatalf("entry %s carries an exploitation step: the catalog only confirms versions", e.ID)
		}
	}
	for _, e := range cat.Entries {
		blob := e.ID + e.Product + e.Fingerprint + e.VerifyTemplate + e.SuccessOracle + e.Pitfall
		if len([]rune(blob)) > 600 {
			t.Fatalf("entry %s is longer than 600 runes", e.ID)
		}
	}
	tool := cat.LookupTool()
	hit, err := tool.Execute(context.Background(), `{"product":"nginx","version":"1.25.3"}`)
	if err != nil || !strings.Contains(hit, "NGINX-VER-001") {
		t.Fatalf("nginx hit: %q err=%v", hit, err)
	}
	rangeHit, err := tool.Execute(context.Background(), `{"product":"spring-boot","version":"2.7.12"}`)
	if err != nil || !strings.Contains(rangeHit, "SPRING-ACTUATOR-001") {
		t.Fatalf("spring range hit: %q err=%v", rangeHit, err)
	}
	miss, err := tool.Execute(context.Background(), `{"product":"nginx","version":"1.27.0"}`)
	if err != nil || miss != "NO_EXACT_MATCH" {
		t.Fatalf("nginx miss: %q err=%v", miss, err)
	}
}

// Product names are normalized before they are compared, and a lookup without
// a version is the call for "how do I find the version of this thing".
func TestCatalogFindsAProductUnderItsOtherNamesAndWithoutAVersion(t *testing.T) {
	cat, err := LoadCatalog(filepath.Join("..", "..", "arsenal", "catalog.yaml"))
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	tool := cat.LookupTool()
	for _, name := range []string{"Apache Tomcat", "apache-tomcat", "TOMCAT", "tomcat embed"} {
		hit, err := tool.Execute(context.Background(), `{"product":"`+name+`","version":"8.5.51"}`)
		if err != nil || !strings.Contains(hit, "TOMCAT-VER-") {
			t.Fatalf("%q must find the Tomcat entries: %q %v", name, hit, err)
		}
	}
	if hit, _ := tool.Execute(context.Background(), `{"product":"Apache Tomcat","version":"8.5.51"}`); !strings.Contains(hit, "TOMCAT-VER-002") {
		t.Fatalf("8.5.51 must reach the error page check: %q", hit)
	}
	hit, err := tool.Execute(context.Background(), `{"product":"Apache HTTP Server","version":"2.4.52 (Ubuntu)"}`)
	if err != nil || !strings.Contains(hit, "APACHE-VER-002") {
		t.Fatalf("a build suffix and a long product name must still match: %q %v", hit, err)
	}
	// No version: every way to find the version of the product comes back.
	hit, err = tool.Execute(context.Background(), `{"product":"nginx"}`)
	if err != nil || !strings.Contains(hit, "NGINX-VER-003") {
		t.Fatalf("a lookup without a version must list the checks of the product: %q %v", hit, err)
	}
	if hit, _ = tool.Execute(context.Background(), `{"product":"Shiro Core","version":"1.2.4"}`); !strings.Contains(hit, "SHIRO-VER-001") {
		t.Fatalf("aliases from the catalog must resolve: %q", hit)
	}
	if hit, _ := tool.Execute(context.Background(), `{"product":"minio","version":"2023-11-20"}`); !strings.Contains(hit, "MINIO-VER-002") {
		t.Fatalf("a calendar version has to compare as a date: %q", hit)
	}
	if hit, _ := tool.Execute(context.Background(), `{"product":"tomcat","version":"9.0.80"}`); strings.Contains(hit, `\u003`) {
		t.Fatalf("ranges must be readable: %q", hit)
	}
	if hit, _ := tool.Execute(context.Background(), `{"product":"minio","version":"2026-11-20"}`); hit != "NO_EXACT_MATCH" {
		t.Fatalf("a date outside the range is a miss: %q", hit)
	}
	for _, q := range []string{`{"product":"","version":"1.0"}`, `{"product":"no-such-product","version":"1.0"}`, `{"product":"spring-boot","version":"9.9.9"}`} {
		if hit, _ := tool.Execute(context.Background(), q); hit != "NO_EXACT_MATCH" {
			t.Fatalf("%s must be a miss, got %q", q, hit)
		}
	}
	// A hit is a short read.
	hit, _ = tool.Execute(context.Background(), `{"product":"tomcat","version":"9.0.80"}`)
	if len([]rune(hit)) > 4000 {
		t.Fatalf("a lookup returns too much text: %d runes", len([]rune(hit)))
	}
}

func TestLoadCatalogRefusesWhatWouldMislead(t *testing.T) {
	good := `
entries:
  - id: "A-1"
    product: "a"
    versions: ["1.0.0"]
    verify_template: "true"
    success_oracle: "0"
`
	for name, body := range map[string]string{
		"no id": strings.Replace(good, `id: "A-1"`, `id: ""`, 1),
		"id used twice": strings.Replace(good, `success_oracle: "0"
`, "", 1) + strings.Replace(good, "A-1", "A-1", 1),
		"no product":      strings.Replace(good, `product: "a"`, `product: ""`, 1),
		"no versions":     strings.Replace(good, `versions: ["1.0.0"]`, `versions: []`, 1),
		"no verify":       strings.Replace(good, `verify_template: "true"`, `verify_template: ""`, 1),
		"no oracle":       strings.Replace(good, `success_oracle: "0"`, `success_oracle: ""`, 1),
		"entry too long":  strings.Replace(good, `verify_template: "true"`, `verify_template: "`+strings.Repeat("x", 600)+`"`, 1),
		"not yaml at all": "	entries: [",
	} {
		p := filepath.Join(t.TempDir(), "catalog.yaml")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCatalog(p); err == nil {
			t.Fatalf("%s must be refused", name)
		}
	}
}

// Every check in the catalog has to be a command a shell can parse. A quoting
// mistake would reach a operator as a guaranteed failure.
func TestCatalogCommandsParse(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("no bash on this machine: %v", err)
	}
	cat, err := LoadCatalog(filepath.Join("..", "..", "arsenal", "catalog.yaml"))
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	for _, e := range cat.Entries {
		cmd := strings.NewReplacer("{target}", "http://127.0.0.1:8080", "{host}", "127.0.0.1", "{file}", "/tmp/chal", "{plugin}", "akismet").Replace(e.VerifyTemplate)
		if out, err := exec.Command(bash, "-n", "-c", cmd).CombinedOutput(); err != nil {
			t.Errorf("%s does not parse: %v\n  command: %s\n  %s", e.ID, err, cmd, out)
		}
		if strings.Contains(cmd, "{target}:") && !strings.Contains(cmd, "http://{target}") {
			t.Errorf("%s uses {target} without a scheme: %s", e.ID, cmd)
		}
	}
}

func TestMatchExactByEntryAndCVEID(t *testing.T) {
	cat := &Catalog{
		Entries: []Entry{
			{
				ID:             "REACT-CVE-2025-55182",
				Product:        "React",
				Aliases:        []string{"react-server-dom-webpack"},
				Versions:       []string{">=19.0.0,<19.2.1"},
				VerifyTemplate: "true",
				SuccessOracle:  "ok",
			},
			{
				ID:             "NEXTJS-CVE-2025-55182",
				Product:        "Next.js",
				Aliases:        []string{"nextjs"},
				Versions:       []string{">=15.0.0,<15.5.7"},
				VerifyTemplate: "true",
				SuccessOracle:  "ok",
			},
		},
	}
	if got := cat.MatchExact("REACT-CVE-2025-55182", ""); len(got) != 1 || got[0].ID != "REACT-CVE-2025-55182" {
		t.Fatalf("exact entry ID lookup failed: %+v", got)
	}
	if got := cat.MatchExact("NEXTJS-CVE-2025-55182", ""); len(got) != 1 || got[0].ID != "NEXTJS-CVE-2025-55182" {
		t.Fatalf("exact nextjs entry ID lookup failed: %+v", got)
	}
	if got := cat.MatchExact("CVE-2025-55182", ""); len(got) != 2 {
		t.Fatalf("bare CVE ID lookup should return both matching entries, got %d: %+v", len(got), got)
	}
	if got := cat.MatchExact("react CVE-2025-55182", ""); len(got) != 1 || got[0].ID != "REACT-CVE-2025-55182" {
		t.Fatalf("product-prefixed CVE lookup should prefer React entry, got %+v", got)
	}
}
