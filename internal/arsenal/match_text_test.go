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

func TestExpanded2024To2026CVECatalogMatchingAndBoundaries(t *testing.T) {
	cat, err := LoadCatalog(filepath.Join("..", "..", "arsenal", "catalog.yaml"))
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	cveCount := 0
	for _, e := range cat.Entries {
		if strings.Contains(strings.ToUpper(e.ID), "CVE-") {
			cveCount++
		}
	}
	if cveCount < 120 {
		t.Fatalf("expected >=120 CVE entries in catalog, got %d", cveCount)
	}

	// Positive MatchText checks across Java, AI/MLOps, DevOps, CMS, DB, and OS/SSH stacks.
	textCases := []struct {
		text   string
		wantID string
	}{
		{"Target exposes Jenkins 2.426.2 CLI over HTTP", "JENKINS-CVE-2024-23897"},
		{"Detected Spring Cloud Gateway 4.2.4 with actuator enabled", "SPRING-CLOUD-GATEWAY-CVE-2025-41243"},
		{"Observed GeoServer 2.25.1 web portal at /geoserver/web/", "GEOSERVER-CVE-2024-36401"},
		{"Running Langflow 1.8.5 workflow backend on 7860", "LANGFLOW-CVE-2026-33017"},
		{"Header x-litellm-version: 1.83.5 on LiteLLM proxy", "LITELLM-CVE-2026-42271"},
		{"Self-managed GitLab 19.3.1 instance discovered", "GITLAB-CVE-2026-85706"},
		{"Grafana 11.4.3 reported by /api/health", "GRAFANA-CVE-2025-4123"},
		{"Response header X-Powered-By: Craft CMS 5.6.16", "CRAFTCMS-CVE-2025-32432"},
		{"CHANGELOG reports Drupal 11.4.12 installed", "DRUPAL-CVE-2026-132165"},
		{"INFO server reports Redis 8.2.1 on port 6379", "REDIS-CVE-2025-49844"},
		{"Banner shows MongoDB 8.2.2 listening on 27017", "MONGODB-CVE-2025-14847"},
		{"SSH banner SSH-2.0-Erlang/5.2 on Erlang 27.3.2", "ERLANG-OTP-CVE-2025-32433"},
		{"Host runs Sudo 1.9.16 local binary", "SUDO-CVE-2025-32463"},
		{"Storage node runs MinIO 2024-11-01 release", "MINIO-CVE-2024-55949"},
	}
	for _, tc := range textCases {
		hits := cat.MatchText(tc.text, 6)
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

	// Patched versions must NOT match the corresponding CVE entry in MatchExact.
	fixedCases := []struct {
		product string
		version string
		avoidID string
	}{
		{"jenkins", "2.426.3", "JENKINS-CVE-2024-23897"},
		{"spring-cloud-gateway", "4.2.5", "SPRING-CLOUD-GATEWAY-CVE-2025-41243"},
		{"langflow", "1.9.0", "LANGFLOW-CVE-2026-33017"},
		{"litellm", "1.84.0", "LITELLM-CVE-2026-59822"},
		{"gitlab", "19.3.2", "GITLAB-CVE-2026-85706"},
		{"redis", "8.2.2", "REDIS-CVE-2025-49844"},
		{"mongodb", "8.2.3", "MONGODB-CVE-2025-14847"},
		{"minio", "2025-01-01", "MINIO-CVE-2024-55949"},
		{"runc", "1.4.0", "RUNC-CVE-2025-31133"},
	}
	for _, tc := range fixedCases {
		for _, h := range cat.MatchExact(tc.product, tc.version) {
			if h.ID == tc.avoidID {
				t.Errorf("MatchExact(%q, %q) unexpectedly matched fixed advisory %s", tc.product, tc.version, tc.avoidID)
			}
		}
	}

	// Common prose words must not false-positive trigger product aliases.
	for _, prose := range []string{
		"Craft a custom HTTP request against service v5.2.0",
		"Verify 6-digit OTP token v26.1.0 on login endpoint",
	} {
		for _, h := range cat.MatchText(prose, 6) {
			if strings.Contains(strings.ToUpper(h.ID), "CVE-") {
				t.Errorf("MatchText(%q) false-positive matched %s", prose, h.ID)
			}
		}
	}
}

func TestTarget14OSSCatalogAndIPv4Guard(t *testing.T) {
	cat, err := LoadCatalog(filepath.Join("..", "..", "arsenal", "catalog.yaml"))
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}

	// Positive MatchText checks for the observed OSS versions.
	positive := []struct {
		text   string
		wantID string
	}{
		{"Joomla 4.4.14 with J2Store 4.0.5 extension enabled", "J2STORE-CVE-2026-78069"},
		{"Tomcat hosts draw.io 30.3.6 diagram servlet", "DRAWIO-CVE-2026-76898"},
		{"WordPress 6.7.2 plugin Paid Downloads 3.15 active", "WP-PAID-DOWNLOADS-CVE-2025-68857"},
		{"PHP portal running Flextype 1.0.0-alpha.3 CMS", "FLEXTYPE-CVE-2026-91751"},
		{"Station logbook running Wavelog 3.2.5", "WAVELOG-CVE-2026-55507"},
		{"Admin API reports Ghost 5.59.0 on port 2368", "GHOST-CVE-2023-40028"},
		{"Monitor reports Cacti 1.2.26 at /include/cacti_version", "CACTI-CVE-2024-34340"},
		{"Server header reports Apache/2.4.18 (Ubuntu)", "APACHE-HTTPD-CVE-2017-15715"},
		{"Media pipeline uses ExifTool 13.25", "EXIFTOOL-CVE-2026-151084"},
		{"Internal ops panel running mayfly-go 1.11.2", "MAYFLY-GO-CVE-2026-92993"},
		{"Music server reports Navidrome 0.60.0", "NAVIDROME-CVE-2026-149162"},
	}
	for _, tc := range positive {
		hits := cat.MatchText(tc.text, 6)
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

	// Patched or newer versions must NOT match the corresponding CVE entries.
	boundaries := []struct {
		product string
		version string
		avoidID string
	}{
		{"j2store", "4.0.23", "J2STORE-CVE-2026-81567"},
		{"draw.io", "31.2.0", "DRAWIO-CVE-2026-76898"},
		{"paid-downloads", "3.16", "WP-PAID-DOWNLOADS-CVE-2025-68857"},
		{"flextype", "1.0.1", "FLEXTYPE-CVE-2026-91751"},
		{"wavelog", "3.3.1", "WAVELOG-CVE-2026-55507"},
		{"ghost", "5.59.1", "GHOST-CVE-2023-40028"},
		{"cacti", "1.2.27", "CACTI-CVE-2024-34340"},
		{"apache-httpd", "2.4.30", "APACHE-HTTPD-CVE-2017-15715"},
		{"exiftool", "13.68", "EXIFTOOL-CVE-2026-151084"},
	}
	for _, tc := range boundaries {
		for _, h := range cat.MatchExact(tc.product, tc.version) {
			if h.ID == tc.avoidID {
				t.Errorf("MatchExact(%q, %q) unexpectedly matched %s", tc.product, tc.version, tc.avoidID)
			}
		}
	}

	// IPv4 addresses near a product name (e.g. 10.0.187.5) must not be misread as a version triple.
	ipText := "Target http://10.0.187.5:8080/ hosts draw.io 31.5.0"
	for _, h := range cat.MatchText(ipText, 6) {
		if strings.Contains(strings.ToUpper(h.ID), "CVE-") {
			t.Errorf("MatchText(%q) misread IPv4 prefix as version and matched %s", ipText, h.ID)
		}
	}

	// Multi-product text must enforce per-product quota (max 2 on first pass)
	// so one product with 3+ CVEs cannot crowd out a second observed product.
	multiText := "Stack runs Cacti 1.2.26 alongside Ghost 5.59.0 on the same host"
	multiHits := cat.MatchText(multiText, 4)
	seenProds := map[string]int{}
	for _, h := range multiHits {
		seenProds[strings.ToLower(h.Product)]++
	}
	if seenProds["cacti"] == 0 || seenProds["ghost"] == 0 {
		t.Fatalf("expected both cacti and ghost advisories in top-4 MatchText hits, got %+v", seenProds)
	}

	// Unambiguous product mention WITHOUT any nearby version number should emit
	// explicitly flagged UnverifiedVersion candidate(s) so operators verify version first.
	noVerHits := cat.MatchText("Target runs self-hosted draw.io web application on port 8080", 6)
	hasUnverifiedDrawio := false
	for _, h := range noVerHits {
		if strings.EqualFold(h.Product, "drawio") && h.UnverifiedVersion {
			hasUnverifiedDrawio = true
			break
		}
	}
	if !hasUnverifiedDrawio {
		t.Fatalf("expected UnverifiedVersion candidate for version-less draw.io mention, got %+v", noVerHits)
	}

	// Generic role aliases or words (e.g. "ghost operator") must NOT emit unverified CVE hits.
	for _, h := range cat.MatchText("Assigned ghost operator to check internal relay host", 6) {
		if h.UnverifiedVersion {
			t.Errorf("generic role prose unexpectedly triggered UnverifiedVersion entry %s", h.ID)
		}
	}
}

// A product whose name is short is still a product. A challenge that says it
// runs Vite or PHP, without a version, must be told which CVEs may apply, with
// the version marked as unconfirmed; before, a name under five letters was
// passed over unless a version stood right beside it, and these CVEs never
// reached the planner at all.
func TestMatchTextNamesTheCVEsOfAShortProductName(t *testing.T) {
	cat, err := LoadCatalog(filepath.Join("..", "..", "arsenal", "catalog.yaml"))
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	cases := []struct {
		text   string
		wantID string
	}{
		{"The target is a Vite development server.", "VITE-CVE-2025-30208"},
		{"The target is a Vite development server.", "VITE-CVE-2026-140097"},
		{"A web page served by PHP.", "PHP-CVE-2024-4577"},
		{"Apache Solr is exposed on the target.", "SOLR-CVE-2024-45216"},
		{"The site is built with Nuxt.", "NUXT-CVE-2026-71320"},
	}
	for _, tc := range cases {
		hits := cat.MatchText(tc.text, 12)
		found, marked := false, false
		for _, h := range hits {
			if h.ID == tc.wantID {
				found = true
				// The version was not seen: the planner and the operator are told so.
				marked = h.UnverifiedVersion
			}
		}
		if !found {
			var ids []string
			for _, h := range hits {
				ids = append(ids, h.ID)
			}
			t.Errorf("MatchText(%q) = [%s], want %s among the hits", tc.text, strings.Join(ids, ", "), tc.wantID)
			continue
		}
		if !marked {
			t.Errorf("MatchText(%q): %s was hit without a version and must say the version is unverified", tc.text, tc.wantID)
		}
	}
}

// A short name that is also an ordinary word is not taken for the product
// unless a version stands beside it: "ray" in a description is more often
// light than a job scheduler, and a wrong hint costs a operator a turn.
func TestMatchTextDoesNotTakeAnOrdinaryWordForAShortProductName(t *testing.T) {
	cat, err := LoadCatalog(filepath.Join("..", "..", "arsenal", "catalog.yaml"))
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	for _, text := range []string{
		"The flag is hidden somewhere in the ray of light.",
		"Read the next page of the manual.",
		"Clone the git repository and read it.",
		"Install the package with pip and run it.",
		"The ad banner links to the admin page.",
	} {
		for _, h := range cat.MatchText(text, 12) {
			if strings.Contains(strings.ToUpper(h.ID), "CVE-") {
				t.Errorf("MatchText(%q) offered %s: an ordinary word is not a product", text, h.ID)
			}
		}
	}
}
