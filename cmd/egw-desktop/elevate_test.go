//go:build windows

package main

// Tests of the elevated actions (EG0118). The workspace name matches no installed service, so no
// gateway can be touched.

import (
	"errors"
	"flag"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const publishWS = "eg0118-test"

// The sources carry a BOM, trailing blanks and a non-ASCII letter; the published texts do not carry
// the first two.
const (
	publishConfig = "# zażółć\naudit:\n  dir: 'C:\\never-created'\nagents:\n  - id: a\n    token_sha256: \"00\"\n" +
		"    grants:\n      - workspace: w\n        role: r\nroles:\n  r:\n    operations: [a.b]\n" +
		"workspaces:\n  w:\n    sites:\n      a:\n        environments:\n          prod: {base_url: 'http://127.0.0.1:1'}\n"
	publishOps = "operations:\n  a.b:\n    connector: http-rest\n    site: a\n    method: GET\n    path: /x\n"
)

// TestMain lets a copy of the test binary stand in for the installed egw.exe: EGW_STUB=record copies
// the two files it is given to EGW_STUB_DIR and accepts them, EGW_STUB=hang never answers. Without
// EGW_STUB it exits 2 on --check-config, an unknown flag to it, as an egw.exe from before EG0114 does.
func TestMain(m *testing.M) {
	switch os.Getenv("EGW_STUB") {
	case "record":
		flag.Bool("check-config", false, "")
		files := map[string]*string{"config": flag.String("config", "", ""), "ops": flag.String("ops", "", "")}
		flag.Parse()
		for name, path := range files {
			data, err := os.ReadFile(*path)
			if err != nil {
				os.Exit(1)
			}
			if err := os.WriteFile(filepath.Join(os.Getenv("EGW_STUB_DIR"), name), data, 0600); err != nil {
				os.Exit(1)
			}
		}
		os.Exit(0)
	case "hang":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	// No test raises a real notification, starts a browser or opens the app's window.
	raiseToast = func(string, toastSpec) {}
	removeToast = func(string, string) {}
	openURL = func(string) error { return errors.New("no browser in tests") }
	openUIFn = func(*app) {}
	os.Exit(m.Run())
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// publishApp returns an app whose source files hold publishConfig and ops, and whose install dir holds
// "old" files; TEMP is a folder of the test, checked at its end for a stage folder left behind.
func publishApp(t *testing.T, ops string) *app {
	t.Helper()
	root := t.TempDir()
	a := &app{buildDir: filepath.Join(root, "repo"), installDir: filepath.Join(root, "install"), dataDir: root,
		adminTokens: map[string]string{}, results: map[string]*wsResult{}, notified: map[string]bool{}, rechecking: map[string]int{}}
	blanks := func(s string) string { return "\uFEFF" + strings.ReplaceAll(s, ":\n", ": \t\r\n") }
	writeFile(t, a.repoConfigPath(publishWS), blanks(publishConfig))
	writeFile(t, a.repoOpsPath(publishWS), blanks(ops))
	writeFile(t, a.deployedConfigPath(publishWS), "old config")
	writeFile(t, a.deployedOpsPath(publishWS), "old ops")
	tmp := filepath.Join(root, "tmp")
	if err := os.MkdirAll(tmp, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEMP", tmp)
	t.Setenv("TMP", tmp)
	t.Cleanup(func() {
		if left, _ := filepath.Glob(filepath.Join(tmp, "egw-publish-*")); len(left) != 0 {
			t.Errorf("stage folder left behind: %v", left)
		}
	})
	return a
}

// installStub puts a copy of the test binary in place of the installed egw.exe (see TestMain).
func installStub(t *testing.T, a *app, mode string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(a.installDir, "egw.exe"), readFile(t, self))
	t.Setenv("EGW_STUB", mode)
}

// assertRefused: the publish failed naming every want, did not get as far as the restart, and left the
// installed files alone.
func assertRefused(t *testing.T, a *app, res helperResult, wants ...string) {
	t.Helper()
	if res.OK {
		t.Error("publish succeeded")
	}
	for _, want := range append(wants, "nothing published: ") {
		if !strings.Contains(res.Error, want) {
			t.Errorf("error lacks %q: %s", want, res.Error)
		}
	}
	if strings.Contains(res.Error, "restart failed") {
		t.Errorf("a restart was tried: %s", res.Error)
	}
	if got := readFile(t, a.deployedConfigPath(publishWS)); got != "old config" {
		t.Errorf("installed config is now %q", got)
	}
	if got := readFile(t, a.deployedOpsPath(publishWS)); got != "old ops" {
		t.Errorf("installed operations are now %q", got)
	}
}

func TestPublishRefusedByInstalledExe(t *testing.T) {
	if testing.Short() {
		t.Skip("slow tier: spawns go build; runs without -short")
	}
	exe := filepath.Join(t.TempDir(), "egw.exe")
	if out, err := exec.Command("go", "build", "-o", exe, "../egw").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	built := readFile(t, exe)
	for _, c := range []struct{ name, ops, want string }{
		{"unknown connector", strings.Replace(publishOps, "http-rest", "from-newer-code", 1), `operation a.b: unknown connector "from-newer-code"`},
		{"unknown op key", publishOps + "    newer_key: 1\n", "newer_key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := publishApp(t, c.ops)
			writeFile(t, filepath.Join(a.installDir, "egw.exe"), built)
			assertRefused(t, a, doHelper(a, "publish", publishWS, "", true), c.want, "refuses these files")
		})
	}
	t.Run("accepted", func(t *testing.T) {
		a := publishApp(t, publishOps)
		writeFile(t, filepath.Join(a.installDir, "egw.exe"), built)
		if res := doHelper(a, "publish", publishWS, "", false); !res.OK {
			t.Fatal(res.Error)
		}
	})
}

// The installed files are, byte for byte, the ones the exe was given to check.
func TestPublishWritesCheckedFiles(t *testing.T) {
	a := publishApp(t, publishOps)
	installStub(t, a, "record")
	seen := t.TempDir()
	t.Setenv("EGW_STUB_DIR", seen)
	if res := doHelper(a, "publish", publishWS, "", false); !res.OK {
		t.Fatal(res.Error)
	}
	for _, c := range []struct{ checked, installed, text string }{
		{"config", a.deployedConfigPath(publishWS), publishConfig},
		{"ops", a.deployedOpsPath(publishWS), publishOps},
	} {
		want := strings.ReplaceAll(c.text, ":\n", ":\r\n")
		if got := readFile(t, c.installed); got != want {
			t.Errorf("installed %s is %q, want %q", c.checked, got, want)
		}
		if got := readFile(t, filepath.Join(seen, c.checked)); got != want {
			t.Errorf("checked %s was %q, want %q", c.checked, got, want)
		}
	}
}

func TestPublishNeedsCheckingExe(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		a := publishApp(t, publishOps)
		assertRefused(t, a, doHelper(a, "publish", publishWS, "", true), "no installed egw.exe", "run Re-deploy")
	})
	t.Run("too old", func(t *testing.T) {
		a := publishApp(t, publishOps)
		installStub(t, a, "")
		assertRefused(t, a, doHelper(a, "publish", publishWS, "", true), "exit status 2", "check-config", "run Re-deploy")
	})
	t.Run("cannot start", func(t *testing.T) {
		a := publishApp(t, publishOps)
		writeFile(t, filepath.Join(a.installDir, "egw.exe"), "not a program")
		assertRefused(t, a, doHelper(a, "publish", publishWS, "", true), "cannot check a config", "run Re-deploy")
	})
	t.Run("first publish", func(t *testing.T) {
		a := publishApp(t, publishOps)
		dir := filepath.Join(a.installDir, publishWS)
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if res := doHelper(a, "publish", publishWS, "", true); !strings.Contains(res.Error, "nothing published: ") {
			t.Errorf("got %+v, want a refusal", res)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("a refused publish made the workspace folder (%v)", err)
		}
	})
	t.Run("hangs", func(t *testing.T) {
		a := publishApp(t, publishOps)
		installStub(t, a, "hang")
		old := publishCheckTimeout
		publishCheckTimeout = time.Second
		defer func() { publishCheckTimeout = old }()
		assertRefused(t, a, doHelper(a, "publish", publishWS, "", true), "did not finish")
	})
}

