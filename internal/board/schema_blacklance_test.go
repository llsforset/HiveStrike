package board

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestFreshBlacklanceSchemaTablesAndColumns(t *testing.T) {
	ctx := context.Background()
	b, err := Open(filepath.Join(t.TempDir(), "blacklance.db"))
	if err != nil {
		t.Fatalf("open fresh board: %v", err)
	}
	defer b.Close()

	rows, err := b.DB().QueryContext(ctx, `SELECT name, sql FROM sqlite_master WHERE sql IS NOT NULL`)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer rows.Close()
	var ddls []string
	for rows.Next() {
		var name, ddl string
		if err := rows.Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		ddls = append(ddls, name+" "+ddl)
	}
	joined := strings.ToLower(strings.Join(ddls, "\n"))
	for _, required := range []string{"operator_runs", "operator_calls", "operator_looks", "creator_operator", "owner_operator", "priority_base"} {
		if !strings.Contains(joined, required) {
			t.Fatalf("fresh SQLite schema missing required BlackLance identifier %q", required)
		}
	}
}
