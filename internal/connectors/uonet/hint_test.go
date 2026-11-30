package uonet

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// A refused login names a captcha block and the site's own error message,
// never an input value or the username (EG0077 e2e: the first live login came
// back without saying why).
func TestRefusalHint(t *testing.T) {
	for _, tc := range []struct {
		name, page, want string
	}{
		{"nothing", `<form method="post"><input name="Password"></form>`, ""},
		{"captcha", `<div class="captcha-wrapper" data-challenge="abc" data-difficulty="1"></div>`, "the site asks for a captcha"},
		{"message", `<div class="validation-summary-errors"><ul><li>Zła nazwa użytkownika lub hasło</li></ul></div>`, "site says: Zła nazwa użytkownika lub hasło"},
		{"message text", `<span class="error-message">Zła nazwa &amp; hasło</span>`, "site says: Zła nazwa & hasło"},
		{"valid placeholders skipped", `<span class="field-validation-valid">x</span><p class="alert">Konto zablokowane</p>`, "site says: Konto zablokowane"},
		{"both", `<div class="captcha-wrapper"></div><div class="error">Spróbuj ponownie</div>`, "the site asks for a captcha; site says: Spróbuj ponownie"},
		// review r2: a '>' inside a quoted attribute does not end the tag early.
		{"gt in attribute", `<input class="x error" value="a>SECRET1"><p>after</p>`, "site says: after"},
		{"gt in later tag", `<div class="error"><span title="a>SECRET2">Błąd</span></div>`, "site says: Błąd"},
		// only the class value is matched, by whole token.
		{"alertbox not matched", `<div class="alertbox">no</div>`, ""},
		{"error elsewhere not matched", `<div class="box" data-x="error">no</div>`, ""},
		// EG0078: only a real class attribute counts.
		{"data-class not matched", `<div data-class="error">no</div>`, ""},
		{"class inside an attribute value not matched", `<div title="x class=error">no</div>`, ""},
		{"class in a comment not matched", `<!-- <div class="error"> --><p>no</p>`, ""},
		{"class in a script not matched", `<script>var s = '<b class="error">';</script><p>no</p>`, ""},
		{"class in a style not matched", `<style>b[class="error"] { } <b class="error"></style><p>no</p>`, ""},
		{"upper case tag and class", `<DIV CLASS="Validation-Summary-Errors">Błąd</DIV>`, "site says: Błąd"},
		// form control text never reaches the hint.
		{"textarea cut", `<div class="error">Błąd <textarea>SECRET3</textarea></div>`, "site says: Błąd"},
		{"option cut", `<span class="error">Błąd</span><select><option>SECRET4</option></select>`, "site says: Błąd"},
		// the username is masked when the site echoes it, in any case.
		{"username echoed", `<div class="error">Użytkownik krzkowa30 nie istnieje</div>`, "site says: Użytkownik *** nie istnieje"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := refusalHint([]byte(tc.page), "KRZKOWA30"); got != tc.want {
				t.Fatalf("refusalHint = %q, want %q", got, tc.want)
			}
		})
	}
	long := `<div class="error">` + strings.Repeat("ż", 300) + `</div>`
	if got := refusalHint([]byte(long), ""); len([]rune(got)) != len("site says: ")+160 {
		t.Fatalf("long message not cut to 160 runes: %d", len([]rune(got)))
	}
	pw := `<form method="post"><input name="Password" value="s3cret-pw"></form><div class="error">Błąd</div>`
	if got := refusalHint([]byte(pw), ""); strings.Contains(got, "s3cret-pw") {
		t.Fatalf("hint leaks an input value: %q", got)
	}
}

// EG0078: the 400-byte window cut inside a rune drops the rune, never leaving
// U+FFFD in the hint.
func TestRefusalHintRuneBoundary(t *testing.T) {
	msg := "Błąd"
	pad := strings.Repeat(" ", 399-len(msg)) // 'ż' (2 bytes) spans window bytes 399 and 400
	page := `<div class="error">` + msg + pad + "ż</div>"
	got := refusalHint([]byte(page), "")
	if got != "site says: Błąd" || strings.ContainsRune(got, utf8.RuneError) {
		t.Fatalf("refusalHint = %q, want %q", got, "site says: Błąd")
	}
}

// review r2 blocking: empty matching elements with no </div made the scan
// quadratic. A maxPageBytes page of them must finish fast.
func TestRefusalHintLinear(t *testing.T) {
	unit := `<b class="error">`
	page := []byte(strings.Repeat(unit, maxPageBytes/len(unit)))
	start := time.Now()
	if got := refusalHint(page, "u"); got != "" {
		t.Fatalf("refusalHint = %q, want empty", got)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("refusalHint on %d bytes took %v (quadratic?)", len(page), d)
	}
}