// An app that runs elevated acts in-process, with no UAC prompt; a failure there is an error as well.
func TestRunElevatedInProcessReportsFailure(t *testing.T) {
	a := publishApp(t, publishOps) // no installed egw.exe, so the publish is refused
	a.elevated = true
	res, err := a.runElevated("publish", publishWS, "", true)
	if err == nil {
		t.Fatal("a refused publish returned no error")
	}
	assertRefused(t, a, res)
	if err.Error() != res.Error {
		t.Errorf("error %q, want the helper's %q", err, res.Error)
	}
	installStub(t, a, "record")
	t.Setenv("EGW_STUB_DIR", t.TempDir())
	if _, err := a.runElevated("publish", publishWS, "", false); err != nil {
		t.Errorf("a good publish returned %v", err)
	}
}

// waitUntil polls cond, called with a.mu held, for up to 20 s.
func waitUntil(t *testing.T, a *app, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		a.mu.Lock()
		done := cond()
		a.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// stateSaved reports whether a background check has written state.json, its last write; waiting for it
// keeps that write out of the TempDir cleanup.
func stateSaved(a *app) func() bool {
	return func() bool {
		_, err := os.Stat(filepath.Join(a.dataDir, "state.json"))
		return err == nil
	}
}

// A failed deploy is followed by a check, as a successful one is. The build dir has no
// config.<ws>.yaml, so the check queries no service or port.
func TestDeployRechecksAfterFailure(t *testing.T) {
	for _, c := range []struct {
		name, script string
		fails        bool
	}{
		{"failed", "'half done'; exit 1", true},
		{"succeeded", "'half done'; exit 0", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			a := &app{buildDir: root, installDir: filepath.Join(root, "install"), dataDir: root, elevated: true,
				results: map[string]*wsResult{}, notified: map[string]bool{}}
			writeFile(t, filepath.Join(root, "deploy", "update.ps1"), c.script)
			res, err := a.deploy()
			if (err != nil) != c.fails || !strings.Contains(res.Output, "half done") {
				t.Fatalf("got output %q and error %v, want the script's output and failure %v", res.Output, err, c.fails)
			}
			if log := readFile(t, filepath.Join(root, "last-deploy.log")); strings.Contains(log, "ERROR: ") != c.fails {
				t.Errorf("last-deploy.log is %q, want an error in it: %v", log, c.fails)
			}
			waitUntil(t, a, "the check after the deploy", stateSaved(a))
			if a.lastCheck.IsZero() {
				t.Error("lastCheck is not set")
			}
		})
	}
}

