package operators

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/runtime"
)

func TestSemanticProbeKeyAndLanes(t *testing.T) {
	k1, ok1 := SemanticProbeKey("curl -s http://10.0.1.5:8080/login")
	k2, ok2 := SemanticProbeKey("timeout 10 curl -s http://10.0.9.42:8080/login 2>&1 | head -n 50")
	if !ok1 || !ok2 || k1 == "" || k1 != k2 {
		t.Fatalf("expected identical normalized probe keys, got (%q,%v) vs (%q,%v)", k1, ok1, k2, ok2)
	}
	if _, ok := SemanticProbeKey("curl -X POST -d 'a=1' http://10.0.1.5/login"); ok {
		t.Fatal("POST curl must not be treated as cacheable read-only probe")
	}
	if _, ok := SemanticProbeKey("curl -s http://10.0.1.5/a -o /tmp/a"); ok {
		t.Fatal("curl with -o must not be treated as cacheable read-only probe")
	}

	lc := newLaneCoordinator()
	if !lc.AcquireLane("c-03", "lane_a", "web", "op_1") {
		t.Fatal("first AcquireLane should succeed")
	}
	if lc.AcquireLane("c-03", "lane_a", "web", "op_2") {
		t.Fatal("duplicate AcquireLane on same (lane, scope) must fail")
	}
	// Wrong owner cannot release.
	lc.ReleaseLane("c-03", "lane_a", "web", "op_2")
	if lc.AcquireLane("c-03", "lane_a", "web", "op_2") {
		t.Fatal("lane released by non-owner")
	}
	lc.ReleaseLane("c-03", "lane_a", "web", "op_1")
	if !lc.AcquireLane("c-03", "lane_a", "web", "op_2") {
		t.Fatal("AcquireLane after owner release should succeed")
	}

	// Dedup cache hit & force bypass.
	lc.storeProbe("c-03", k1, cachedProbe{operatorID: "op_1", summary: "HTTP 200 ok", expiresAt: time.Now().Add(time.Minute)})
	tool := &dedupBashTool{
		inner:       runtime.NewBashTool(t.TempDir(), "", "", nil, "c-03", nil),
		coord:       lc,
		challengeID: "c-03",
		operatorID:  "op_2",
	}
	out, err := tool.Execute(context.Background(), `{"command":"curl -s http://10.0.1.5:8080/login"}`)
	if err != nil || !strings.Contains(out, "[DEDUP]") || lc.DedupHits() != 1 {
		t.Fatalf("expected [DEDUP] hit, got err=%v hits=%d out=%s", err, lc.DedupHits(), out)
	}
	// Test force bypass on the exact cached key using an instant local refused port.
	kl, ok := SemanticProbeKey("curl -s http://127.0.0.1:1/nope")
	if !ok {
		t.Fatal("expected local curl to be cacheable")
	}
	lc.storeProbe("c-03", kl, cachedProbe{operatorID: "op_1", summary: "cached", expiresAt: time.Now().Add(time.Minute)})
	outExact, _ := tool.Execute(context.Background(), `{"command":"curl -s http://127.0.0.1:1/nope","force":true}`)
	if strings.Contains(outExact, "[DEDUP]") {
		t.Fatalf("force:true must bypass exact cached key, got %s", outExact)
	}
}
