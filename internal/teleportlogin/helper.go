// Package teleportlogin is the `egw teleport-login` helper (EG0107 D11): run
// as the desktop user, it shows a login modal on a one-time loopback URL and
// types the owner's password and OTP into `tsh login` under a pseudo console.
// The password and OTP never leave this process.
package teleportlogin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Exit codes the gateway maps to a login result.
const (
	ExitOK        = 0
	ExitFailed    = 1
	ExitCancelled = 2
	ExitTimedOut  = 3
	ExitStart     = 4
)

const maxMessage = 300

// attemptTimeout bounds one tsh login attempt (a var for tests).
var attemptTimeout = 60 * time.Second

// SafeValue matches the user and proxy values the helper accepts.
var SafeValue = regexp.MustCompile(`^[A-Za-z0-9@._:+-]+$`)

// Options are the helper's flags.
type Options struct {
	Env, Proxy, Tsh, User string
	Timeout               time.Duration
}

// PTYRun runs exe with args under a pseudo console; answer gets the screen
// text (ANSI stripped) printed since its last non-empty reply and returns
// what to type, or "". It returns the exit code and the whole screen text.
type PTYRun func(ctx context.Context, exe string, args []string, answer func(newText string) string) (int, string, error)

// Window shows url; closed is closed when the owner closes the window (nil
// when that cannot be seen); close shuts it.
type Window func(url string) (closed <-chan struct{}, close func(), err error)

func parse(args []string) (Options, error) {
	var o Options
	fs := flag.NewFlagSet("teleport-login", flag.ContinueOnError)
	fs.StringVar(&o.Env, "env", "", "cluster env name")
	fs.StringVar(&o.Proxy, "proxy", "", "proxy host:port")
	fs.StringVar(&o.Tsh, "tsh", "", "absolute path of tsh.exe")
	fs.StringVar(&o.User, "user", "", "Teleport user (prefilled)")
	fs.DurationVar(&o.Timeout, "timeout", 3*time.Minute, "give up after")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if !SafeValue.MatchString(o.Env) || !SafeValue.MatchString(o.Proxy) || o.Tsh == "" {
		return o, errors.New("teleport-login: --env, --proxy and --tsh are required")
	}
	if o.User != "" && !SafeValue.MatchString(o.User) {
		return o, errors.New("teleport-login: bad --user")
	}
	return o, nil
}

// Main runs the helper and returns its exit code.
func Main(args []string) int {
	o, err := parse(args)
	if err != nil {
		return ExitStart
	}
	return run(o, ptyRun, openWindow)
}

func run(o Options, pty PTYRun, window Window) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return ExitStart
	}
	h := newHelper(o, pty)
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	defer srv.Close()
	closed, closeWin, err := window("http://" + ln.Addr().String() + "/" + h.secret + "/")
	if err != nil {
		return ExitStart
	}
	defer closeWin()
	timer := time.NewTimer(o.Timeout)
	defer timer.Stop()
	select {
	case code := <-h.done:
		if code == ExitOK {
			// Let the page show the success text before the window closes.
			time.Sleep(h.successDelay)
		}
		return code
	case <-closed:
		return h.doneOr(ExitCancelled)
	case <-timer.C:
		return h.doneOr(ExitTimedOut)
	}
}

// doneOr returns the result the page already reported, else code: a window
// closed right after a successful login is still a success.
func (h *helper) doneOr(code int) int {
	select {
	case c := <-h.done:
		return c
	default:
		return code
	}
}

type helper struct {
	o       Options
	secret  string
	pty     PTYRun
	done    chan int
	once    sync.Once
	attempt sync.Mutex
	// successDelay lets the page show the success text before the window closes.
	successDelay time.Duration
}

func newHelper(o Options, pty PTYRun) *helper {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return &helper{o: o, secret: hex.EncodeToString(b), pty: pty, done: make(chan int, 1), successDelay: 1500 * time.Millisecond}
}

func (h *helper) finish(code int) { h.once.Do(func() { h.done <- code }) }

func (h *helper) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	prefix := "/" + h.secret + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	switch rest := strings.TrimPrefix(r.URL.Path, prefix); {
	case rest == "" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'")
		page.Execute(w, h.o)
	case rest == "login" && r.Method == http.MethodPost && r.Header.Get("X-EGW") == "1":
		h.login(w, r)
	case rest == "cancel" && r.Method == http.MethodPost && r.Header.Get("X-EGW") == "1":
		w.WriteHeader(http.StatusNoContent)
		h.finish(ExitCancelled)
	default:
		http.NotFound(w, r)
	}
}

type loginReply struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func (h *helper) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var in struct{ User, Password, OTP string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		json.NewEncoder(w).Encode(loginReply{Message: "bad request"})
		return
	}
	if !SafeValue.MatchString(in.User) {
		json.NewEncoder(w).Encode(loginReply{Message: "The user name has characters tsh cannot take."})
		return
	}
	if in.Password == "" || in.OTP == "" || strings.ContainsAny(in.Password+in.OTP, "\r\n") {
		json.NewEncoder(w).Encode(loginReply{Message: "Enter the password and the OTP code."})
		return
	}
	if !h.attempt.TryLock() {
		json.NewEncoder(w).Encode(loginReply{Message: "A sign-in is already running."})
		return
	}
	defer h.attempt.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), attemptTimeout)
	defer cancel()
	args := []string{"login", "--proxy=" + h.o.Proxy, "--user=" + in.User}
	code, screen, err := h.pty(ctx, h.o.Tsh, args, Answerer(in.Password, in.OTP))
	switch {
	case err == nil && code == 0:
		json.NewEncoder(w).Encode(loginReply{OK: true, Message: "Signed in to " + h.o.Env + "."})
		h.finish(ExitOK)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		json.NewEncoder(w).Encode(loginReply{Message: "tsh did not finish within " + attemptTimeout.String() + ": " + tail(screen)})
	case err != nil:
		json.NewEncoder(w).Encode(loginReply{Message: tail(err.Error())})
	default:
		json.NewEncoder(w).Encode(loginReply{Message: tail(screen)})
	}
}

