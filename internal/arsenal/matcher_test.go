package arsenal

import (
	"testing"
)

func TestMatchTieredConflictPruningAndCapabilities(t *testing.T) {
	cat := &Catalog{
		Entries: []Entry{
			{
				ID:          "CVE-2024-4577",
				Product:     "PHP-CGI",
				Aliases:     []string{"php", "php-cgi"},
				Versions:    []string{"8.1"},
				Fingerprint: "PHP-CGI Windows XAMPP argument injection",
				Pitfall:     "Windows only PHP-CGI soft-hyphen bug",
			},
			{
				ID:          "CVE-2024-6387",
				Product:     "OpenSSH",
				Aliases:     []string{"openssh", "ssh"},
				Versions:    []string{"8.9p1"},
				Fingerprint: "OpenSSH 8.9p1 regreSSHion",
			},
			{
				ID:                "CUSTOM-PHP-UPLOAD",
				Product:           "PHP",
				Aliases:           []string{"php"},
				Fingerprint:       "PHP web file upload filter bypass",
				UnverifiedVersion: true,
			},
		},
	}

	// 1. Confirmed Linux + PHP-FPM must prune Windows PHP-CGI CVE-2024-4577,
	// while retaining unknown-version compatible entries in Tier 2.
	profLinuxPHP := InferAssetProfile("Linux Ubuntu nginx php-fpm /var/www/html upload form .php", false)
	if profLinuxPHP.OS != "linux" || profLinuxPHP.Runtime != "php-fpm" {
		t.Fatalf("unexpected profile: %+v", profLinuxPHP)
	}
	matches := cat.MatchTiered(profLinuxPHP, 5)
	for _, m := range matches {
		if m.Entry != nil && m.Entry.ID == "CVE-2024-4577" {
			t.Fatalf("CVE-2024-4577 (Windows PHP-CGI) must be pruned on Linux PHP-FPM")
		}
	}
	var sawTier3 bool
	for _, m := range matches {
		if m.Tier == 3 && len(m.RecommendedSkills) > 0 {
			sawTier3 = true
		}
	}
	if !sawTier3 {
		t.Fatalf("expected Tier-3 capability recommendation in %+v", matches)
	}

	// 2. Patched Ubuntu backport OpenSSH 8.9p1 Ubuntu-3ubuntu0.14 must prune CVE-2024-6387.
	profSSH := InferAssetProfile("SSH-2.0-OpenSSH_8.9p1 Ubuntu-3ubuntu0.14 Linux", false)
	if !conflictsWithProfile(cat.Entries[1], profSSH) {
		t.Fatalf("expected patched Ubuntu backport to prune CVE-2024-6387")
	}

	// 3. Unknown OS/runtime must NOT prune Windows PHP-CGI (unknown != conflict).
	profUnknown := InferAssetProfile("X-Powered-By: PHP/8.1.2", false)
	if profUnknown.OS != "" || profUnknown.Runtime != "" {
		t.Fatalf("expected empty OS/Runtime for unknown banner, got %+v", profUnknown)
	}
	if conflictsWithProfile(cat.Entries[0], profUnknown) {
		t.Fatalf("unknown OS/runtime must never conflict-prune candidate entry")
	}

	// 4. SemVer range conflict pruning: PHP 5.6.40 must prune >=8.1 advisory.
	entryV8 := Entry{ID: "CVE-TEST-PHP8", Product: "PHP", Versions: []string{">=8.1,<8.4"}}
	if !conflictsWithProfile(entryV8, InferAssetProfile("X-Powered-By: PHP/5.6.40", false)) {
		t.Fatalf("expected PHP 5.6.40 to conflict-prune >=8.1,<8.4")
	}
	if conflictsWithProfile(entryV8, InferAssetProfile("X-Powered-By: PHP/8.2.10", false)) {
		t.Fatalf("expected PHP 8.2.10 to match >=8.1,<8.4")
	}
}
