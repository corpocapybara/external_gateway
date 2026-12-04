# EG0081 design: postgres.exec: DELETE/UPDATE on dev/stg with row cap and preview

Workspace names: `acme` is a placeholder (EG0038); the real workspace is in the gitignored `.ai/LOCAL.md`.

## Decisions in brief

- New op `postgres.exec` (action suffix `exec` in `executePostgresConnector`), params `env`, `db`, `sql`, `max_rows`
  (int, default 100, 1..1000), `preview` (bool); granted to acme role `dev-bot` only (D1).
- `preview`, not `dry_run`: `?dry_run=true` already means "validate only, no upstream call" (D1, D8).
- Approval of the exact statement lives in the workspace's agent hook, not egw; egw records no approver (owner
  2026-12-04; D9).
- DELETE and UPDATE only, each with WHERE (owner 2026-12-04; D3).
- Env limit: new checked constraint type `env_scope` (`envs: [...]`), exact name match on the `env` param; a postgres
  op with action `exec` loads only with it, no `prod*` env, `env` required without default (D2).
- SQL check `postgres.ValidateExec` runs before secret resolution and connect; refusals and the cap breach reach the
  agent as `*policy.ConstraintDenied` (403 `constraint`) (D3, D4).
- Empty `pg_allowed_tables` refuses every exec (fail closed); user-defined functions are not blocked, only the
  existing denied list (D3).
- Execution: one read-write tx, `SET LOCAL statement_timeout = 5000`, `RowsAffected`; over cap (preview too) or
  preview rolls back; a fake-able tx interface (D5).
- Server seam: package var `pgExecWrite` (secret, connect, write) that tests stub and count (D4).
- Audit: new `Record` fields `affected` and `committed` (pointers, omitempty), filled only for `postgres.exec` via
  `LogAllowWrite` (D6).
- `ValidateParams` rejects non-whole numbers for `int` params, for every op (D7).

## Acceptance

Restated from the todo (`todo show EG0081`): op and params in config.example and acme ops; grant to `dev-bot` only;
`env_scope` and its load check (`TestPostgresExecLoad`); whole-number int params (`TestValidateParamsIntWhole`);
SQL check (`TestValidateExec`); execution (`TestExecuteWrite`); server behaviour and audit (`TestPostgresExec`);
`TestExamplePostgresExecOp`; `.ai/OPERATIONS.md` row and `### postgres.exec`; e2e on the live acme gateway, dev only.

## Anchors

- `internal/server/server.go`: `executePostgresConnector`, the op handler's `CheckConstraints` / `dispatchConnector`
  / `*policy.ConstraintDenied` / `LogAllow` sequence, `handleDryRun`, `auditParams`.
- `internal/policy/registry.go`: `ValidateParams` (case `"int"`), `ApplyDefaults`, `CheckConstraints`, the load loop
  calling `checkConstraintTypes` and `validateJiraKeyScope`.
- `internal/policy/constraint_types.go`: `constraintTypes`, `checkConstraintTypes`.
- `internal/policy/errors.go`: `ConstraintDenied`.
- `internal/connectors/postgres/connector.go`: `Connector`, `Connect`, `ExecuteQuery`, `validateQueryAST`,
  `tableAllowed`.
- `internal/connectors/postgres/walk.go`: `walkTables`, `funcDenied`.
- `internal/audit/logger.go`: `Record`, `LogAllow`.
- `internal/server/jira_link_precheck_test.go`: `auditRecords`.
- `internal/server/postgres_ops_test.go`: `TestExamplePostgresTablesSchemaParam`.
- `internal/policy/jira_key_scope_test.go`: `TestJiraScopeLoad`; `internal/policy/enforcement_test.go`:
  `TestValidateParamsIntMax`.

## Decisions

### D1. Op shape
`postgres.exec`, connector `postgres`, site `postgres`. Params: `env`, `db`, `sql` required strings; `max_rows` int,
`min: 1`, `max: 1000`, `default: 100`; `preview` bool. Constraints: `env_scope` (`envs: [dev, stg]`) and
`allowed_tables` (`$workspace.pg_allowed_tables`, a marker, documents intent). No `readonly`, `max_rows` or
`statement_timeout` constraint. The flag is `preview` because `?dry_run=true` already exists with another meaning.
Response: `{"affected": N, "committed": bool}`.

### D2. env_scope
`constraintTypes["env_scope"] = constraintChecked`. `CheckConstraints` case: `envs` must be a non-empty list of
non-empty strings (else error, fail closed); the `env` param must be a string equal to one entry, else error
`env %q is not allowed for <op>; allowed: [...]` (handler denies with rule `constraint`). Load check
`checkPostgresExec(id, op)` (new `internal/policy/postgres_exec.go`, called from the load loop): for every op with an
`env_scope`, the list is validated as above; for `op.Connector == "postgres"` with action suffix `exec` (text after
the last `.` of the id, as the server dispatches), require one `env_scope`, no entry whose lower-cased name starts
with `prod`, and param `env` with `required: true` and no default. `CheckConstraints` runs before `ApplyDefaults`,
which is why the default is forbidden. Which host an env name points at is trusted workspace config.