// update.ps1 refuses a config hunk nobody claimed; the button deploys all of them, as its text says (EG0123).
func TestDeployClaimsEveryHunk(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "deploy", "update.ps1"), "param([switch]$AllHunks)\n\"all=$AllHunks rest=$($args.Count)\"")
	if res := doHelper(&app{buildDir: root}, "deploy", "", "", false); !res.OK || strings.TrimSpace(res.Output) != "all=True rest=0" {
		t.Errorf("got %+v, want the script called with -AllHunks alone", res)
	}
}

// A check asked for while one runs is not dropped: the running one may have read the older state.
func TestCheckAllRunsAgain(t *testing.T) {
	root := t.TempDir()
	a := &app{buildDir: root, dataDir: root, results: map[string]*wsResult{}, notified: map[string]bool{}}
	var running []bool // a.checking at each change: at the start and the end of a run
	a.onChange = func() {
		a.mu.Lock()
		running = append(running, a.checking)
		first := len(running) == 1
		a.mu.Unlock()
		if first {
			a.checkAll()
			a.checkAll()
		}
	}
	a.checkAll()
	if want := []bool{true, true, true, false}; !slices.Equal(running, want) {
		t.Errorf("checking was %v, want %v: two runs", running, want)
	}
}

// A failed action can still have changed something (published, but the restart failed), so its
// workspace is refreshed. The installed config is no YAML mapping, so no port is queried.
func TestFailedActionRefreshes(t *testing.T) {
	for _, c := range []struct {
		name, body, want string
		call             func(*app) handler
		saves            bool // the refresh ends with a write of state.json
	}{
		{"publish", `{"ws":"` + publishWS + `","restart":true}`, "nothing published: ", func(a *app) handler { return a.apiPublish }, true},
		{"admin token", `{"ws":"` + publishWS + `"}`, "nothing published: ", func(a *app) handler { return a.apiAdminRegenerate }, false},
		{"service", `{"ws":"` + publishWS + `","action":"none"}`, "unknown service action", func(a *app) handler { return a.apiService }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := publishApp(t, publishOps) // no installed egw.exe, so a publish is refused
			a.elevated = true
			_, err := c.call(a)(httptest.NewRequest("POST", "/", strings.NewReader(c.body)))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got error %v, want %q", err, c.want)
			}
			waitUntil(t, a, "the refresh", func() bool { return a.results[publishWS] != nil })
			if c.saves {
				waitUntil(t, a, "the live check", stateSaved(a))
			}
		})
	}
}
