package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"

	pgparserparser "github.com/pgplex/pgparser/parser"
	pgparsernodes "github.com/pgplex/pgparser/nodes"
)

// ValidateExec checks agent SQL for postgres.exec (EG0081) before any secret is
// resolved or connection opened: exactly one DELETE or UPDATE with a WHERE
// clause, no WITH, RETURNING, WHERE CURRENT OF or nested data-modifying
// statement, no denied function, and every table inside pg_allowed_tables. An
// empty allow-list refuses everything (fail closed).
func ValidateExec(query string, allowed []string) error {
	if len(allowed) == 0 {
		return fmt.Errorf("postgres.exec needs pg_allowed_tables; none is configured for this workspace")
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return fmt.Errorf("empty statement")
	}
	stmts, err := pgparserparser.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("sql parse error: %w", err)
	}
	if stmts == nil || stmts.Len() != 1 {
		n := 0
		if stmts != nil {
			n = stmts.Len()
		}
		return fmt.Errorf("exactly one statement allowed (got %d)", n)
	}
	item := stmts.Items[0]
	switch s := item.(type) {
	case *pgparsernodes.DeleteStmt:
		if err := checkWriteShape("DELETE", s.WhereClause, s.WithClause, s.ReturningList); err != nil {
			return err
		}
		if err := checkNested(s.Relation, s.UsingClause, s.WhereClause); err != nil {
			return err
		}
	case *pgparsernodes.UpdateStmt:
		if err := checkWriteShape("UPDATE", s.WhereClause, s.WithClause, s.ReturningList); err != nil {
			return err
		}
		if err := checkNested(s.Relation, s.TargetList, s.FromClause, s.WhereClause); err != nil {
			return err
		}
	default:
		name := "statement"
		if item != nil {
			name = pgparsernodes.NodeTagName(item.Tag())
		}
		return fmt.Errorf("only DELETE or UPDATE allowed (got %s)", name)
	}
	var refs []tableRef
	if err := walkTables(item, map[string]bool{}, &refs); err != nil {
		return err
	}
	for _, ref := range refs {
		if !tableAllowed(ref, allowed) {
			full := ref.name
			if ref.schema != "" {
				full = ref.schema + "." + ref.name
			}
			return fmt.Errorf("table %q is not permitted by pg_allowed_tables", full)
		}
	}
	return nil
}

// checkWriteShape holds the rules DELETE and UPDATE share: a WHERE clause, no
// top-level WITH and no RETURNING.
func checkWriteShape(kind string, where pgparsernodes.Node, with *pgparsernodes.WithClause, returning *pgparsernodes.List) error {
	if where == nil {
		return fmt.Errorf("%s needs a WHERE clause", kind)
	}
	if with != nil {
		return fmt.Errorf("WITH is not allowed")
	}
	if returning != nil && returning.Len() > 0 {
		return fmt.Errorf("RETURNING is not allowed")
	}
	return nil
}

// checkNested refuses, anywhere below the top statement, a data-modifying
// statement, a WITH clause (where one would hide) or WHERE CURRENT OF, and any
// table name that is not all lower case. The parser lower-cases unquoted names,
// so such a name was quoted ("Waves"): a different table from waves, which the
// case-folding allow-list match would otherwise let through.
func checkNested(parts ...interface{}) error {
	for _, p := range parts {
		if err := nestedWalk(reflect.ValueOf(p), 0); err != nil {
			return err
		}
	}
	return nil
}

func nestedWalk(v reflect.Value, depth int) error {
	if !v.IsValid() {
		return nil
	}
	if depth > maxWalkDepth {
		return fmt.Errorf("statement is nested too deeply to verify")
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Ptr:
		if v.IsNil() {
			return nil
		}
		if n, ok := v.Interface().(pgparsernodes.Node); ok {
			switch n.(type) {
			case *pgparsernodes.InsertStmt, *pgparsernodes.UpdateStmt, *pgparsernodes.DeleteStmt, *pgparsernodes.MergeStmt:
				return fmt.Errorf("a nested data-modifying statement is not allowed")
			case *pgparsernodes.WithClause:
				return fmt.Errorf("WITH is not allowed")
			case *pgparsernodes.CurrentOfExpr:
				return fmt.Errorf("WHERE CURRENT OF is not allowed")
			case *pgparsernodes.RangeVar:
				if x := n.(*pgparsernodes.RangeVar); x.Relname != strings.ToLower(x.Relname) || x.Schemaname != strings.ToLower(x.Schemaname) {
					return fmt.Errorf("quoted mixed-case table name %q is not allowed", x.Relname)
				}
			}
		}
		return nestedWalk(v.Elem(), depth+1)
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if err := nestedWalk(v.Index(i), depth+1); err != nil {
				return err
			}
		}
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < v.NumField(); i++ {
			if t.Field(i).PkgPath != "" {
				continue
			}
			if err := nestedWalk(v.Field(i), depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// WriteResult is postgres.exec's outcome.
type WriteResult struct {
	Affected  int64
	Committed bool
}

// CapExceeded is returned when the statement would change more rows than the
// call's cap; the transaction was rolled back.
type CapExceeded struct {
	Affected int64
	Max      int
}

func (e *CapExceeded) Error() string {
	return fmt.Sprintf("statement would change %d rows, over the cap of %d; rolled back", e.Affected, e.Max)
}

// writeTx is the part of *sql.Tx ExecuteWrite uses, so a test can fake it.
type writeTx interface {
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
	Commit() error
	Rollback() error
}

// preparedExec runs the statement as a prepared one; a test fake replaces it,
// since *sql.Stmt needs a real driver.
type preparedExec func(ctx context.Context, tx writeTx, query string) (sql.Result, error)

// execPrepared prepares then executes the statement: the extended protocol, so
// the server itself refuses a second command in the text.
func execPrepared(ctx context.Context, tx writeTx, query string) (sql.Result, error) {
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	return stmt.ExecContext(ctx)
}

// ExecuteWrite runs one already validated DELETE/UPDATE in a read-write
// transaction with a 5 s statement timeout. Over maxRows (preview or not) it
// rolls back and returns *CapExceeded; preview rolls back; otherwise it commits.
// A commit error is returned as an error: the outcome is then not confirmed.
func (c *Connector) ExecuteWrite(ctx context.Context, query string, maxRows int, preview bool) (*WriteResult, error) {
	begin := c.begin
	if begin == nil {
		if c.db == nil {
			return nil, fmt.Errorf("not connected")
		}
		db := c.db
		begin = func(ctx context.Context, opts *sql.TxOptions) (writeTx, error) { return db.BeginTx(ctx, opts) }
	}
	exec := c.prepared
	if exec == nil {
		exec = execPrepared
	}
	tx, err := begin(ctx, &sql.TxOptions{ReadOnly: false})
	if err != nil {
		return nil, fmt.Errorf("beginning transaction: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, "SET LOCAL statement_timeout = 5000"); err != nil {
		return nil, fmt.Errorf("setting statement timeout: %w", err)
	}
	res, err := exec(ctx, tx, strings.TrimSpace(query))
	if err != nil {
		return nil, fmt.Errorf("statement execution: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("reading affected rows: %w", err)
	}
	if n > int64(maxRows) {
		return nil, &CapExceeded{Affected: n, Max: maxRows}
	}
	if preview {
		return &WriteResult{Affected: n, Committed: false}, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit failed (outcome not confirmed): %w", err)
	}
	return &WriteResult{Affected: n, Committed: true}, nil
}
