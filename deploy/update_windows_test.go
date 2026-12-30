package deploy

// Runs the real deploy\update.ps1 (EG0114) in a temp checkout with a temp install dir. The service
// cmdlets are replaced by PowerShell functions that record their calls, and the workspace name
// matches no installed service, so no gateway can be touched.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Two workspaces: goodWS names no teleport connector and sorts (so is checked) first.
const (
	goodWS = "eg0114-good"
	testWS = "eg0114-test"
)

// The deployed texts; the sources carry trailing blanks, which the deploy trims, and a non-ASCII
// letter, which Windows PowerShell mangles when it reads or writes without an explicit UTF-8.
const (
	testConfig = `# zażółć
audit:
  dir: 'C:\never-created'
agents:
  - id: a
    token_sha256: "00"
    grants:
      - workspace: w
        role: r
roles:
  r:
    operations: [teleport.status]
workspaces:
  w:
    sites:
      teleport:
        environments:
          prod: {host: h}
`
	testOps = "operations:\n  teleport.status:\n    connector: teleport\n    site: teleport\n    method: STATUS\n"
	goodOps = "operations:\n  a.b:\n    connector: http-rest\n    site: a\n    method: GET\n    path: /x\n"
)

func withTrailingBlanks(s string) string { return strings.ReplaceAll(s, ":\n", ": \t\n") }

// skipSlow skips a test that runs go build in the fast tier (go test -short); see .ai/DEVELOPMENT.md "Running tests".
func skipSlow(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("slow tier: spawns go build and PowerShell; runs without -short")
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// buildEgw builds the real egw.exe; with dropConnector, from a source whose knownConnectors lacks it.
func buildEgw(t *testing.T, dropConnector string) string {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "built.exe")
	args := []string{"build", "-o", exe}
	if dropConnector != "" {
		src, err := filepath.Abs(filepath.Join("..", "internal", "policy", "connectors.go"))
		if err != nil {
			t.Fatal(err)
		}
		text, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		entry := `"` + dropConnector + `",`
		if strings.Count(string(text), entry) != 1 {
			t.Fatalf("%s not listed once in %s", entry, src)
		}
		old := filepath.Join(dir, "connectors.go")
		write(t, old, strings.Replace(string(text), entry, "", 1))
		overlay, _ := json.Marshal(map[string]map[string]string{"Replace": {src: old}})
		write(t, filepath.Join(dir, "overlay.json"), string(overlay))
		args = append(args, "-overlay", filepath.Join(dir, "overlay.json"))
	}
	if out, err := exec.Command("go", append(args, "../cmd/egw")...).CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return exe
}

type deployRun struct {
	out     string
	err     error
	install string
	oldExe  string   // content of the installed egw.exe before the run; "" there was none
	calls   []string // recorded service calls, in order
}

// runUpdate runs update.ps1 on goodWS and testWS, whose ops name the teleport connector; exe is
// what its build step yields. The install dir holds "old" files and the services count as running.
// missingOps names a workspace with no ops file.
func runUpdate(t *testing.T, exe, missingOps string) deployRun {
	t.Helper()
	return runUpdateServices(t, exe, missingOps, nil)
}

// runUpdateServices is runUpdate with, per workspace, how its service behaves (updateSetup.services).
func runUpdateServices(t *testing.T, exe, missingOps string, services map[string]string) deployRun {
	t.Helper()
	return runUpdateWith(t, updateSetup{exe: exe, missingOps: missingOps, services: services, args: "-AllHunks"})
}

type updateSetup struct {
	exe          string            // what the build step yields; "" fails the build
	missingOps   string            // a workspace with no ops file
	services     map[string]string // per workspace: see runUpdateWith
	args         string            // more update.ps1 arguments, as PowerShell text
	installedExe string            // file installed as egw.exe; "" a text file, "none" no file
}