// Answerer types the password at the first prompt naming a password and the
// OTP code at the first line naming an OTP but no password (a repainted
// password prompt for a user such as otp-bob is not the OTP prompt), each once.
func Answerer(password, otp string) func(string) string {
	sentPw, sentOTP := false, false
	return func(text string) string {
		low := strings.ToLower(text)
		if !sentPw && strings.Contains(low, "password") {
			sentPw = true
			return password + "\r"
		}
		if sentPw && !sentOTP && otpLine(low) {
			sentOTP = true
			return otp + "\r"
		}
		return ""
	}
}

func otpLine(low string) bool {
	for _, l := range strings.Split(low, "\n") {
		if strings.Contains(l, "otp") && !strings.Contains(l, "password") {
			return true
		}
	}
	return false
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[@-_]`)

// StripANSI removes terminal escape sequences and carriage returns.
func StripANSI(s string) string {
	return strings.ReplaceAll(ansi.ReplaceAllString(s, ""), "\r", "")
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "tsh login failed."
	}
	if len(s) > maxMessage {
		s = "…" + s[len(s)-maxMessage:]
	}
	return s
}

var page = template.Must(template.New("page").Parse(pageHTML))

const pageHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<title>Teleport login — {{.Env}}</title>
<style>
:root{color-scheme:light dark;--bg:#f4f5f7;--card:#fff;--fg:#1c1e21;--mut:#65676b;--line:#d0d4d9;--acc:#512fc9;--err:#c62828;--ok:#2e7d32}
@media (prefers-color-scheme:dark){:root{--bg:#18191a;--card:#242526;--fg:#e4e6eb;--mut:#b0b3b8;--line:#3e4042;--acc:#9f85ff;--err:#ef6c6c;--ok:#6fcf73}}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:var(--bg);color:var(--fg);font:14px/1.4 "Segoe UI",system-ui,sans-serif}
.card{width:100%;max-width:400px;margin:16px;padding:24px 24px 20px;background:var(--card);border:1px solid var(--line);border-radius:12px;box-shadow:0 8px 28px rgba(0,0,0,.18)}
h1{margin:0 0 2px;font-size:18px;font-weight:600}
.sub{margin:0 0 18px;color:var(--mut);font-size:12.5px;word-break:break-all}
label{display:block;margin:12px 0 4px;font-weight:600;font-size:12.5px}
input{width:100%;padding:9px 11px;font:inherit;color:inherit;background:transparent;border:1px solid var(--line);border-radius:7px;outline:none}
input:focus{border-color:var(--acc);box-shadow:0 0 0 3px color-mix(in srgb,var(--acc) 25%,transparent)}
#otp{letter-spacing:.3em;font-variant-numeric:tabular-nums}
.row{display:flex;gap:10px;margin-top:20px}
button{flex:1;padding:9px 0;font:inherit;font-weight:600;border-radius:7px;cursor:pointer;border:1px solid var(--line);background:transparent;color:inherit}
button.primary{background:var(--acc);border-color:var(--acc);color:#fff}
button:disabled{opacity:.6;cursor:default}
#msg{min-height:20px;margin-top:14px;font-size:12.5px;white-space:pre-wrap;word-break:break-word}
#msg.err{color:var(--err)}#msg.ok{color:var(--ok);font-weight:600}
.foot{margin-top:10px;color:var(--mut);font-size:11.5px}
</style></head><body>
<form class="card" id="f" autocomplete="off">
<h1>Teleport login · {{.Env}}</h1>
<p class="sub">{{.Proxy}} — requested by an agent through External Gateway</p>
<label for="user">User</label>
<input id="user" name="user" value="{{.User}}" autocomplete="username" spellcheck="false" required>
<label for="password">Password</label>
<input id="password" name="password" type="password" autocomplete="current-password" required>
<label for="otp">OTP code</label>
<input id="otp" name="otp" inputmode="numeric" autocomplete="one-time-code" maxlength="10" required>
<div class="row"><button type="button" id="cancel">Cancel</button><button class="primary" id="go">Sign in</button></div>
<div id="msg" role="status"></div>
<p class="foot">Your password and code go only to tsh on this computer.</p>
</form>
<script>
const $=id=>document.getElementById(id),msg=$("msg");
function show(t,c){msg.textContent=t;msg.className=c||""}
function post(p,b){return fetch(p,{method:"POST",headers:{"X-EGW":"1","Content-Type":"application/json"},body:b?JSON.stringify(b):""})}
(($("user").value?$("password"):$("user"))).focus();
$("f").addEventListener("submit",async e=>{e.preventDefault();
 const go=$("go");go.disabled=true;show("Signing in…");
 try{const r=await (await post("login",{user:$("user").value.trim(),password:$("password").value,otp:$("otp").value.trim()})).json();
  if(r.ok){show(r.message+" This window closes.","ok");$("f").querySelectorAll("input,button").forEach(x=>x.disabled=true);return}
  show(r.message,"err");$("otp").value="";$("otp").focus()}
 catch(_){show("The login helper stopped. Close this window.","err")}
 go.disabled=false});
$("cancel").addEventListener("click",()=>{post("cancel");show("Cancelled.");window.close()});
</script></body></html>`

// String renders o for logs (never secrets).
func (o Options) String() string { return fmt.Sprintf("env=%s proxy=%s", o.Env, o.Proxy) }
