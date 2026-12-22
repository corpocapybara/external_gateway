//go:build windows

package main

// Tests of the elevated actions (EG0118). The workspace name matches no installed service, so no
// gateway can be touched.

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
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
	a := &app{buildDir: filepath.Join(root, "repo"), installDir: filepath.Join(root, "install"), dataDir: root}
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

// The build dir has no config.<ws>.yaml, so the check queries no service or port.
func TestDeployRechecksAfterFailure(t *testing.T) {
	root := t.TempDir()
	a := &app{buildDir: root, installDir: filepath.Join(root, "install"), dataDir: root, elevated: true,
		results: map[string]*wsResult{}, notified: map[string]bool{}}
	writeFile(t, filepath.Join(root, "deploy", "update.ps1"), "'half done'; exit 1")
	res, err := a.deploy()
	if err == nil || !strings.Contains(res.Output, "half done") {
		t.Fatalf("got output %q and error %v, want the script's output and a failure", res.Output, err)
	}
	if log := readFile(t, filepath.Join(root, "last-deploy.log")); !strings.Contains(log, "ERROR: ") {
		t.Errorf("last-deploy.log has no error: %q", log)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		a.mu.Lock()
		checked := !a.lastCheck.IsZero()
		a.mu.Unlock()
		if checked {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no check after a failed deploy")
		}
	}
}