// runUpdateWith runs update.ps1 as runUpdate says. A service in s.services: "" starts, "dead" stays
// stopped, "gone" is no longer found once it was started, "absent" is not installed. The script is
// called with &, as set-gitlab-token.ps1 and Provision-Slack.ps1 do; the caller prints CALLER=<its
// exit code> after it and passes that code on.
func runUpdateWith(t *testing.T, s updateSetup) deployRun {
	t.Helper()
	root := t.TempDir()
	repo, install, tmp := filepath.Join(root, "repo"), filepath.Join(root, "install"), filepath.Join(root, "tmp")
	for _, f := range []string{"update.ps1", "deploylib.ps1", "workspaces.ps1"} {
		text, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(repo, "deploy", f), string(text))
	}
	for ws, ops := range map[string]string{goodWS: goodOps, testWS: testOps} {
		write(t, filepath.Join(repo, "config."+ws+".yaml"), withTrailingBlanks(testConfig))
		if ws != s.missingOps {
			write(t, filepath.Join(repo, "operations."+ws+".yaml"), withTrailingBlanks(ops))
		}
		write(t, filepath.Join(install, ws, "config.yaml"), "old config")
		write(t, filepath.Join(install, ws, "operations.yaml"), "old ops")
	}
	stub := filepath.Join(root, "go.cmd") // called as: go -C <repo> build -o egw.exe ./cmd/egw/
	write(t, stub, "@copy /y \""+s.exe+"\" \"%~2\\egw.exe\" >nul\r\n")
	oldExe := "old exe"
	if s.installedExe == "none" {
		oldExe = ""
	} else if s.installedExe != "" {
		b, err := os.ReadFile(s.installedExe)
		if err != nil {
			t.Fatal(err)
		}
		oldExe = string(b)
	}
	if oldExe != "" {
		write(t, filepath.Join(install, "egw.exe"), oldExe)
	}
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}

	// Bounded: an exe that ignored --check-config would serve instead of exiting.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", `
$ErrorActionPreference = 'Stop'
$global:kind = @{ 'egw-`+goodWS+`' = '`+s.services[goodWS]+`'; 'egw-`+testWS+`' = '`+s.services[testWS]+`' }
$global:status = @{}
foreach ($n in $global:kind.Keys) { if ($global:kind[$n] -ne 'absent') { $global:status[$n] = 'Running' } }
function Get-Service { [CmdletBinding()] param($Name)
    if ($global:status[$Name]) { [pscustomobject]@{ Name = $Name; Status = $global:status[$Name] } } else { Write-Error "no service $Name" } }
function Stop-Service { [CmdletBinding()] param($Name)
    if ($global:status[$Name]) { Write-Host "SVC=stop $Name"; $global:status[$Name] = 'Stopped' } else { Write-Error "no service $Name" } }
function Start-Service { [CmdletBinding()] param($Name)
    Write-Host "SVC=start $Name"
    switch ($global:kind[$Name]) { 'dead' { Write-Error "cannot start $Name" } 'gone' { $global:status.Remove($Name) } default { $global:status[$Name] = 'Running' } } }
