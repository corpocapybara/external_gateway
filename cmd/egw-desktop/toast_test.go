//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// scratchKey is a root of its own for the registry tests, deleted afterwards.
func scratchKey(t *testing.T) registry.Key {
	t.Helper()
	path := `Software\EGWTest-` + strings.NewReplacer("-", "", "_", "").Replace(randomToken(9))
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		k.Close()
		if err := deleteTree(registry.CURRENT_USER, path); err != nil {
			t.Error(err)
		}
	})
	return k
}

func deleteTree(root registry.Key, path string) error {
	k, err := registry.OpenKey(root, path, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return err
	}
	names, err := k.ReadSubKeyNames(-1)
	k.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	for _, n := range names {
		if err := deleteTree(root, path+`\`+n); err != nil {
			return err
		}
	}
	return registry.DeleteKey(root, path)
}

func regValue(t *testing.T, root registry.Key, path, name string) string {
	t.Helper()
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if err != nil {
		t.Fatalf("%s %q: %v", path, name, err)
	}
	return v
}

// sendAll raises the four kinds of notification and returns their senders.
func sendAll(b *bench) []string {
	b.rec.reset()
	b.a.quiet, b.a.notified = nil, map[string]bool{}
	b.stopped("w")
	b.a.notifyNew()
	b.a.holdConsents("w", []consentRow{b.row("gdocs", "u")}, b.now(), false)
	b.a.redeployDone(nil)
	b.a.redeployDone(errors.New("boom"))
	var senders []string
	for _, r := range b.rec.toasts() {
		senders = append(senders, r.sender)
	}
	return senders
}

func TestToastSender(t *testing.T) {
	root := scratchKey(t)
	b := newBench(t, "w")
	b.a.register(root, `C:\Program Files\egw test\app.exe`)
	id := instanceID(b.a.dataDir)
	own := "ExternalGateway." + id
	if b.a.sender != own || b.a.clickID != id || len(id) != 16 {
		t.Fatalf("sender %q click %q", b.a.sender, b.a.clickID)
	}
	if got := regValue(t, root, `Software\Classes\AppUserModelId\`+own, "DisplayName"); got != "External Gateway" {
		t.Fatalf("display name %q", got)
	}
	if got := sendAll(b); !slices.Equal(got, []string{own, own, own, own}) {
		t.Fatalf("senders %v", got)
	}

	// Another data dir registers its own keys and leaves the first one's.
	values := func(id string) []string {
		p := `Software\Classes\externalgateway-` + id
		return []string{
			regValue(t, root, `Software\Classes\AppUserModelId\ExternalGateway.`+id, "DisplayName"),
			regValue(t, root, p, ""), regValue(t, root, p, "URL Protocol"), regValue(t, root, p+`\shell\open\command`, ""),
		}
	}
	first := values(id)
	other := &app{dataDir: t.TempDir(), buildDir: t.TempDir(), installDir: t.TempDir()}
	other.register(root, `C:\other\app.exe`)
	if other.sender == own || other.clickID == id || other.clickID == "" {
		t.Fatalf("second instance: %q %q", other.sender, other.clickID)
	}
	values(other.clickID)
	if got := values(id); !slices.Equal(got, first) {
		t.Fatalf("first registration changed: %v -> %v", first, got)
	}
	if first[1] != "URL:External Gateway" || first[2] != "" || !strings.HasSuffix(first[3], ` -- "%1"`) {
		t.Fatalf("click key %q", first)
	}

	// Every write to a closed key fails: the present sender for all.
	closed, _, err := registry.CreateKey(root, "closed", registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	b.a.register(closed, `C:\app.exe`)
	if b.a.sender != psSender || b.a.clickID != "" {
		t.Fatalf("refused registration: %q %q", b.a.sender, b.a.clickID)
	}
	if got := sendAll(b); !slices.Equal(got, []string{psSender, psSender, psSender, psSender}) {
		t.Fatalf("senders %v", got)
	}
}

func TestToastContent(t *testing.T) {
	b := newBench(t, "w", "v")
	b.a.session = "session-key-not-for-toasts"
	sites := func(names ...string) []consentRow {
		var rows []consentRow
		for _, n := range names {
			site, env, _ := strings.Cut(n, "/")
			r := b.row(site, n)
			r.Env = env
			rows = append(rows, r)
		}
		return rows
	}
	for _, c := range []struct {
		rows []consentRow
		body string
	}{
		{sites("gsheets/prod"), "gsheets does not work until you sign in."},
		{sites("gsheets/prod", "gsheets/test"), "gsheets does not work until you sign in."},
		{sites("gsheets/prod", "gcalendar/prod"), "gcalendar and gsheets do not work until you sign in."},
		{sites("gsheets/prod", "gdocs/prod", "gcalendar/prod", "gmail/prod"), "gcalendar, gdocs and 2 more do not work until you sign in."},
	} {
		if got := b.a.signinSpec("w", c.rows).Body; got != c.body {
			t.Errorf("body %q, want %q", got, c.body)
		}
	}

	b.a.holdConsents("w", sites("gdocs/prod"), b.now(), false)
	raised := b.rec.toasts()
	if len(raised) != 1 {
		t.Fatalf("raised %+v", raised)
	}
	s := raised[0].spec
	link := "externalgateway-" + b.a.clickID + ":signin?ws=w"
	if s.Title != "Sign in to Google for w" || s.Button != "Sign in to Google" || s.Launch != link || !s.Reminder || s.Group != "signin" || len(s.Tag) != 16 {
		t.Fatalf("spec %+v", s)
	}
	xml := toastXML(s)
	for _, want := range []string{"launch='" + link + "' activationType='protocol'", "scenario='reminder'",
		"<action content='Sign in to Google' arguments='" + link + "' activationType='protocol'/>",
		"<action activationType='system' arguments='dismiss' content=''/>"} {
		if !strings.Contains(xml, want) {
			t.Errorf("xml lacks %q: %s", want, xml)
		}
	}
	for _, secret := range []string{"https://", b.a.session} {
		if strings.Contains(toastScript("s", s), secret) {
			t.Errorf("content holds %q", secret)
		}
	}
	if v := b.a.signinSpec("v", nil); v.Tag == s.Tag || b.a.signinSpec("w", nil).Tag != s.Tag {
		t.Errorf("tags: w %q v %q", s.Tag, v.Tag)
	}

	b.rec.reset()
	b.a.toast("title", "body")
	b.a.redeployDone(nil)
	b.a.redeployDone(errors.New("x"))
	for _, r := range b.rec.toasts() {
		if x := toastXML(r.spec); r.spec.Reminder || strings.Contains(x, "launch") || strings.Contains(x, "scenario") || strings.Contains(x, "<action") {
			t.Errorf("plain notification %s", x)
		}
	}

	b.a.clickID = ""
	s = b.a.signinSpec("w", sites("gsheets/prod"))
	if s.Reminder || s.Button != "" || s.Launch != "" ||
		s.Body != "gsheets does not work until you sign in. Open External Gateway and click Sign in to Google." {
		t.Fatalf("without a click action: %+v", s)
	}
	if x := toastXML(s); strings.Contains(x, "<action") || strings.Contains(x, "launch") || strings.Contains(x, "scenario") {
		t.Fatalf("xml %s", x)
	}
}

func TestClickArgs(t *testing.T) {
	const id = "0123456789abcdef"
	exe, data, build, install := `C:\Program Files\egw\app.exe`, `C:\my data\eg`, `C:\build dir\`, `C:\Program Files\external_gateway`
	command := clickCommand(exe, data, build, install)
	run := func(link string) (options, []string) {
		t.Helper()
		argv, err := windows.DecomposeCommandLine(strings.ReplaceAll(command, "%1", link))
		if err != nil || argv[0] != exe {
			t.Fatalf("argv %q err %v", argv, err)
		}
		o, err := parseFlags(argv[1:], io.Discard)
		if err != nil {
			t.Fatalf("flags of %q: %v", argv, err)
		}
		if o.dataDir != data || o.buildDir != build || o.installDir != install || !o.tray || o.helper != "" {
			t.Fatalf("link %q gave %+v", link, o)
		}
		return o, o.args
	}
	prefix := "externalgateway-" + id + ":signin?"
	for _, link := range []string{prefix + "ws=acme", prefix + "ws=acme&url=https://evil.example/x"} {
		_, args := run(link)
		if ws, ok := parseClick(args, id); !ok || ws != "acme" || len(args) != 1 {
			t.Errorf("%q: ws %q ok %v", link, ws, ok)
		}
	}
	for _, link := range []string{
		prefix + `ws=acme" -helper "deploy`,
		prefix + `ws=acme" -helper deploy "`,
		prefix + `ws=acme" "second`,
		"externalgateway-fedcba9876543210:signin?ws=acme",
		"externalgateway-" + id + ":open?ws=acme",
		prefix + "ws=..%2Fx", prefix + "ws=", prefix + "ws=a&ws=b", prefix + "ws=%zz",
	} {
		_, args := run(link)
		if ws, ok := parseClick(args, id); ok {
			t.Errorf("%q accepted as %q", link, ws)
		}
	}
	if _, ok := parseClick([]string{prefix + "ws=a", "more"}, id); ok {
		t.Error("a second argument accepted")
	}
}

func TestSingleInstanceDenied(t *testing.T) {
	dir := t.TempDir()
	name, _ := windows.UTF16PtrFromString(`Local\ExternalGateway-` + instanceID(dir))
	sd, err := windows.SecurityDescriptorFromString("D:(D;;GA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafeSizeofSA)
	h, err := windows.CreateMutex(sa, false, name)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if again, err := windows.CreateMutex(nil, false, name); err != windows.ERROR_ACCESS_DENIED {
		windows.CloseHandle(again)
		t.Fatalf("the descriptor does not refuse the caller: %v", err)
	}
	if acquireSingleInstance(dir) {
		t.Fatal("a refused mutex must count as held")
	}
}

func TestForwardClick(t *testing.T) {
	b := newBench(t, "w")
	got := make(chan string, 4)
	running := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- r.URL.Path + " " + r.Header.Get("X-Session") + " " + string(body)
	}))
	defer running.Close()
	stale := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer stale.Close()
	instance := func(url, session string) {
		var port int
		fmt.Sscanf(url[strings.LastIndex(url, ":")+1:], "%d", &port)
		os.WriteFile(b.a.dataDir+`\instance.json`, []byte(fmt.Sprintf(`{"port":%d,"session":%q}`, port, session)), 0600)
	}
	root := scratchKey(t)
	old := forwardWait
	t.Cleanup(func() { forwardWait = old })

	for _, before := range []string{"no file", "a stale file"} {
		os.Remove(b.a.dataDir + `\instance.json`)
		if before == "a stale file" {
			instance(stale.URL, "stale-session-0123456")
		}
		forwardWait = func(time.Duration) { instance(running.URL, "fresh-session-0123456") }
		if !b.a.forwardClick(root, "w", time.Minute, time.Millisecond) {
			t.Fatalf("%s: not forwarded", before)
		}
		if g := <-got; g != `/api/consent-click fresh-session-0123456 {"ws":"w"}` {
			t.Fatalf("%s: got %q", before, g)
		}
	}

	// The running app answers before its slow gateway does.
	forwardWait = old
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	b.a.port, b.a.session = l.Addr().(*net.TCPAddr).Port, "real-session-0123456789"
	go b.a.serve(l)
	instance("http://127.0.0.1:"+fmt.Sprint(b.a.port), b.a.session)
	entered, release := b.gw["w"].block()
	if !b.a.forwardClick(root, "w", time.Minute, time.Millisecond) {
		t.Fatal("not forwarded to the app")
	}
	<-entered
	if n := b.rec.uiCount(); n != 0 {
		t.Fatalf("the click finished before the gateway answered: %d", n)
	}
	close(release)
	<-b.rec.shown

	// Nobody answers: one try within a limit of 0, so no wait, and the notification
	// goes under the app's own name when that is registered.
	os.Remove(b.a.dataDir + `\instance.json`)
	forwardWait = func(time.Duration) { t.Error("waited past the limit") }
	for _, registered := range []bool{false, true} {
		want := psSender
		if registered {
			if err := registerSender(root, instanceID(b.a.dataDir)); err != nil {
				t.Fatal(err)
			}
			want = "ExternalGateway." + instanceID(b.a.dataDir)
		}
		b.rec.reset()
		if b.a.forwardClick(root, "w", 0, time.Millisecond) {
			t.Fatal("forwarded without an instance")
		}
		raised := b.rec.toasts()
		if len(raised) != 1 || raised[0].sender != want ||
			raised[0].spec.Body != "External Gateway does not answer. Quit it in the tray and start it again." {
			t.Fatalf("registered %v: raised %+v", registered, raised)
		}
	}
}

// What main does with a click, with the mutex held by another instance or free.
func TestClickClaim(t *testing.T) {
	for _, c := range []struct {
		name, click, forwarded, startClick string
		tray, free                         bool
		signals                            int
	}{
		{name: "a click, the app runs", click: "w", tray: true, forwarded: "w"},
		{name: "a click, no app", click: "w", tray: true, free: true, startClick: "w"},
		{name: "a second start", signals: 1},
		{name: "a second start in the tray", tray: true},
		{name: "a first start", free: true},
	} {
		a := &app{dataDir: "d"}
		forwarded, signals := "", 0
		got := a.claimInstance(c.click, c.tray, func(dir string) bool { return c.free && dir == "d" },
			func(ws string) { forwarded = ws }, func() { signals++ })
		if got != c.free || forwarded != c.forwarded || a.startClick != c.startClick || signals != c.signals {
			t.Errorf("%s: %v forwarded %q start %q signals %d", c.name, got, forwarded, a.startClick, signals)
		}
	}
}

// The scripts PowerShell gets (never run here).
func TestToastScript(t *testing.T) {
	const sender = "ExternalGateway.0123456789abcdef"
	show := toastScript(sender, toastSpec{Title: "t", Body: "b", Tag: "tag1", Group: "signin"})
	for _, want := range []string{"CreateToastNotifier('" + sender + "').Show($t)", "$t.Tag = 'tag1'\n", "$t.Group = 'signin'\n"} {
		if !strings.Contains(show, want) {
			t.Errorf("script lacks %q: %s", want, show)
		}
	}
	if strings.Contains(show, psSender) {
		t.Error("the present sender in the script")
	}
	if plain := toastScript(sender, toastSpec{}); strings.Contains(plain, "$t.Tag") || strings.Contains(plain, "$t.Group") {
		t.Errorf("a plain notification is tagged: %s", plain)
	}
	want := "History.Remove('" + toastTag("w") + "', 'signin', '" + sender + "')"
	if remove := removeScript(sender, "w"); !strings.Contains(remove, want) {
		t.Errorf("remove script lacks %q: %s", want, remove)
	}
	if got := psQuote("a'b\u2018c\u2019d\u201ae\u201bf"); got != "'a''b\u2018\u2018c\u2019\u2019d\u201a\u201ae\u201b\u201bf'" {
		t.Errorf("psQuote %q", got)
	}
}

func TestConsentClickSession(t *testing.T) {
	b := newBench(t, "w")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	b.a.port, b.a.session = l.Addr().(*net.TCPAddr).Port, "real-session-0123456789"
	go b.a.serve(l)
	post := func(session, body string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/consent-click", b.a.port), strings.NewReader(body))
		if session != "" {
			req.Header.Set("X-Session", session)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, session := range []string{"", "wrong"} {
		if code := post(session, `{"ws":"w"}`); code != http.StatusForbidden {
			t.Errorf("session %q: %d", session, code)
		}
	}
	if code := post(b.a.session, `{"ws":"../x"}`); code != http.StatusBadRequest {
		t.Errorf("invalid name: %d", code)
	}
	// A URL in the request is never read: only the gateway's address opens.
	b.gw["w"].rows(b.row("gdocs", "u1"))
	entered, release := b.gw["w"].block()
	if code := post(b.a.session, `{"ws":"w","url":"https://evil.example/x","consent_url":"https://evil.example/y"}`); code != 200 {
		t.Fatalf("with the session: %d", code)
	}
	<-entered
	close(release)
	<-b.rec.opening
	if got := b.rec.urls(); !slices.Equal(got, []string{"https://accounts.example/u1"}) {
		t.Fatalf("opened %v", got)
	}
}
