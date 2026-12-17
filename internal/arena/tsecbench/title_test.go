package tsecbench

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/llsforset/HiveStrike/internal/arena"
)

func TestTitleOfTruncatesByRuneNotByte(t *testing.T) {
	desc := "这是一套企业级 Serverless 云函数管理控制台。\n\n平台最近刚完成一次认证网关和运行时链路迁移。静态资源服务与登录流程看起来都很正常。"
	got := titleOf(arena.ChallengeInfo{ID: "a-18", Description: desc})
	if !utf8.ValidString(got) {
		t.Fatalf("titleOf produced invalid UTF-8: %q", got)
	}
	if strings.Contains(got, "\n") {
		t.Fatalf("titleOf must flatten newlines: %q", got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected ellipsis suffix, got %q", got)
	}
}
