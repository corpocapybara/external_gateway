package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/external_gateway/internal/policy"
)

// The Grafana /api/ds/query body and its guards (EG0110).

var (
	dsReadStatement = regexp.MustCompile(`(?i)^(SELECT|SHOW)\b`)
	// No leading boundary: InfluxQL reads 1INTO and 1sINTO as a number, then INTO.
	dsIntoWord = regexp.MustCompile(`(?i)INTO\b`)
)

// buildDsQuery marshals queries, from and to, after every query passed the
// datasource allow-list and the read-only guard.
func buildDsQuery(spec *policy.DsQuerySpec, params map[string]interface{}) ([]byte, error) {
	queries, ok := params["queries"].([]interface{})
	if !ok || len(queries) == 0 {
		return nil, errors.New("parameter queries must be a non-empty JSON array")
	}
	for i, item := range queries {
		query, ok := item.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("parameter queries item %d must be a JSON object", i)
		}
		if why := dsQueryRefusal(spec, query); why != "" {
			return nil, &policy.ConstraintDenied{Detail: fmt.Sprintf("query %d: %s", i, why)}
		}
	}
	body, err := json.Marshal(map[string]interface{}{"queries": queries, "from": params["from"], "to": params["to"]})
	if err != nil {
		return nil, fmt.Errorf("building ds_query body: %w", err)
	}
	return body, nil
}

// dsQueryRefusal says why one query may not be sent, "" when it may.
func dsQueryRefusal(spec *policy.DsQuerySpec, query map[string]interface{}) string {
	datasource, _ := query["datasource"].(map[string]interface{})
	uid, ok := datasource["uid"].(string)
	if !ok {
		return "datasource uid missing"
	}
	if !spec.Allows(uid) {
		return "datasource uid not allowed"
	}
	for key, val := range query {
		if strings.EqualFold(key, "datasourceId") || (key != "datasource" && strings.EqualFold(key, "datasource")) ||
			namesDatasource(val) {
			return "nested datasource reference not allowed"
		}
	}
	if !readOnlyInfluxQL(query) {
		return "only raw InfluxQL SELECT/SHOW is allowed"
	}
	return ""
}

// namesDatasource reports a datasource or datasourceId key anywhere in v.
func namesDatasource(v interface{}) bool {
	switch v := v.(type) {
	case map[string]interface{}:
		for key, val := range v {
			if strings.EqualFold(key, "datasource") || strings.EqualFold(key, "datasourceId") || namesDatasource(val) {
				return true
			}
		}
	case []interface{}:
		for _, val := range v {
			if namesDatasource(val) {
				return true
			}
		}
	}
	return false
}

// readOnlyInfluxQL accepts a raw query whose statements all start with SELECT
// or SHOW and never say INTO, quoted or not.
func readOnlyInfluxQL(query map[string]interface{}) bool {
	raw, _ := query["rawQuery"].(bool)
	text, _ := query["query"].(string)
	if !raw {
		return false
	}
	statements := 0
	for _, s := range strings.Split(text, ";") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		if !dsReadStatement.MatchString(s) || dsIntoWord.MatchString(s) {
			return false
		}
		statements++
	}
	return statements > 0
}
