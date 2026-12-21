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
}

var msearchPattern = regexp.MustCompile(`^[A-Za-z0-9._*-]+$`)

// Matches reports whether index is one name inside the pattern.
func (m *MsearchSpec) Matches(index string) bool {
	parts := strings.Split(m.IndexPattern, "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	re := "^" + strings.Join(parts, `[A-Za-z0-9._-]*`) + "$"
	return index != "" && regexp.MustCompile(re).MatchString(index)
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
	return nil
}
