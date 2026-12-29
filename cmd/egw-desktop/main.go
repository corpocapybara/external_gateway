//go:build windows

// ExternalGateway is the desktop companion for the gateway: a tray app with a local UI that shows
// every workspace's secrets, services, capabilities and agent tokens, checks them in the background,
// notifies about problems and edits the configs.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows/registry"
)

type settings struct {
	CheckIntervalMin int  `json:"check_interval_min"`
	Notify           bool `json:"notify"`
	ExpiryWarnDays   int  `json:"expiry_warn_days"`
}

type app struct {
	buildDir   string
	installDir string
	dataDir    string
	session    string
	port       int
	elevated   bool

	mu          sync.Mutex
	adminTokens map[string]string
	settings    settings
	results     map[string]*wsResult
	lastCheck   time.Time
	notified    map[string]bool
	checking    bool
	checkAgain  bool // checkAll was asked for during a run
	rechecking  map[string]int
	onChange    func()
	// consents are the pending Google consents per workspace, from the poll (EG0100).
	consents map[string][]consentRow
	// The rest of the sign-in state (EG0131), all under mu; the maps are made on first use.
	consentDown       map[string]bool // the gateway does not answer: its links are not shown
	consentWatch      map[string]map[string]*consentLink
	consentPolling    map[string]bool
	consentSeq        map[string]int // counts the clicks' answers, so that an older poll gives way
	consentNext       time.Time      // the next full round
	messages          map[string]*signinMsg
	noAnswerDismissed map[string]bool
	quiet             map[string]quietEntry
	clickMu           sync.Mutex // one click at a time
	now               func() time.Time
	afterPoll         func(ws string)

	sender     string // the app id the notifications are sent under
	clickID    string // the instance id of the registered link type; "" without one
	startClick string // the click that started this process
}

type instanceFile struct {
	Port    int    `json:"port"`
	Session string `json:"session"`
}

func main() {
	o, err := parseFlags(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		os.Exit(2)
	}
	click := ""
	if len(o.args) > 0 {
		var ok bool
		if click, ok = parseClick(o.args, instanceID(o.dataDir)); !ok {
			return // not this instance's link: no effect at all
		}
	}

	a := &app{
		buildDir: o.buildDir, installDir: o.installDir, dataDir: o.dataDir, elevated: isElevated(),
		adminTokens: map[string]string{}, results: map[string]*wsResult{}, notified: map[string]bool{},
		rechecking: map[string]int{},
	}

	if o.helper != "" {
		runHelper(a, o.helper, o.result, o.ws, o.action, o.restart)
		return
	}

	os.MkdirAll(a.dataDir, 0700)
	forward := func(ws string) { a.forwardClick(registry.CURRENT_USER, ws, 10*time.Second, 500*time.Millisecond) }
	if !a.claimInstance(click, o.tray, acquireSingleInstance, forward, a.signalRunningInstance) {
		return
	}

	exe, _ := os.Executable()
	a.register(registry.CURRENT_USER, exe)
	a.loadSettings()
	a.loadState()
	a.session = randomToken(24)
	var l net.Listener
	if prev, ok := a.previousInstance(); ok && o.port == 0 {
		if l, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", prev.Port)); err == nil {
			a.session = prev.Session
		}
	}
	if l == nil {
		if l, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", o.port)); err != nil {
			log.Fatal(err)
		}
	}
	a.port = l.Addr().(*net.TCPAddr).Port
	inst, _ := json.Marshal(instanceFile{Port: a.port, Session: a.session})
	os.WriteFile(filepath.Join(a.dataDir, "instance.json"), inst, 0600)

	go func() { log.Fatal(a.serve(l)) }()
	go a.checkLoop()
	go a.consentLoop()
	if !o.tray {
		go a.openUI()
	}
	runTray(a)
}

func (a *app) uiURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d/?s=%s", a.port, a.session)
}

func (a *app) openUI() {
	if a.elevated {
		openUnelevated(a.uiURL())
	} else {
		openWindow(a.uiURL())
	}
}

// previousInstance returns the port and session of the last run, so windows opened before a restart keep working.
func (a *app) previousInstance() (instanceFile, bool) {
	var inst instanceFile
	data, err := os.ReadFile(filepath.Join(a.dataDir, "instance.json"))
	if err != nil || json.Unmarshal(data, &inst) != nil || inst.Port == 0 || len(inst.Session) < 16 {
		return inst, false
	}
	return inst, true
}

func (a *app) signalRunningInstance() {
	inst, ok := a.previousInstance()
	if !ok {
		return
	}
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/open-window", inst.Port), bytes.NewReader([]byte("{}")))
	req.Header.Set("X-Session", inst.Session)
	req.Header.Set("Content-Type", "application/json")
	c := http.Client{Timeout: 5 * time.Second}
	if resp, err := c.Do(req); err == nil {
		resp.Body.Close()
	}
}

func (a *app) loadSettings() {
	a.settings = settings{CheckIntervalMin: 30, Notify: true, ExpiryWarnDays: 14}
	if data, err := os.ReadFile(filepath.Join(a.dataDir, "settings.json")); err == nil {
		json.Unmarshal(data, &a.settings)
	}
	if a.settings.CheckIntervalMin < 5 {
		a.settings.CheckIntervalMin = 5
	}
	if a.settings.ExpiryWarnDays <= 0 {
		a.settings.ExpiryWarnDays = 14
	}
}

func (a *app) saveSettings() error {
	data, _ := json.MarshalIndent(a.settings, "", "  ")
	return os.WriteFile(filepath.Join(a.dataDir, "settings.json"), data, 0600)
}

type stateFile struct {
	Notified map[string]bool       `json:"notified"`
	Consent  map[string]quietEntry `json:"consent,omitempty"`
}

func (a *app) loadState() {
	if data, err := os.ReadFile(filepath.Join(a.dataDir, "state.json")); err == nil {
		var st stateFile
		if json.Unmarshal(data, &st) != nil {
			return
		}
		if st.Notified != nil {
			a.notified = st.Notified
		}
		a.quiet = st.Consent
	}
}

func (a *app) saveState() {
	data, _ := json.Marshal(stateFile{Notified: a.notified, Consent: a.quiet})
	os.WriteFile(filepath.Join(a.dataDir, "state.json"), data, 0600)
}
