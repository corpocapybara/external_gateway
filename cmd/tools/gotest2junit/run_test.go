package main

import (
	"bytes"
	"encoding/xml"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// skipSlow skips a test that builds the tool and spawns go test in the fast
// tier (go test -short); see .ai/DEVELOPMENT.md "Running tests".
func skipSlow(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("slow tier: builds the tool and spawns go test; runs without -short")
	}
}

var (
	buildOnce sync.Once
	toolExe   string
	buildErr  error
	buildOut  []byte
	buildDir  string
)

// tool builds gotest2junit once per test binary.
func tool(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "gotest2junit-bin-")
		if buildErr != nil {
			return
		}
		toolExe = filepath.Join(buildDir, "gotest2junit.exe")
		cmd := exec.Command("go", "build", "-o", toolExe, ".")
		buildOut, buildErr = cmd.CombinedOutput()
	})
	if buildErr != nil {
		t.Fatalf("build: %v\n%s", buildErr, buildOut)
	}
	return toolExe
}

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		removeAll(buildDir)
	}
	os.Exit(code)
}

// removeAll retries: Windows keeps an exiting test binary locked briefly.
func removeAll(dir string) {
	for i := 0; i < 20; i++ {
		if os.RemoveAll(dir) == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// fixture copies testdata/fixture to a fresh temp dir and returns it.
func fixture(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gotest2junit-fx-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAll(dir) })
	src := filepath.Join("testdata", "fixture")
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		dst := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

type runResult struct {
	code   int
	stdout string
	stderr string
	report []byte
	cases  []testcase // parsed back from the report
	hub    counts
}

// runTool runs the built tool in dir with args, offline.
func runTool(t *testing.T, dir string, args ...string) runResult {
	t.Helper()
	cmd := exec.Command(tool(t), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local", "GOFLAGS=")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	r := runResult{stdout: out.String(), stderr: errb.String()}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	r.report, err = os.ReadFile(filepath.Join(dir, ".test-results", "junit.xml"))
	if err != nil {
		t.Fatalf("no report: %v\nstdout %s\nstderr %s", err, r.stdout, r.stderr)
	}
	if r.hub, err = hubCounts(r.report); err != nil {
		t.Fatalf("hub cannot parse report: %v\n%s", err, r.report)
	}
	r.cases = parseCases(t, r.report)
	if r.hub.Total != len(r.cases) {
		t.Errorf("hub total %d != %d testcases", r.hub.Total, len(r.cases))
	}
	return r
}

func parseCases(t *testing.T, doc []byte) []testcase {
	t.Helper()
	var s xmlSuites
	if err := xml.Unmarshal(doc, &s); err != nil {
		t.Fatalf("report not well-formed: %v\n%s", err, doc)
	}
	var cases []testcase
	for _, suite := range s.Suites {
		for _, c := range suite.Cases {
			st := statusPass
			if c.Failure != nil {
				st = statusFail
			} else if c.Skipped != nil {
				st = statusSkip
			}
			cases = append(cases, testcase{Package: c.Classname, Name: c.Name, Status: st})
		}
	}
	return cases
}

func names(cases []testcase) []string {
	var n []string
	for _, c := range cases {
		n = append(n, c.Package+" "+c.Name+" "+c.Status)
	}
	return n
}

func TestRun_PassesArgsAndExitStatus(t *testing.T) {
	skipSlow(t)
	dir := fixture(t)
	green := runTool(t, dir, "-count=1", "./green/...")
	if green.code != 0 || green.hub.Failed != 0 {
		t.Fatalf("green: exit %d, %+v\n%s", green.code, green.hub, green.stderr)
	}
	mixed := runTool(t, dir, "-count=1", "./mixed/...")
	if mixed.code != 1 || mixed.hub.Failed == 0 {
		t.Errorf("mixed: exit %d, %+v", mixed.code, mixed.hub)
	}
	for _, c := range mixed.cases {
		if c.Package != "fixture/mixed" {
			t.Errorf("pattern ./mixed/... reported %s", c.Package)
		}
	}
	one := runTool(t, dir, "-count=1", "-run", "^TestOne$", "./green/...")
	if got := names(one.cases); len(got) != 1 || got[0] != "fixture/green TestOne pass" {
		t.Errorf("-run TestOne gave %v", got)
	}
	short := runTool(t, dir, "-count=1", "-short", "-run", "TestSlow", "./green/...")
	if got := names(short.cases); len(got) != 1 || got[0] != "fixture/green TestSlow skip" {
		t.Errorf("-short gave %v", got)
	}
	if !strings.Contains(green.stdout, "ok  \tfixture/green") || !strings.Contains(green.stdout, "gotest2junit: 5 tests") ||
		strings.Contains(green.stdout, "PASS\n") {
		t.Errorf("console:\n%s", green.stdout)
	}
}

func TestRun_FullRunWritesReport(t *testing.T) {
	skipSlow(t)
	dir := fixture(t)
	r := runTool(t, dir, "-count=1", "./green/...", "./mixed/...")
	if len(r.cases) != 13 || r.hub != (counts{13, 9, 3, 1}) {
		t.Errorf("got %+v: %v", r.hub, names(r.cases))
	}
	if !bytes.Contains(r.report, []byte("<testsuites ")) || len(r.report) >= 16<<20 {
		t.Errorf("root or size wrong (%d bytes)", len(r.report))
	}
	for _, want := range []string{"TestTable/a", "TestParallelMix/bad", "TestParentFailsAfter/child"} {
		if !strings.Contains(strings.Join(names(r.cases), "\n"), want+" ") {
			t.Errorf("missing subtest %s", want)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".test-results", "*.tmp")); len(left) != 0 {
		t.Errorf("temp files left behind: %v", left)
	}
}

func TestRun_SubsetRewritesReport(t *testing.T) {
	skipSlow(t)
	dir := fixture(t)
	full := runTool(t, dir, "-count=1", "./green/...")
	sub := runTool(t, dir, "-count=1", "-run", "^TestOne$", "./green/...")
	if len(sub.cases) == 0 || len(sub.cases) >= len(full.cases) {
		t.Errorf("subset %d cases, full %d", len(sub.cases), len(full.cases))
	}
}

func TestRun_NoMatchWritesEmptyReport(t *testing.T) {
	skipSlow(t)
	dir := fixture(t)
	r := runTool(t, dir, "-count=1", "-run", "NoSuchTest", "./green/...")
	if r.code != 0 || len(r.cases) != 0 {
		t.Errorf("exit %d, cases %v", r.code, names(r.cases))
	}
}

func TestRun_WarmCacheSameCount(t *testing.T) {
	skipSlow(t)
	dir := fixture(t)
	first := runTool(t, dir, "./green/...")
	second := runTool(t, dir, "./green/...")
	if !strings.Contains(second.stdout, "(cached)") {
		t.Errorf("second run not cached:\n%s", second.stdout)
	}
	a, b := strings.Join(names(first.cases), "\n"), strings.Join(names(second.cases), "\n")
	if a != b || len(first.cases) != 5 {
		t.Errorf("first:\n%s\nsecond:\n%s", a, b)
	}
	seen := map[string]bool{}
	for _, n := range names(second.cases) {
		if seen[n] {
			t.Errorf("duplicate testcase %s", n)
		}
		seen[n] = true
	}
}

func TestRun_BuildFailureWritesValidReport(t *testing.T) {
	skipSlow(t)
	dir := fixture(t)
	r := runTool(t, dir, "-count=1", "./green/...", "./broken")
	if r.code == 0 {
		t.Error("build failure exited 0")
	}
	got := names(r.cases)
	joined := strings.Join(got, "\n")
	if len(got) != 6 || !strings.Contains(joined, "fixture/broken [build failed] fail") || !strings.Contains(joined, "fixture/green TestOne pass") {
		t.Errorf("cases: %v", got)
	}
	if !bytes.HasPrefix(r.report, []byte("<?xml")) || !bytes.Contains(r.report, []byte("<testsuites ")) {
		t.Error("report has garbage before the declaration or no testsuites root")
	}
}

func TestRun_GoTestFailsWithoutTests(t *testing.T) {
	skipSlow(t)
	dir := fixture(t)
	r := runTool(t, dir, "-count=x", "./green/...") // go test: usage error, exit 2, no events
	if r.code == 0 || r.hub.Failed != 1 || !strings.Contains(string(r.report), "[go test failed]") {
		t.Errorf("exit %d, %+v\n%s", r.code, r.hub, r.report)
	}
}

// repoRoot is the egw module root above this package.
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := findModuleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAgentsMDNamesEntrypoint(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if n := strings.Count(text, "go run ./cmd/tools/gotest2junit ./..."); n != 1 {
		t.Errorf("AGENTS.md names the entrypoint %d times, want 1", n)
	}
	inFence := false
	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence && strings.HasPrefix(strings.TrimSpace(line), "go test") {
			t.Errorf("AGENTS.md:%d gives another test command: %s", i+1, line)
		}
	}
}

func TestGitIgnoresReportDir(t *testing.T) {
	root := repoRoot(t)
	if _, err := exec.LookPath("git"); err != nil {
		if _, serr := os.Stat(filepath.Join(root, ".git")); serr == nil {
			t.Fatal("git not found but this is a git checkout")
		}
		t.Skip("not a git checkout")
	}
	cmd := exec.Command("git", "-C", root, "check-ignore", "-q", ".test-results/junit.xml")
	if err := cmd.Run(); err != nil {
		t.Errorf("git check-ignore .test-results/junit.xml: %v (want exit 0)", err)
	}
}

func TestToolImportsStdlibOnly(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if first := strings.SplitN(path, "/", 2)[0]; strings.Contains(first, ".") {
				t.Errorf("%s imports %s: the entrypoint must build offline from the standard library", f, path)
			}
		}
	}
}
