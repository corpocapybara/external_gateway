package policy

import (
	"fmt"
	"slices"
	"strings"
)

// DsQuerySpec limits which Grafana datasources a /api/ds/query op may name.
type DsQuerySpec struct {
	DatasourceUIDs []string        `yaml:"datasource_uids"`
	uids           map[string]bool // built at load
}

// dsQueryMaxQueries is the most queries one request may carry.
const dsQueryMaxQueries = 10

// Allows reports whether uid is one of the listed datasources.
func (d *DsQuerySpec) Allows(uid string) bool { return d.uids[uid] }

func checkDsQuery(id string, op *Operation) error {
	if op.DsQuery == nil {
		return nil
	}
	if op.Connector != "http-rest" || op.Method != "POST" || op.Path != "/api/ds/query" || op.Site == "slack" ||
		op.BodyTemplate != "" || op.Multipart != nil || op.Msearch != nil || op.SlackFileContent || op.JiraAttachmentContent {
		return fmt.Errorf("operation %s: ds_query needs an http-rest POST op with path /api/ds/query outside slack, without body_template, multipart, msearch or a file content handler", id)
	}
	for name, typ := range map[string]string{"queries": "array", "from": "string", "to": "string"} {
		if p := op.Params[name]; p.Type != typ || !p.Required {
			return fmt.Errorf("operation %s: ds_query needs required params queries (array), from (string) and to (string)", id)
		}
	}
	if n := op.Params["queries"].MaxItems; n < 1 || n > dsQueryMaxQueries {
		return fmt.Errorf("operation %s: ds_query needs queries.max_items from 1 to %d", id, dsQueryMaxQueries)
	}
	// The body is JSON: no other Content-Type, and no other spelling of the
	// key, which would be a second header (EG0113).
	for k, v := range op.Headers {
		if strings.EqualFold(k, "Content-Type") && (k != "Content-Type" || v != "application/json") {
			return fmt.Errorf("operation %s: ds_query allows no Content-Type header other than Content-Type: application/json", id)
		}
	}
	uids := op.DsQuery.DatasourceUIDs
	if len(uids) == 0 || slices.Contains(uids, "") {
		return fmt.Errorf("operation %s: ds_query.datasource_uids must list at least one uid and no empty one", id)
	}
	op.DsQuery.uids = make(map[string]bool, len(uids))
	for _, uid := range uids {
		op.DsQuery.uids[uid] = true
	}
	return nil
}
