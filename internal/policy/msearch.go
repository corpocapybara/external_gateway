package policy

import (
	"fmt"
	"regexp"
	"strings"
)

// MsearchSpec limits which indices an _msearch op may read; `*` in the pattern
// stands for any run of index name characters.
type MsearchSpec struct {
	IndexPattern string `yaml:"index_pattern"`
	re           *regexp.Regexp // compiled at load
}

var msearchPattern = regexp.MustCompile(`^[A-Za-z0-9._*-]+$`)

// Matches reports whether index is one name, or a wildcard of names, inside
// the pattern (owner 2026-12-21: `logs-acme.*` and `logs-acme.app-*` pass under
// `logs-acme.*`; `logs-*` does not).
func (m *MsearchSpec) Matches(index string) bool {
	return index != "" && m.re != nil && m.re.MatchString(index)
}

// compile: the pattern's literal parts are quoted and hold no `*`, so a `*`
// in the index can only sit where the pattern has one, and every name it
// expands to keeps those literal parts.
func (m *MsearchSpec) compile() {
	parts := strings.Split(m.IndexPattern, "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	m.re = regexp.MustCompile("^" + strings.Join(parts, `[A-Za-z0-9._*-]*`) + "$")
}

func checkMsearch(id string, op *Operation) error {
	if op.Msearch == nil {
		return nil
	}
	index, query := op.Params["index"], op.Params["query"]
	if op.Connector != "http-rest" || op.Method != "POST" || op.Site == "slack" || op.BodyTemplate != "" || op.Multipart != nil {
		return fmt.Errorf("operation %s: msearch needs an http-rest POST op outside slack, without body_template or multipart", id)
	}
	if index.Type != "string" || !index.Required || query.Type != "object" || !query.Required {
		return fmt.Errorf("operation %s: msearch needs required params index (string) and query (object)", id)
	}
	if p := op.Msearch.IndexPattern; !msearchPattern.MatchString(p) || strings.Trim(p, "*") == "" {
		return fmt.Errorf("operation %s: msearch.index_pattern %q must use only A-Z a-z 0-9 . _ * - and not be * alone", id, p)
	}
	// Exactly this key and value: another spelling would be a second header.
	ndjson := false
	for k, v := range op.Headers {
		if !strings.EqualFold(k, "Content-Type") {
			continue
		}
		if k != "Content-Type" || v != "application/x-ndjson" {
			ndjson = false
			break
		}
		ndjson = true
	}
	if !ndjson {
		return fmt.Errorf("operation %s: msearch needs headers {Content-Type: application/x-ndjson}", id)
	}
	op.Msearch.compile()
	return nil
}
