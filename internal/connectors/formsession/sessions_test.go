package formsession

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFormSessionNeedsLogin(t *testing.T) {
	for _, tc := range []struct {
		status   int
		location string
		want     bool
	}{
		{401, "", true},
		{302, "/login", true},
		{302, "http://h/login", true},
		{303, "/x/login", true},
		{302, "/login?next=/n", true},
		{302, "/", false},
		{302, "/loginx", false},
		{302, "", false},
		{403, "", false},
		{200, "/login", false},
	} {
		if got := NeedsLogin(tc.status, tc.location); got != tc.want {
			t.Errorf("NeedsLogin(%d, %q) = %v, want %v", tc.status, tc.location, got, tc.want)
		}
	}
}


func TestFormSessionNoBackoffOnOtherError(t *testing.T) {
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failing.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	loginTo := func(url string) error {
		_, err := NewConnector().Login(context.Background(), url, "u", "p", false)
		return err
	}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"transport", loginTo(closedURL)},
		{"5xx", loginTo(failing.URL)},
		{"secret resolve", errors.New("secret resolve failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil || errors.Is(tc.err, ErrLoginRefused) {
				t.Fatalf("bad fixture error %v", tc.err)
			}
			s := NewSessions()
			k := Key("ws", "codimd", "prod")
			logins := 0
			if _, err := s.Get(k, func() (string, error) { logins++; return "", tc.err }); err != tc.err {
				t.Fatalf("first call: %v", err)
			}
			if c, err := s.Get(k, func() (string, error) { logins++; return "c", nil }); err != nil || c != "c" || logins != 2 {
				t.Fatalf("second call %q, %v after %d logins, want c after 2", c, err, logins)
			}
		})
	}
}


// The shared cache's own tests live in sessioncache; this one pins the
// formsession wiring: its ErrLoginRefused sentinel drives the backoff.
func TestNewSessionsBacksOffOnRefusal(t *testing.T) {
	s := NewSessions()
	k := Key("ws", "codimd", "prod")
	logins := 0
	login := func(err error) func() (string, error) {
		return func() (string, error) { logins++; return "c", err }
	}
	refused := fmtRefused()
	if _, err := s.Get(k, login(refused)); !errors.Is(err, ErrLoginRefused) {
		t.Fatalf("first call: %v", err)
	}
	if _, err := s.Get(k, login(nil)); !errors.Is(err, ErrLoginRefused) || logins != 1 {
		t.Fatalf("in backoff: %v after %d logins, want the refusal after 1", err, logins)
	}
	if c, err := s.Get(Key("ws", "codimd", "test"), login(nil)); err != nil || c != "c" {
		t.Fatalf("other key: %q, %v", c, err)
	}
}

func fmtRefused() error { return errors.Join(ErrLoginRefused, errors.New("status 401")) }
