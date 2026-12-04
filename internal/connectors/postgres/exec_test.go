package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func TestValidateExec(t *testing.T) {
	allowed := []string{"waves", "participants", "public.surveys"}
	refused := []struct{ name, sql, want string }{
		{"empty", "  ", "empty"},
		{"select", "SELECT * FROM waves", "only DELETE or UPDATE"},
		{"insert", "INSERT INTO waves (id) VALUES (1)", "only DELETE or UPDATE"},
		{"ddl", "DROP TABLE waves", "only DELETE or UPDATE"},
		{"truncate", "TRUNCATE waves", "only DELETE or UPDATE"},
		{"merge", "MERGE INTO waves w USING participants p ON w.id = p.wave_id WHEN MATCHED THEN DELETE", "only DELETE or UPDATE"},
		{"do", "DO $$ BEGIN DELETE FROM waves WHERE id = 1; END $$", "only DELETE or UPDATE"},
		{"call", "CALL cleanup(1)", "only DELETE or UPDATE"},
		{"copy", "COPY waves TO STDOUT", "only DELETE or UPDATE"},
		{"set", "SET search_path = other", "only DELETE or UPDATE"},
		{"explain delete", "EXPLAIN DELETE FROM waves WHERE id = 1", "only DELETE or UPDATE"},
		{"explain analyze delete", "EXPLAIN ANALYZE DELETE FROM waves WHERE id = 1", "only DELETE or UPDATE"},
		{"two statements", "DELETE FROM waves WHERE id = 1; DELETE FROM participants WHERE id = 2", "exactly one statement"},
		{"two statements comment between", "DELETE FROM waves WHERE id = 1; /* x */ DROP TABLE waves", "exactly one statement"},
		{"string then statement", `DELETE FROM waves WHERE name = '\'; DROP TABLE waves`, "exactly one statement"},
		{"quoted mixed-case target", `DELETE FROM "Waves" WHERE id = 1`, "mixed-case"},
		{"quoted mixed-case schema", `DELETE FROM "Public".waves WHERE id = 1`, "mixed-case"},
		{"quoted mixed-case update", `UPDATE "Waves" SET name = 'x' WHERE id = 1`, "mixed-case"},
		{"quoted mixed-case subquery", `DELETE FROM waves WHERE id IN (SELECT wave_id FROM "Participants")`, "mixed-case"},
		{"try advisory lock", "DELETE FROM waves WHERE pg_try_advisory_lock(1)", "pg_try_advisory_lock"},
		{"stat reset", "DELETE FROM waves WHERE id = 1 AND pg_stat_reset() IS NULL", "pg_stat_reset"},
		{"delete no where", "DELETE FROM waves", "WHERE"},
		{"update no where", "UPDATE waves SET name = 'x'", "WHERE"},
		{"top-level with", "WITH d AS (SELECT 1) DELETE FROM waves WHERE id IN (SELECT * FROM d)", "WITH"},
		{"nested delete in where subquery", "DELETE FROM waves WHERE id IN (WITH d AS (DELETE FROM participants WHERE id = 1 RETURNING wave_id) SELECT wave_id FROM d)", "WITH"},
		{"select with in subquery", "UPDATE waves SET name = 'x' WHERE id IN (WITH d AS (SELECT 1) SELECT * FROM d)", "WITH"},
		{"returning", "DELETE FROM waves WHERE id = 1 RETURNING *", "RETURNING"},
		{"update returning", "UPDATE waves SET name = 'x' WHERE id = 1 RETURNING id", "RETURNING"},
		{"current of", "DELETE FROM waves WHERE CURRENT OF c", "CURRENT OF"},
		{"denied func in where", "DELETE FROM waves WHERE id = pg_sleep(1)::int", "pg_sleep"},
		{"denied func in set", "UPDATE waves SET id = nextval('s') WHERE id = 1", "nextval"},
		{"target outside", "DELETE FROM secrets WHERE id = 1", "secrets"},
		{"update target outside", "UPDATE secrets SET v = 1 WHERE id = 1", "secrets"},
		{"using outside", "DELETE FROM waves USING secrets s WHERE s.id = waves.id", "secrets"},
		{"update from outside", "UPDATE waves SET name = s.v FROM secrets s WHERE s.id = waves.id", "secrets"},
		{"subquery outside", "DELETE FROM waves WHERE id IN (SELECT id FROM secrets)", "secrets"},
		{"schema outside", "DELETE FROM other.waves WHERE id = 1", "other.waves"},
	}
	for _, c := range refused {
		err := ValidateExec(c.sql, allowed)
		if err == nil {
			t.Errorf("%s: allowed, want refused", c.name)
			continue
		}
		if c.want != "" && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q, want it to contain %q", c.name, err, c.want)
		}
	}
	if err := ValidateExec("DELETE FROM waves WHERE id = 1", nil); err == nil || !strings.Contains(err.Error(), "pg_allowed_tables") {
		t.Errorf("empty allow-list: error %v, want a pg_allowed_tables refusal", err)
	}
	for _, q := range []string{
		"DELETE FROM waves WHERE id = 1",
		"DELETE FROM waves WHERE id = 1;;",
		"DELETE FROM ONLY waves WHERE id = 1",
		"DELETE FROM WAVES WHERE ID = 1",
		`DELETE FROM "waves" WHERE id = 1`,
		"DELETE FROM waves USING participants p WHERE p.wave_id = waves.id AND p.id = 3",
		"UPDATE waves SET name = p.name FROM participants p WHERE p.wave_id = waves.id",
		"UPDATE public.surveys SET closed = true WHERE id IN (SELECT wave_id FROM participants)",
	} {
		if err := ValidateExec(q, allowed); err != nil {
			t.Errorf("%q refused: %v", q, err)
		}
	}
}

