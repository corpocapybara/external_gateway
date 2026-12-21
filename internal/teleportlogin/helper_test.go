package teleportlogin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var opts = Options{Env: "dev", Proxy: "a.example:443", Tsh: "C:/t/tsh.exe", User: "u@x", Timeout: time.Minute}

// fakeTsh plays tsh's prompts and records what was typed.
func fakeTsh(code int, typed *[]string, prompts ...string) PTYRun {
	return func(ctx context.Context, exe string, args []string, answer func(string) string) (int, string, error) {
		*typed = append(*typed, strings.Join(args, " "))
		screen := ""
		for _, p := range prompts {
			screen += p
			if r := answer(p); r != "" {
				*typed = append(*typed, r)
			}
		}
		return code, screen, nil
	}
}

func post(t *testing.T, h *helper, path, body string, hdr bool) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/"+h.secret+"/"+path, strings.NewReader(body))
	if hdr {
		r.Header.Set("X-EGW", "1")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func reply(t *testing.T, w *httptest.ResponseRecorder) loginReply {
	t.Helper()
	var out loginReply
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, w.Body.String())
	}
	return out
}

func TestLoginTypesPasswordThenOTP(t *testing.T) {
	var typed []string
	h := newHelper(opts, fakeTsh(0, &typed, "Enter password for Teleport user u@x:\n", "Enter an OTP code from a device:\n"))
	h.successDelay = 0
	out := reply(t, post(t, h, "login", `{"user":"u@x","password":"pw","otp":"123456"}`, true))
	if !out.OK || strings.Join(typed, "|") != "login --proxy=a.example:443 --user=u@x|pw\r|123456\r" {
		t.Fatalf("%+v typed %q", out, typed)
	}
	select {
	case code := <-h.done:
		if code != ExitOK {
			t.Errorf("exit %d", code)
		}
	case <-time.After(time.Second):
		t.Error("helper did not finish after success")
	}
}

func TestLoginFailureShowsScreenAndAllowsRetry(t *testing.T) {
	var typed []string
	h := newHelper(opts, fakeTsh(1, &typed, "Enter password for Teleport user u@x:\n", "ERROR: invalid credentials\n"))
	out := reply(t, post(t, h, "login", `{"user":"u@x","password":"pw","otp":"1"}`, true))
	if out.OK || !strings.HasSuffix(out.Message, "invalid credentials") {
		t.Errorf("%+v", out)
	}
	select {
	case code := <-h.done:
		t.Fatalf("helper ended (%d) after a failed attempt", code)
	default:
	}
	if out = reply(t, post(t, h, "login", `{"user":"u@x","password":"pw","otp":"1"}`, true)); out.OK {
		t.Error("retry")
	}
}

func TestLoginRejects(t *testing.T) {
	var typed []string
	h := newHelper(opts, fakeTsh(0, &typed))
	for body, want := range map[string]string{
		`{"user":"a b","password":"p","otp":"1"}`:    "characters",
		`{"user":"u","password":"","otp":"1"}`:       "Enter the password",
		`{"user":"u","password":"p\r\nx","otp":"1"}`: "Enter the password",
		`not json`: "bad request",
	} {
		if out := reply(t, post(t, h, "login", body, true)); out.OK || !strings.Contains(out.Message, want) {
			t.Errorf("%s: %+v", body, out)
		}
	}
	if len(typed) != 0 {
		t.Errorf("tsh ran: %v", typed)
	}
	if w := post(t, h, "login", `{"user":"u","password":"p","otp":"1"}`, false); w.Code != http.StatusNotFound || len(typed) != 0 {
		t.Errorf("no X-EGW header: %d %v", w.Code, typed)
	}
}

func TestSecretPath(t *testing.T) {
	h := newHelper(opts, nil)
	for _, p := range []string{"/", "/x/", "/" + h.secret, "/" + h.secret + "x/"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+h.secret+"/", nil))
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "Teleport login · dev") || !strings.Contains(body, `value="u@x"`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("page %d %s", w.Code, body[:min(len(body), 200)])
	}
	if len(h.secret) != 32 {
		t.Errorf("secret %q", h.secret)
	}
}

func TestCancel(t *testing.T) {
	h := newHelper(opts, nil)
	post(t, h, "cancel", "", true)
	if code := <-h.done; code != ExitCancelled {
		t.Errorf("exit %d", code)
	}
}

