package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/postgres"
	"github.com/external_gateway/internal/policy"
	"github.com/external_gateway/internal/secrets"
)

// pgTarget is where a postgres.exec statement runs.
type pgTarget struct {
	host      string
	port      int
	user      string
	secretRef string
	workspace string
	db        string
	schema    string
	sslmode   string
}

// pgExecWrite resolves the secret, connects and runs the validated statement
// (EG0081). A variable so server tests can stub it and count connections.
var pgExecWrite = func(t pgTarget, query string, maxRows int, preview bool) (*postgres.WriteResult, error) {
	wsName, secretName := parseSecretRef(t.secretRef)
	secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, t.workspace)
	if err != nil {
		return nil, fmt.Errorf("resolving secret: %w", err)
	}
	c := postgres.NewConnector()
	if err := c.Connect(t.host, t.port, t.user, string(secret), t.db, t.schema, t.sslmode); err != nil {
		return nil, fmt.Errorf("connecting to postgres: %w", err)
	}
	defer c.Close()
	return c.ExecuteWrite(context.Background(), query, maxRows, preview)
}

// execMaxRows reads max_rows after ApplyDefaults: a JSON number (float64) or the
// YAML default (int). Anything else is an error, never a silent 0.
func execMaxRows(v interface{}) (int, error) {
	switch n := v.(type) {
	case float64:
		if n != float64(int(n)) {
			return 0, fmt.Errorf("max_rows must be an integer")
		}
		return int(n), nil
	case int:
		return n, nil
	}
	return 0, fmt.Errorf("max_rows must be an integer (got %T)", v)
}

// executePostgresExec runs postgres.exec. The SQL check runs before the secret is
// resolved or a connection opened; a refusal or a cap breach is a
// *policy.ConstraintDenied (403 constraint, no allow record).
func executePostgresExec(ws *config.Workspace, params map[string]interface{}, workspace string, env config.Environment, db config.Database, host string, port int) (int, []byte, error) {
	query, _ := params["sql"].(string)
	if err := postgres.ValidateExec(query, ws.Policy.PgAllowedTables); err != nil {
		return 0, nil, &policy.ConstraintDenied{Detail: err.Error()}
	}
	maxRows, err := execMaxRows(params["max_rows"])
	if err != nil {
		return 0, nil, err
	}
	// Defence in depth: ValidateParams already applies the op's min/max, and the
	// load check requires them, but the cap is enforced here whatever the YAML says.
	if maxRows < 1 || maxRows > 1000 {
		return 0, nil, fmt.Errorf("max_rows must be 1..1000 (got %d)", maxRows)
	}
	preview, _ := params["preview"].(bool)

	res, err := pgExecWrite(pgTarget{
		host: host, port: port, user: env.User, secretRef: env.SecretRef, workspace: workspace,
		db: db.DB, schema: db.Schema, sslmode: env.SSLMode,
	}, query, maxRows, preview)
	var capErr *postgres.CapExceeded
	if errors.As(err, &capErr) {
		return 0, nil, &policy.ConstraintDenied{Detail: capErr.Error()}
	}
	if err != nil {
		return 0, nil, fmt.Errorf("exec failed: %w", err)
	}
	body, _ := json.Marshal(map[string]interface{}{"affected": res.Affected, "committed": res.Committed})
	return 200, body, nil
}

// execAuditOutcome reads affected/committed from a postgres.exec response body
// for the audit record; on an error (or an unreadable body) nothing is claimed.
func execAuditOutcome(body []byte, err error) (*int64, bool) {
	if err != nil {
		return nil, false
	}
	var out struct {
		Affected  *int64 `json:"affected"`
		Committed bool   `json:"committed"`
	}
	if json.Unmarshal(body, &out) != nil {
		return nil, false
	}
	return out.Affected, out.Committed
}
