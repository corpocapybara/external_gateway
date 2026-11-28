package uonet

import (
	"strings"
	"testing"
)

// A refused login names a captcha block and the site's own error message,
// never an input value (EG0077 e2e: the first live login came back without
// saying why).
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := refusalHint([]byte(tc.page)); got != tc.want {
				t.Fatalf("refusalHint = %q, want %q", got, tc.want)
			}
		})
	}
	long := `<div class="error">` + strings.Repeat("ż", 300) + `</div>`
	if got := refusalHint([]byte(long)); len([]rune(got)) != len("site says: ")+160 {
		t.Fatalf("long message not cut to 160 runes: %d", len([]rune(got)))
	}
	pw := `<form method="post"><input name="Password" value="s3cret-pw"></form><div class="error">Błąd</div>`
	if got := refusalHint([]byte(pw)); strings.Contains(got, "s3cret-pw") {
		t.Fatalf("hint leaks an input value: %q", got)
	}
}
