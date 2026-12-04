package policy

import (
	"fmt"
	"strings"
)

// OpAction is the action suffix the server dispatches a connector op on: the text
// after the last "." of the op id (postgres.exec, pg.exec -> "exec").
func OpAction(id string) string {
	if i := strings.LastIndex(id, "."); i >= 0 {
		return id[i+1:]
	}
	return id
}

// IsPostgresExec reports whether op is a postgres write op (EG0081): connector
// postgres with action suffix exec, whatever the rest of its id.
func IsPostgresExec(op *Operation) bool {
	return op.Connector == "postgres" && OpAction(op.ID) == "exec"
}

// envScopeList returns an env_scope constraint's envs: a non-empty list of
// non-empty strings, else an error (fail closed).
func envScopeList(id string, constraint map[string]interface{}) ([]string, error) {
	envs, ok := stringList(constraint["envs"])
	if !ok || len(envs) == 0 {
		return nil, fmt.Errorf("operation %s: env_scope envs must be a non-empty list of env names", id)
	}
	for _, e := range envs {
		if strings.TrimSpace(e) == "" {
			return nil, fmt.Errorf("operation %s: env_scope envs must not contain an empty name", id)
		}
	}
	return envs, nil
}

// checkEnvScope is env_scope's request-time check: the env param must be exactly
// one of the listed names.
func checkEnvScope(op *Operation, constraint map[string]interface{}, params map[string]interface{}) error {
	envs, err := envScopeList(op.ID, constraint)
	if err != nil {
		return err
	}
	env, _ := params["env"].(string)
	for _, e := range envs {
		if env == e {
			return nil
		}
	}
	return fmt.Errorf("env %q is not allowed for %s; allowed: %v", env, op.ID, envs)
}

// checkPostgresExec is the load check for env_scope and postgres write ops
// (EG0081). Every env_scope must list valid names. A postgres exec op must carry
// one env_scope with no env starting with "prod", a required `env` param without
// a default (CheckConstraints runs before ApplyDefaults, so a default would skip
// the check), an int max_rows param within 1..1000 with a default, and no response
// block (shaping must not drop affected/committed).
func checkPostgresExec(id string, op *Operation) error {
	isExec := op.Connector == "postgres" && OpAction(id) == "exec"
	scopes := 0
	for _, constraint := range op.Constraints {
		if t, _ := constraint["type"].(string); t != "env_scope" {
			continue
		}
		scopes++
		envs, err := envScopeList(id, constraint)
		if err != nil {
			return err
		}
		if isExec {
			for _, e := range envs {
				if strings.HasPrefix(strings.ToLower(e), "prod") {
					return fmt.Errorf("operation %s: env_scope may not allow %q (prod envs are never writable)", id, e)
				}
			}
		}
	}
	if !isExec {
		return nil
	}
	if scopes != 1 {
		return fmt.Errorf("operation %s: a postgres exec op needs exactly one env_scope constraint (has %d)", id, scopes)
	}
	def, ok := op.Params["env"]
	if !ok || !def.Required || def.Default != nil {
		return fmt.Errorf("operation %s: a postgres exec op needs a required env param without default", id)
	}
	if mr, ok := op.Params["max_rows"]; !ok || mr.Type != "int" || mr.Default == nil || mr.Min < 1 || mr.Max < mr.Min || mr.Max > 1000 {
		return fmt.Errorf("operation %s: a postgres exec op needs an int max_rows param with min >= 1, max <= 1000 and a default", id)
	}
	if len(op.Response.AllowFields) > 0 {
		return fmt.Errorf("operation %s: a postgres exec op may not have a response block", id)
	}
	return nil
}