func TestAnswerer(t *testing.T) {
	a := Answerer("pw", "42")
	if a("Enter an OTP code:") != "" {
		t.Error("OTP typed before the password")
	}
	if a("Enter password for Teleport user scotp@x:") != "pw\r" {
		t.Error("password")
	}
	if a("Enter password again:") != "" {
		t.Error("password typed twice")
	}
	if a("Enter an OTP code from a device:") != "42\r" || a("otp") != "" {
		t.Error("otp once")
	}
}

func TestStripANSI(t *testing.T) {
	in := "\x1b[?25l\x1b[2J\x1b[m\x1b[HEnter password:\r\n\x1b]0;C:\\tsh.exe\a\x1b[?25h"
	if got := StripANSI(in); got != "Enter password:\n" {
		t.Errorf("%q", got)
	}
}

func TestRunExits(t *testing.T) {
	never := func(string) (<-chan struct{}, func(), error) { return nil, func() {}, nil }
	short := opts
	short.Timeout = 20 * time.Millisecond
	if code := run(short, nil, never); code != ExitTimedOut {
		t.Errorf("timeout: %d", code)
	}
	closedNow := func(string) (<-chan struct{}, func(), error) {
		c := make(chan struct{})
		close(c)
		return c, func() {}, nil
	}
	if code := run(opts, nil, closedNow); code != ExitCancelled {
		t.Errorf("window closed: %d", code)
	}
	failing := func(string) (<-chan struct{}, func(), error) { return nil, nil, errors.New("no browser") }
	if code := run(opts, nil, failing); code != ExitStart {
		t.Errorf("no window: %d", code)
	}
}

func TestParse(t *testing.T) {
	if _, err := parse([]string{"--env", "dev", "--proxy", "a:443", "--tsh", "C:/t.exe", "--user", "u@x", "--timeout", "2m"}); err != nil {
		t.Error(err)
	}
	for _, bad := range [][]string{{"--proxy", "a:443", "--tsh", "x"}, {"--env", "dev", "--proxy", "a b", "--tsh", "x"}, {"--env", "dev", "--proxy", "a", "--tsh", "x", "--user", "a&b"}} {
		if _, err := parse(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestAnswererRepaintedPasswordPrompt(t *testing.T) {
	a := Answerer("pw", "42")
	if a("Enter password for Teleport user otp-bob:") != "pw\r" {
		t.Fatal("password")
	}
	if a("\nEnter password for Teleport user otp-bob:") != "" {
		t.Error("OTP typed at a repainted password prompt")
	}
	if a("Enter password for Teleport user otp-bob:\nEnter your OTP token:") != "42\r" {
		t.Error("otp")
	}
}

func TestLoginBusyThenAttemptTimeout(t *testing.T) {
	defer func(d time.Duration) { attemptTimeout = d }(attemptTimeout)
	attemptTimeout = 300 * time.Millisecond
	started := make(chan struct{})
	block := func(ctx context.Context, exe string, args []string, answer func(string) string) (int, string, error) {
		close(started)
		<-ctx.Done()
		return -1, "Enter your OTP token:", ctx.Err()
	}
	h := newHelper(opts, block)
	body := `{"user":"u@x","password":"secret-pw","otp":"123456"}`
	first := make(chan loginReply)
	go func() { first <- reply(t, post(t, h, "login", body, true)) }()
	<-started
	if got := reply(t, post(t, h, "login", body, true)); got.OK || !strings.Contains(got.Message, "already running") {
		t.Errorf("second attempt: %+v", got)
	}
	got := <-first
	if got.OK || !strings.Contains(got.Message, "did not finish") {
		t.Errorf("timeout: %+v", got)
	}
	if strings.Contains(got.Message, "secret-pw") || strings.Contains(got.Message, "123456") {
		t.Errorf("reply leaks a secret: %q", got.Message)
	}
	select {
	case c := <-h.done:
		t.Errorf("helper finished (%d) after a failed attempt", c)
	default:
	}
}

func TestCancelNeedsHeader(t *testing.T) {
	h := newHelper(opts, nil)
	if w := post(t, h, "cancel", "", false); w.Code != http.StatusNotFound {
		t.Errorf("status %d", w.Code)
	}
	select {
	case c := <-h.done:
		t.Errorf("cancelled without the header (%d)", c)
	default:
	}
}

func TestClosedAfterSuccessIsSuccess(t *testing.T) {
	h := newHelper(opts, nil)
	h.finish(ExitOK)
	if c := h.doneOr(ExitCancelled); c != ExitOK {
		t.Errorf("exit %d", c)
	}
	if c := newHelper(opts, nil).doneOr(ExitCancelled); c != ExitCancelled {
		t.Errorf("exit %d", c)
	}
}
