package server

import (
	"testing"

	"github.com/external_gateway/internal/config"
)

// pg_allow_all_tables opens every table to the read ops only: postgres.exec
// keeps the explicit pg_allowed_tables list.
func TestPgAllowAllTablesReadOnly(t *testing.T) {
	p := config.WorkspacePolicy{PgAllowedTables: []string{"public.*"}, PgAllowAllTables: true}
	if _, err := pgDescribeSchema(p.PgReadTables(), "public", "betting", "fixture_template"); err != nil {
		t.Errorf("allow-all: describe betting.fixture_template refused: %v", err)
	}
	if got := p.PgAllowedTables; len(got) != 1 || got[0] != "public.*" {
		t.Errorf("exec list changed: %v", got)
	}
	p.PgAllowAllTables = false
	if _, err := pgDescribeSchema(p.PgReadTables(), "public", "betting", "fixture_template"); err == nil {
		t.Error("switch off: betting.fixture_template should be refused")
	}
}
