package email

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/emersion/go-imap"
)

// TestAddresses: what the ENVELOPE's addresses become for the sender policy, and
// as text and JSON (EG0129).
func TestAddresses(t *testing.T) {
	addr := func(local, host interface{}) interface{} { return []interface{}{"Name", nil, local, host} }
	for _, tc := range []struct {
		name   string
		fields []interface{}
		want   Addresses
		text   string
	}{
		{"none", nil, nil, ""},
		{"one", []interface{}{addr("a", "x.com")}, Addresses{"a@x.com"}, "a@x.com"},
		{"three", []interface{}{addr("a", "x.com"), addr("b", "y.com"), addr("c", "z.com")},
			Addresses{"a@x.com", "b@y.com", "c@z.com"}, "a@x.com; b@y.com; c@z.com"},
		{"empty local part", []interface{}{addr("", "x.com"), addr("b", "y.com")},
			Addresses{"@x.com", "b@y.com"}, "@x.com; b@y.com"},
		{"empty host", []interface{}{addr("a", "")}, Addresses{"a"}, "a"},
		// go-imap drops an entry whose local part or host is NIL, so the policy
		// never sees it: group markers and broken addresses.
		{"NIL parts", []interface{}{addr("group", nil), addr("a", "x.com"), addr(nil, "y.com"), addr(nil, nil)},
			Addresses{"a@x.com"}, "a@x.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := newAddresses(imap.ParseAddressList(tc.fields))
			if !slices.Equal(got, tc.want) {
				t.Errorf("addresses %q, want %q", []string(got), []string(tc.want))
			}
			if got.String() != tc.text {
				t.Errorf("text %q, want %q", got, tc.text)
			}
			want, _ := json.Marshal(map[string]string{"from": tc.text})
			if out, err := json.Marshal(map[string]interface{}{"from": got}); err != nil || string(out) != string(want) {
				t.Errorf("JSON %s and error %v, want %s", out, err, want)
			}
		})
	}
}