// fakeTx records the calls ExecuteWrite makes.
type fakeTx struct {
	calls                          []string
	setErr, execErr, commitErr     error
	affected                       int64
}

type fakeResult int64

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return int64(r), nil }

// errResult is a result whose row count cannot be read.
type errResult struct{}

func (errResult) LastInsertId() (int64, error) { return 0, nil }
func (errResult) RowsAffected() (int64, error) { return 0, errors.New("no tag") }

func (f *fakeTx) ExecContext(ctx context.Context, q string, args ...interface{}) (sql.Result, error) {
	f.calls = append(f.calls, "exec:"+q)
	return fakeResult(0), f.setErr
}
func (f *fakeTx) PrepareContext(ctx context.Context, q string) (*sql.Stmt, error) {
	return nil, errors.New("not used")
}
func (f *fakeTx) Commit() error   { f.calls = append(f.calls, "commit"); return f.commitErr }
func (f *fakeTx) Rollback() error { f.calls = append(f.calls, "rollback"); return nil }

func TestExecuteWrite(t *testing.T) {
	const q = "DELETE FROM waves WHERE id = 1"
	cases := []struct {
		name                       string
		affected                   int64
		max                        int
		preview                    bool
		beginErr, setErr, execErr  error
		commitErr                  error
		wantCalls                  string
		wantErr                    string
		wantCommitted              bool
	}{
		{name: "commit", affected: 2, max: 100, wantCalls: "set|prepared|commit|rollback", wantCommitted: true},
		{name: "preview", affected: 2, max: 100, preview: true, wantCalls: "set|prepared|rollback"},
		{name: "over cap", affected: 101, max: 100, wantCalls: "set|prepared|rollback", wantErr: "over the cap of 100"},
		{name: "over cap with preview", affected: 5, max: 4, preview: true, wantCalls: "set|prepared|rollback", wantErr: "over the cap of 4"},
		{name: "at cap", affected: 4, max: 4, wantCalls: "set|prepared|commit|rollback", wantCommitted: true},
		{name: "begin error", beginErr: errors.New("no conn"), max: 100, wantCalls: "", wantErr: "beginning transaction"},
		{name: "set local error", setErr: errors.New("boom"), max: 100, wantCalls: "set|rollback", wantErr: "statement timeout"},
		{name: "exec error", execErr: errors.New("canceling statement due to statement timeout"), max: 100, wantCalls: "set|prepared|rollback", wantErr: "statement timeout"},
		{name: "commit error", affected: 1, max: 100, commitErr: errors.New("conn lost"), wantCalls: "set|prepared|commit|rollback", wantErr: "not confirmed"},
	}
	for _, c := range cases {
		tx := &fakeTx{setErr: c.setErr, commitErr: c.commitErr}
		var opts *sql.TxOptions
		conn := &Connector{
			begin: func(ctx context.Context, o *sql.TxOptions) (writeTx, error) {
				opts = o
				if c.beginErr != nil {
					return nil, c.beginErr
				}
				return tx, nil
			},
			prepared: func(ctx context.Context, w writeTx, query string) (sql.Result, error) {
				tx.calls = append(tx.calls, "prepared:"+query)
				if c.execErr != nil {
					return nil, c.execErr
				}
				return fakeResult(c.affected), nil
			},
		}
		res, err := conn.ExecuteWrite(context.Background(), q, c.max, c.preview)
		var short []string
		for _, call := range tx.calls {
			switch {
			case call == "exec:SET LOCAL statement_timeout = 5000":
				short = append(short, "set")
			case call == "prepared:"+q:
				short = append(short, "prepared")
			default:
				short = append(short, call)
			}
		}
		if got := strings.Join(short, "|"); got != c.wantCalls {
			t.Errorf("%s: calls %q, want %q", c.name, got, c.wantCalls)
		}
		if opts == nil || opts.ReadOnly {
			t.Errorf("%s: tx options %+v, want read-write", c.name, opts)
		}
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s: error %v, want %q", c.name, err, c.wantErr)
			}
			if res != nil {
				t.Errorf("%s: result %+v on error", c.name, res)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error %v", c.name, err)
			continue
		}
		if res.Affected != c.affected || res.Committed != c.wantCommitted {
			t.Errorf("%s: result %+v, want affected %d committed %v", c.name, res, c.affected, c.wantCommitted)
		}
	}
	var capErr *CapExceeded
	conn := &Connector{
		begin:    func(context.Context, *sql.TxOptions) (writeTx, error) { return &fakeTx{}, nil },
		prepared: func(context.Context, writeTx, string) (sql.Result, error) { return fakeResult(7), nil },
	}
	if _, err := conn.ExecuteWrite(context.Background(), q, 3, false); !errors.As(err, &capErr) || capErr.Affected != 7 || capErr.Max != 3 {
		t.Errorf("cap error %v, want *CapExceeded{7, 3}", err)
	}
	tx := &fakeTx{}
	conn = &Connector{
		begin:    func(context.Context, *sql.TxOptions) (writeTx, error) { return tx, nil },
		prepared: func(context.Context, writeTx, string) (sql.Result, error) { return errResult{}, nil },
	}
	if res, err := conn.ExecuteWrite(context.Background(), q, 3, false); err == nil || !strings.Contains(err.Error(), "affected rows") || res != nil {
		t.Errorf("RowsAffected error: result %v error %v, want an affected-rows error", res, err)
	}
	if strings.Contains(strings.Join(tx.calls, "|"), "commit") {
		t.Errorf("RowsAffected error committed: %v", tx.calls)
	}
}
