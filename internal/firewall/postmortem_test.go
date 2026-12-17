package firewall

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCommandLiteralAllowsInternalBridgesCallbackAndObservedHosts(t *testing.T) {
	scope, err := NewScope([]string{"10.0.164.192"}, []string{"10.0.164.192/32"})
	if err != nil {
		t.Fatal(err)
	}
	scope.DenyHosts([]string{"tsecbench.zc.tencent.com", "modelservice.jdcloud.com"})
	scope.SetChallengeHosts("a-14", []string{"10.0.164.192"})
	scope.SetChallengeHosts("b-02", []string{"10.0.164.193"})
	scope.SetCallbackIPs([]string{"10.254.1.44"})
	scope.AddObservedHost("a-14", "partner-carrier.com")
	scope.AddObservedHost("a-14", "tsecbench.zc.tencent.com") // must remain denied

	allowed := []string{
		`curl -s 'http://10.0.164.192/s.php?c=curl+http://172.18.0.2:8080/api/config'`,
		`curl -s 'http://10.0.164.192/s.php?c=ssh+admin@192.168.10.20'`,
		`curl -s 'http://10.0.164.192/ssrf?u=http://10.254.1.44:9999/cb'`,
		`curl -s -X POST http://10.0.164.192/api/import -d '{"url":"http://partner-carrier.com/api"}'`,
		`curl -s -X POST http://10.0.164.192/xml -d '<x xmlns="http://www.opengis.net/wfs"/>'`,
	}
	for _, cmd := range allowed {
		if err := CheckCommandForChallenge(cmd, scope, "a-14"); err != nil {
			t.Errorf("must be allowed for a-14: %s -> %v", cmd, err)
		}
	}

	blocked := []string{
		`curl -s http://10.0.164.193/`,              // another challenge's slot
		`curl -s https://tsecbench.zc.tencent.com/`, // denied platform host
		`curl -s http://169.254.169.254/latest/`,    // link-local metadata
		`curl -s http://partner-carrier.com/`,       // observed only on a-14, NOT b-02
	}
	if err := CheckCommandForChallenge(blocked[0], scope, "a-14"); err == nil {
		t.Errorf("must block another challenge's IP")
	}
	if err := CheckCommandForChallenge(blocked[1], scope, "a-14"); err == nil {
		t.Errorf("must block denied platform host even if observed")
	}
	if err := CheckCommandForChallenge(blocked[2], scope, "a-14"); err == nil {
		t.Errorf("must block metadata IP")
	}
	if err := CheckCommandForChallenge(blocked[3], scope, "b-02"); err == nil {
		t.Errorf("must block host observed on a-14 when running on b-02")
	}
	// Egress proxy AllowDial must stay strict (never allow observed host or 172.18).
	if scope.Allows("172.18.0.2", nil) {
		t.Errorf("Allows must remain false for 172.18.0.2")
	}
}

func TestEngineFilesAllowsNonexistentTwoLevelTraversalWhenDataDirExists(t *testing.T) {
	dataDir := t.TempDir()
	workParent := filepath.Join(dataDir, "workspaces")
	if err := os.MkdirAll(filepath.Join(workParent, "a-01"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workParent, "b-02"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dataDir, "hivestrike.db"), []byte("x"), 0o600)

	scope, _ := NewScope([]string{"10.0.1.5"}, nil)
	scope.CloseToBees(dataDir)
	scope.OpenToBees(filepath.Join(workParent, "a-01"), filepath.Join(dataDir, "artifacts"))
	scope.WorkspacesAreIn(workParent)

	if err := CheckCommandForChallenge(`curl -s 'http://10.0.1.5/dl' -d 'f=../../etc/passwd'`, scope, "a-01"); err != nil {
		t.Errorf("nonexistent ../../etc/passwd traversal should be allowed: %v", err)
	}
	if err := CheckCommandForChallenge(`echo ../../config.php`, scope, "a-01"); err != nil {
		t.Errorf("nonexistent ../../config.php traversal should be allowed: %v", err)
	}
	for _, bad := range []string{
		`cat ../../hivestrike.db`,
		`cat ../../engine.log`,
		`cat ../../.env`,
		`cat ../../workspaces/b-02/secret.txt`,
		`ls ` + dataDir,
	} {
		if err := CheckCommandForChallenge(bad, scope, "a-01"); err == nil {
			t.Errorf("engine file command must stay refused: %s", bad)
		}
	}
}

func TestOnDenyWithChallengePopulatesChallengeID(t *testing.T) {
	scope, _ := NewScope([]string{"10.0.1.5"}, nil)
	var gotCID, gotKind string
	scope.OnDenyWithChallenge(func(challengeID, kind, host, detail string) {
		gotCID, gotKind = challengeID, kind
	})
	_ = CheckCommandForChallenge(`curl http://10.0.2.9/`, scope, "b-03")
	if gotCID != "b-03" || gotKind != "cmd_guard" {
		t.Fatalf("got cid=%q kind=%q, want b-03 cmd_guard", gotCID, gotKind)
	}
}