& '`+filepath.Join(repo, "deploy", "update.ps1")+`' -InstallDir '`+install+`' -GoExe '`+stub+`' `+s.args+`
Write-Host "CALLER=$LASTEXITCODE"
exit $LASTEXITCODE`)
	cmd.Env = append(os.Environ(), "TEMP="+tmp, "TMP="+tmp)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	r := deployRun{out: string(out), err: err, install: install, oldExe: oldExe, calls: outputLines(string(out), "SVC=")}

	left, err := filepath.Glob(filepath.Join(tmp, "egw-deploy-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("stage folder left behind: %v", left)
	}
	return r
}

// assertNothingDeployed: the run failed, touched no service and left every installed file alone.
func assertNothingDeployed(t *testing.T, r deployRun) {
	t.Helper()
	if r.err == nil {
		t.Errorf("deploy succeeded")
	}
	assertUntouched(t, r)
}

// The outage of 2026-12-21: the new egw.exe has no teleport connector, the ops of one workspace name it.
func TestUpdateRefusesUnknownConnector(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	r := runUpdate(t, buildEgw(t, "teleport"), "")
	for _, want := range []string{goodWS + ": config check: ok", `operation teleport.status: unknown connector "teleport"`, "config check failed for " + testWS + "; nothing deployed"} {
		if !containsUnwrapped(r.out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	assertNothingDeployed(t, r)
}

// A missing file is found while staging, so also before any stop.
func TestUpdateRefusesMissingOps(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	exe := filepath.Join(t.TempDir(), "never-run.exe")
	write(t, exe, "x")
	r := runUpdate(t, exe, testWS)
	if !containsUnwrapped(r.out, "operations."+testWS+".yaml") {
		t.Errorf("output does not name the missing file")
	}
	assertNothingDeployed(t, r)
}

func TestUpdateDeploysCheckedConfig(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	exe := buildEgw(t, "")
	r := runUpdate(t, exe, "")
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	if got := strings.Join(r.calls, ","); got != "stop egw-"+goodWS+",stop egw-"+testWS+",start egw-"+goodWS+",start egw-"+testWS {
		t.Errorf("service calls %q\n%s", got, r.out)
	}
	assertDeployDone(t, r)
	built, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(filepath.Join(r.install, "egw.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if string(installed) != string(built) {
		t.Error("installed egw.exe is not the built one")
	}
	for ws, ops := range map[string]string{goodWS: goodOps, testWS: testOps} {
		assertContent(t, filepath.Join(r.install, ws, "config.yaml"), testConfig)
		assertContent(t, filepath.Join(r.install, ws, "operations.yaml"), ops)
	}
}

// fakeExe stands in for an egw.exe whose config check exits with code, and builds faster than the real one.
func fakeExe(t *testing.T, code int) string {
	t.Helper()
	return buildExe(t, fmt.Sprintf("package main\n\nimport \"os\"\n\nfunc main() { os.Exit(%d) }\n", code))
}

func buildExe(t *testing.T, source string) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "main.go"), source)
	exe := filepath.Join(dir, "built.exe")
	if out, err := exec.Command("go", "build", "-o", exe, filepath.Join(dir, "main.go")).CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return exe
}

// A gateway that does not come up fails the deploy, after the others were started; the calling
// script goes on and sees exit code 1 (EG0119).
func TestUpdateReportsFailedStart(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	exe := fakeExe(t, 0)
	for _, c := range []struct {
		name     string
		services map[string]string
		failed   []string
	}{
		{"first fails", map[string]string{goodWS: "dead"}, []string{goodWS}},
		{"both fail", map[string]string{goodWS: "dead", testWS: "dead"}, []string{goodWS, testWS}},
		{"first not found after its start", map[string]string{goodWS: "gone"}, []string{goodWS}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := runUpdateServices(t, exe, "", c.services)
			var exit *exec.ExitError
			if !errors.As(r.err, &exit) || exit.ExitCode() != 1 {
				t.Errorf("got %v, want exit code 1", r.err)
			}
			if got := outputLines(r.out, "CALLER="); len(got) != 1 || got[0] != "1" {
				t.Errorf("the calling script saw %q, want 1", got)
			}
			if got := strings.Join(r.calls, ","); !strings.HasSuffix(got, ",start egw-"+goodWS+",start egw-"+testWS) {
				t.Errorf("service calls %q, want both started", got)
			}
			want := "files copied, but not running: egw-" + strings.Join(c.failed, ", egw-")
			if got := outputLines(r.out, "Deploy failed: "); len(got) != 1 || got[0] != want {
				t.Errorf("summary %q, want %q", got, want)
			}
			for _, ws := range []string{goodWS, testWS} {
				if failed := strings.Contains(r.out, "egw-"+ws+" failed to start"); failed != slices.Contains(c.failed, ws) {
					t.Errorf("%s reported as failed: %v", ws, failed)
				}
			}
			if strings.Contains(r.out, "Deploy done") {
				t.Error("output says Deploy done")
			}
			if t.Failed() {
				t.Log(r.out)
			}
		})
	}
}

func TestUpdateSkipsServiceNotInstalled(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	r := runUpdateServices(t, fakeExe(t, 0), "", map[string]string{goodWS: "absent"})
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	if got := strings.Join(r.calls, ","); got != "stop egw-"+testWS+",start egw-"+testWS {
		t.Errorf("service calls %q", got)
	}
	assertDeployDone(t, r)
	if !strings.Contains(r.out, "egw-"+goodWS+" not installed, skipping") {
		t.Errorf("the skipped service is not named\n%s", r.out)
	}
}

// assertDeployDone: the script said so, and its caller saw exit code 0.
func assertDeployDone(t *testing.T, r deployRun) {
	t.Helper()
	if got := outputLines(r.out, "CALLER="); len(got) != 1 || got[0] != "0" {
		t.Errorf("the calling script saw %q, want 0\n%s", got, r.out)
	}
	if got := outputLines(r.out, "Deploy done: "); len(got) != 1 {
		t.Errorf("output lacks Deploy done\n%s", r.out)
	}
}

// Every refused workspace is named, after all were checked; any non-zero exit refuses, 2 (an exe
// that does not know --check-config) included.
func TestAssertConfigs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, codes, want string }{
		{"all pass", "0,0,0", "ERR="},
		{"one refused, one too old", "1,0,2", "ERR=config check failed for a, c; nothing deployed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// A function named like the staged exe's path stands in for it.
			out, err := runPS(t, `$global:codes = @(`+c.codes+`); $global:i = 0
Set-Item -LiteralPath 'function:global:S:\egw.exe' -Value { cmd /c "exit $($global:codes[$global:i++])" }
function Join-Path($a, $b) { "$a\$b" }
$e = ''
try { Assert-EgwConfigs -StageDir 'S:' -Names 'a','b','c' } catch { $e = $_.Exception.Message }
'RESULT=ERR=' + $e + '|RUNS=' + $global:i`)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := outputLines(out, "RESULT="); len(got) != 1 || got[0] != c.want+"|RUNS=3" {
				t.Errorf("got %q, want %q\n%s", got, c.want+"|RUNS=3", out)
			}
		})
	}
}