### D3. SQL check
`postgres.ValidateExec(sql string, allowed []string) error` in new `internal/connectors/postgres/exec.go`:
`allowed` empty -> refuse; parse; exactly one statement; type `*DeleteStmt` or `*UpdateStmt` (EXPLAIN is an
`ExplainStmt`, refused); `WhereClause != nil`; `WithClause == nil`; `ReturningList` empty; a reflective walk (same
shape as `tableWalker`, depth-limited) refuses any nested `InsertStmt`, `UpdateStmt`, `DeleteStmt`, `WithClause` or
`CurrentOfExpr` below the top statement; then `walkTables` collects every table (target `Relation`, USING, FROM,
subqueries) and denied functions, and each table must pass `tableAllowed`. Errors are plain; the server wraps them.

### D4. Server flow
In `executePostgresConnector`, action `exec`, before the secret: `ValidateExec` (error ->
`&policy.ConstraintDenied{Detail: err.Error()}`); `max_rows` read as float64 or int (YAML default is int). Then
`pgExecWrite(target, sql, maxRows, preview)`, a package var whose default resolves the secret
(`ResolveWithWorkspaceCheck`), connects and calls `ExecuteWrite`. A `*postgres.CapExceeded` error (fields
`Affected`, `Max`) becomes `ConstraintDenied` naming both numbers; other errors follow the existing error path.

### D5. ExecuteWrite
`(c *Connector) ExecuteWrite(ctx, sql string, maxRows int, preview bool) (*WriteResult, error)`. The tx goes through
`type writeTx interface { ExecContext; Commit; Rollback }` and a `begin func(ctx, *sql.TxOptions) (writeTx, error)`
field (default wraps `db.BeginTx`). Order: begin (ReadOnly false), `SET LOCAL statement_timeout = 5000`, the
statement, `RowsAffected`; `> maxRows` -> rollback, `CapExceeded`; preview -> rollback, `committed false`; else
commit (error -> returned, no commit claimed). `defer Rollback` covers every error path.

### D6. Audit
`Record` gains `Affected *int64 json:"affected,omitempty"` and `Committed *bool json:"committed,omitempty"`. New
`LogAllowWrite(..., affected *int64, committed bool)`; the handler calls it instead of `LogAllow` for a postgres
`exec` op, taking the values from the decoded response body on success and `committed=false`, `affected=nil` on
error. Other ops keep `LogAllow`, so their records have neither key. Params (`sql`, `env`, `db`, `preview`,
`max_rows`) are already kept by `auditParams`.

### D7. Whole-number ints
`ValidateParams` case `int` refuses `f != math.Trunc(f)` with `parameter %s must be an integer`. A fractional value
for an int param was never meaningful, so no op loses a valid input.

### D8. dry_run unchanged
`?dry_run=true` checks params and constraints only; it does not run `ValidateExec` or connect. The docs say so.

### D9. Approval outside egw
egw has no user-approval channel (as EG0083 D7). The acme agent hook asking the user for the exact SQL is the owner's
change in the fenced acme store, outside this change.

## Test plan

- `TestPostgresExecLoad` (internal/policy/postgres_exec_test.go): valid; missing env_scope; empty list; `prod-x`;
  `PROD_x`; `pg.exec` without env_scope; `env` not required; `env` with default; malformed envs.
- `TestValidateParamsIntWhole` (internal/policy/enforcement_test.go): 1.5 refused; 2, 2.0 pass.
- `TestValidateExec` (internal/connectors/postgres/exec_test.go): each refusal of acceptance item 5 and the two
  allowed rows.
- `TestExecuteWrite` (same file, fake tx): commit, preview, over cap, over cap with preview, exec error, commit
  error; asserts order, ReadOnly false, Commit only on the commit row.
- `TestPostgresExec` (internal/server/postgres_exec_test.go, `pgExecWrite` stubbed with a counter): env refusal,
  SQL refusal, empty allow-list (zero calls, 403 constraint); max_rows 0, -1, 1001, 1.5 (403 validation), 1, 1000,
  absent (100 passed to the stub); cap breach 403; preview and commit bodies; dry_run zero calls; audit record per
  row, including `affected`/`committed` and their absence on a `postgres.query` record.
- `TestExamplePostgresExecOp` (internal/server/postgres_ops_test.go): config.example loads with the op and its
  `env_scope`.
- E2e on the live acme gateway (dev only), as acceptance item 10.

## Not changed

`postgres.query`, `.tables`, `.schema` and `ExecuteQuery`; the `readonly`, `max_rows` and `statement_timeout`
constraint types; `?dry_run=true`; the agent hook; registering the stg survey DB (owner).
