package uonet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// jsonTokens walks b with UseNumber: equal token lists mean equal values
// (numbers as written), equal key order and equal nesting (EG0101).
func jsonTokens(t *testing.T, b []byte) []string {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var out []string
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("tokens of %s: %v", b, err)
		}
		out = append(out, fmt.Sprintf("%T:%v", tok, tok))
	}
}

func sameJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	if !reflect.DeepEqual(jsonTokens(t, got), jsonTokens(t, []byte(want))) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

const (
	boxAnna   = "Jan Kowalski - R - Kowalska Anna - (SP30)"
	boxOla    = "Jan Kowalski - R - Kowalski Ola - (SP30)"
	boxBlank  = "Jan Kowalski - R -   - (SP30)"
	boxOther  = "Ewa Zielna - R - Zielny Piotr - (SP30)"
	bigID     = "9007199254740993" // above 2^53: a float64 round trip would change it
	odebrane  = "api/Odebrane"
	skrzynki  = "api/Skrzynki"
	szczegoly = "api/WiadomoscSzczegoly"
)

func q(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestMessagesPupil(t *testing.T) {
	// Acceptance 1: pupil is the third " - " part, trimmed, verbatim; other
	// fields keep their values and order.
	for _, tc := range []struct{ name, in, want string }{
		{"plain", `[{"id":` + bigID + `,"skrzynka":` + q(boxAnna) + `,"temat":"x"}]`,
			`[{"id":` + bigID + `,"skrzynka":` + q(boxAnna) + `,"temat":"x","pupil":"Kowalska Anna"}]`},
		{"hyphenated surname", `[{"skrzynka":"Jan Nowak - R - Nowak-Kowalska Ewa - (SP30)"}]`,
			`[{"skrzynka":"Jan Nowak - R - Nowak-Kowalska Ewa - (SP30)","pupil":"Nowak-Kowalska Ewa"}]`},
		{"polish letters", `[{"skrzynka":"Jan Żółć - R - Żółć Łucja - (SP30)"}]`,
			`[{"skrzynka":"Jan Żółć - R - Żółć Łucja - (SP30)","pupil":"Żółć Łucja"}]`},
		{"five parts", `[{"skrzynka":"Jan K - R - K Anna - (SP - 30)"}]`,
			`[{"skrzynka":"Jan K - R - K Anna - (SP - 30)","pupil":"K Anna"}]`},
		{"padded third part", `[{"skrzynka":"Jan K - R -   K  Anna   - (SP30)"}]`,
			`[{"skrzynka":"Jan K - R -   K  Anna   - (SP30)","pupil":"K  Anna"}]`},
		{"fidelity and order", `[{"z":1.50,"skrzynka":` + q(boxAnna) + `,"n":{"y":1,"a":[true,null]},"id":` + bigID + `}]`,
			`[{"z":1.50,"skrzynka":` + q(boxAnna) + `,"n":{"y":1,"a":[true,null]},"id":` + bigID + `,"pupil":"Kowalska Anna"}]`},
		{"pretty printed", "[\n  {\"skrzynka\": " + q(boxAnna) + " \n  },\n  {\"id\": 1}\n]",
			`[{"skrzynka":` + q(boxAnna) + `,"pupil":"Kowalska Anna"},{"id":1}]`},
		{"duplicate skrzynka key: last wins", `[{"skrzynka":"x","skrzynka":` + q(boxAnna) + `}]`,
			`[{"skrzynka":"x","skrzynka":` + q(boxAnna) + `,"pupil":"Kowalska Anna"}]`},
		{"mixed array", `[{"skrzynka":` + q(boxAnna) + `},"s",1,null]`,
			`[{"skrzynka":` + q(boxAnna) + `,"pupil":"Kowalska Anna"},"s",1,null]`},
	} {
		t.Run("list/"+tc.name, func(t *testing.T) {
			sameJSON(t, addPupil([]byte(tc.in)), tc.want)
		})
	}

	// Acceptance 2: no pupil, the input comes back as it was.
	for _, tc := range []struct{ name, in string }{
		{"skrzynka missing", `[{"id":1}]`},
		{"skrzynka null", `[{"skrzynka":null}]`},
		{"skrzynka number", `[{"skrzynka":5}]`},
		{"skrzynka array", `[{"skrzynka":["a - b - c - d"]}]`},
		{"three parts", `[{"skrzynka":"Jan K - R - (SP30)"}]`},
		{"blank third part", `[{"skrzynka":` + q(boxBlank) + `}]`},
		{"existing pupil null", `[{"skrzynka":` + q(boxAnna) + `,"pupil":null}]`},
		{"existing pupil empty", `[{"skrzynka":` + q(boxAnna) + `,"pupil":""}]`},
		{"empty object element", `[{}]`},
		{"non-object elements", `["s",1,null,[1]]`},
		{"empty array", `[]`},
		{"object response", `{"skrzynka":` + q(boxAnna) + `}`},
		{"not JSON", `[{"a":`},
	} {
		t.Run("omit/"+tc.name, func(t *testing.T) {
			if got := addPupil([]byte(tc.in)); !bytes.Equal(got, []byte(tc.in)) {
				t.Errorf("got %s, want it unchanged", got)
			}
		})
	}
	t.Run("omit/null_response", func(t *testing.T) {
		if _, err := wrapMessages("messages", []byte("null"), nil); err == nil || !strings.Contains(err.Error(), "empty response") {
			t.Fatalf("err %v, want the empty response error", err)
		}
	})

	t.Run("list/through_fake", func(t *testing.T) {
		f := newFake(t)
		f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
			if strings.HasSuffix(r.URL.Path, odebrane) {
				fmt.Fprint(w, `[{"id":`+bigID+`,"skrzynka":`+q(boxAnna)+`},{"id":2}]`)
				return true
			}
			return false
		}
		out, err := f.call("messages", nil)
		if err != nil {
			t.Fatal(err)
		}
		sameJSON(t, out, `{"messages":[{"id":`+bigID+`,"skrzynka":`+q(boxAnna)+`,"pupil":"Kowalska Anna"},{"id":2}]}`)
	})

	t.Run("mailboxes_unchanged", func(t *testing.T) {
		f := newFake(t)
		body := `[{"globalKey":"g1","nazwa":` + q(boxAnna) + `,"skrzynka":` + q(boxAnna) + `}]`
		f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
			if strings.HasSuffix(r.URL.Path, skrzynki) {
				fmt.Fprint(w, body)
				return true
			}
			return false
		}
		out, err := f.call("mailboxes", nil)
		if err != nil {
			t.Fatal(err)
		}
		sameJSON(t, out, `{"mailboxes":`+body+`}`)
	})

	// Acceptance 3: the detail gets pupils from its own-mailbox recipients.
	own := `[{"globalKey":"g1","nazwa":` + q(boxAnna) + `,"typUzytkownika":2},{"globalKey":"g2","nazwa":` + q(boxOla) + `},{"nazwa":` + q(boxBlank) + `},{"nazwa":7}]`
	for _, tc := range []struct {
		name, boxes, detail string
		want                string // "" = the detail unchanged
	}{
		{"both pupils in order", own, `{"id":` + bigID + `,"odbiorcy":[` + q(boxOla) + `,` + q(boxAnna) + `],"temat":"t","n":{"b":1,"a":2}}`,
			`{"id":` + bigID + `,"odbiorcy":[` + q(boxOla) + `,` + q(boxAnna) + `],"temat":"t","n":{"b":1,"a":2},"pupils":["Kowalski Ola","Kowalska Anna"]}`},
		{"foreign recipient dropped", own, `{"odbiorcy":[` + q(boxOther) + `,` + q(boxAnna) + `]}`,
			`{"odbiorcy":[` + q(boxOther) + `,` + q(boxAnna) + `],"pupils":["Kowalska Anna"]}`},
		{"non-string and blank entries skipped, duplicates kept", own, `{"odbiorcy":[1,` + q(boxAnna) + `,null,` + q(boxBlank) + `,` + q(boxAnna) + `]}`,
			`{"odbiorcy":[1,` + q(boxAnna) + `,null,` + q(boxBlank) + `,` + q(boxAnna) + `],"pupils":["Kowalska Anna","Kowalska Anna"]}`},
		{"trailing whitespace", own, "{\"odbiorcy\":[" + q(boxAnna) + "]}\n ",
			`{"odbiorcy":[` + q(boxAnna) + `],"pupils":["Kowalska Anna"]}`},
		{"no own recipient", own, `{"odbiorcy":[` + q(boxOther) + `]}`, ""},
		{"odbiorcy missing", own, `{"temat":"t"}`, ""},
		{"odbiorcy not an array", own, `{"odbiorcy":` + q(boxAnna) + `}`, ""},
		{"detail not an object", own, `[{"odbiorcy":[` + q(boxAnna) + `]}]`, ""},
		{"existing pupils kept", own, `{"odbiorcy":[` + q(boxAnna) + `],"pupils":"x"}`, ""},
		{"mailboxes not an array", `{"nazwa":` + q(boxAnna) + `}`, `{"odbiorcy":[` + q(boxAnna) + `]}`, ""},
		{"mailboxes null", `null`, `{"odbiorcy":[` + q(boxAnna) + `]}`, ""},
	} {
		t.Run("detail/"+tc.name, func(t *testing.T) {
			f := newFake(t)
			f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
				switch {
				case strings.HasSuffix(r.URL.Path, skrzynki):
					fmt.Fprint(w, tc.boxes)
				case strings.HasSuffix(r.URL.Path, szczegoly):
					fmt.Fprint(w, tc.detail)
				default:
					return false
				}
				return true
			}
			out, err := f.call("message", map[string]interface{}{"api_global_key": testGUID})
			if err != nil {
				t.Fatal(err)
			}
			want := tc.want
			if want == "" {
				want = tc.detail
			}
			sameJSON(t, out, `{"message":`+want+`}`)
			assertBoxesBeforeDetail(t, f)
		})
	}

	t.Run("detail/mailboxes failure leaves the message unopened", func(t *testing.T) {
		f := newFake(t)
		f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
			if strings.HasSuffix(r.URL.Path, skrzynki) {
				w.WriteHeader(http.StatusBadGateway)
				return true
			}
			return false
		}
		if _, err := f.call("message", map[string]interface{}{"api_global_key": testGUID}); err == nil || !strings.Contains(err.Error(), "502") {
			t.Fatalf("err %v, want status 502", err)
		}
		for _, r := range f.requests() {
			if strings.Contains(r.uri, szczegoly) {
				t.Fatalf("detail requested after a mailboxes failure: %+v", r)
			}
		}
	})

	t.Run("detail/expired mailboxes call relogs once", func(t *testing.T) {
		f := newFake(t)
		var armed atomic.Bool
		var n atomic.Int32
		f.dataHook = func(w http.ResponseWriter, r *http.Request, host string) bool {
			switch {
			case strings.HasSuffix(r.URL.Path, skrzynki):
				if armed.Load() && n.Add(1) == 1 {
					http.Redirect(w, r, "https://cufs.edu.test/gdansk/FS/LS?m=x", http.StatusFound)
					return true
				}
				fmt.Fprint(w, own)
			case strings.HasSuffix(r.URL.Path, szczegoly):
				fmt.Fprint(w, `{"odbiorcy":[`+q(boxAnna)+`]}`)
			default:
				return false
			}
			return true
		}
		cache := NewSessions()
		params := map[string]interface{}{"api_global_key": testGUID}
		if _, err := f.callOn(cache, "message", params); err != nil {
			t.Fatalf("warm-up: %v", err)
		}
		f.advance(61 * time.Second)
		base := f.loginCount()
		armed.Store(true)
		out, err := f.callOn(cache, "message", params)
		if err != nil || f.loginCount()-base != 1 {
			t.Fatalf("%v, %d new logins", err, f.loginCount()-base)
		}
		sameJSON(t, out, `{"message":{"odbiorcy":[`+q(boxAnna)+`],"pupils":["Kowalska Anna"]}}`)
	})
}

// assertBoxesBeforeDetail checks that api/Skrzynki was requested before
// api/WiadomoscSzczegoly (EG0101 D4).
func assertBoxesBeforeDetail(t *testing.T, f *fake) {
	t.Helper()
	boxes, detail := -1, -1
	for i, r := range f.requests() {
		if strings.Contains(r.uri, skrzynki) && boxes < 0 {
			boxes = i
		}
		if strings.Contains(r.uri, szczegoly) && detail < 0 {
			detail = i
		}
	}
	if boxes < 0 || detail < 0 || boxes > detail {
		t.Errorf("Skrzynki at %d, WiadomoscSzczegoly at %d: want Skrzynki first", boxes, detail)
	}
}
