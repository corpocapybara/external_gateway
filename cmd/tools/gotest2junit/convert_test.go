package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// convertFile runs the converter over a recorded go test -json file.
func convertFile(t *testing.T, name string, verbose bool) ([]testcase, string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var console bytes.Buffer
	c := newConverter(&console, io.Discard, verbose)
	if err := c.read(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	return c.finish(), console.String()
}

// statuses maps "package test" to its statuses, in order.
func statuses(cases []testcase) map[string][]string {
	m := map[string][]string{}
	for _, tc := range cases {
		k := tc.Package + " " + tc.Name
		m[k] = append(m[k], tc.Status)
	}
	return m
}

func wantStatuses(t *testing.T, cases []testcase, want map[string]string) {
	t.Helper()
	got := statuses(cases)
	if len(got) != len(want) || len(cases) != len(want) {
		t.Errorf("got %d cases (%d names) %v, want %d", len(cases), len(got), got, len(want))
	}
	for k, w := range want {
		if g := got[k]; len(g) != 1 || g[0] != w {
			t.Errorf("%s: got %v, want [%s]", k, g, w)
		}
	}
}

// checkReport renders cases and asserts the hub would count them as given.
func checkReport(t *testing.T, cases []testcase, total, failed, skipped int) []byte {
	t.Helper()
	doc := renderJUnit(cases)
	c, err := hubCounts(doc)
	if err != nil {
		t.Fatalf("hub parse: %v\n%s", err, doc)
	}
	if c != (counts{total, total - failed - skipped, failed, skipped}) {
		t.Errorf("hub counts %+v, want total %d failed %d skipped %d", c, total, failed, skipped)
	}
	return doc
}

func TestConvert_FailSkip(t *testing.T) {
	cases, console := convertFile(t, "mixed.jsonl", false)
	const p = "fixture/mixed "
	wantStatuses(t, cases, map[string]string{
		p + "TestPass":                   statusPass,
		p + "TestFail":                   statusFail,
		p + "TestSkip":                   statusSkip,
		p + "TestParallelMix/ok":         statusPass,
		p + "TestParallelMix/bad":        statusFail,
		p + "TestParentFailsAfter/child": statusPass,
		p + "TestParentFailsAfter":       statusFail,
		p + "TestSkippedParent/child":    statusPass,
	})
	doc := checkReport(t, cases, 8, 3, 1)
	for _, want := range []string{`<failure message="Failed">`, `<skipped message="Skipped">`, "boom &lt;&amp;&gt;", "not today"} {
		if !bytes.Contains(doc, []byte(want)) {
			t.Errorf("report lacks %q", want)
		}
	}
	if bytes.Contains(doc, []byte("fine")) {
		t.Error("a passed test's output is in the report")
	}
	if !strings.Contains(console, "boom") || strings.Contains(console, "=== RUN") {
		t.Errorf("console without -v should show failures only:\n%s", console)
	}
}

func TestConvert_ParallelInterleaved(t *testing.T) {
	cases, _ := convertFile(t, "mixed.jsonl", false)
	for _, tc := range cases {
		switch tc.Name {
		case "TestParallelMix/ok":
			if tc.Status != statusPass || len(tc.Output) != 0 {
				t.Errorf("ok: %s %q", tc.Status, tc.Output)
			}
		case "TestParallelMix/bad":
			if !bytes.Contains(tc.Output, []byte("bad out")) || bytes.Contains(tc.Output, []byte("ok out")) {
				t.Errorf("bad got misattributed output %q", tc.Output)
			}
		case "TestParallelMix":
			t.Error("a parent whose subtest failed must not be a testcase")
		}
	}
	// The table's three parallel subtests, and not their parent.
	green, _ := convertFile(t, "green.jsonl", false)
	wantStatuses(t, green, map[string]string{
		"fixture/green TestOne":     statusPass,
		"fixture/green TestTable/a": statusPass,
		"fixture/green TestTable/b": statusPass,
		"fixture/green TestTable/c": statusPass,
		"fixture/green TestSlow":    statusPass,
	})
}

func TestConvert_CachedRerunSameCases(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "green_cached.jsonl"))
	if err != nil || !bytes.Contains(data, []byte("(cached)")) {
		t.Fatalf("recording is not a cached run: %v", err)
	}
	fresh, _ := convertFile(t, "green.jsonl", false)
	cached, _ := convertFile(t, "green_cached.jsonl", false)
	if fmt.Sprint(statuses(fresh)) != fmt.Sprint(statuses(cached)) || len(fresh) != len(cached) {
		t.Errorf("cached run differs:\nfresh  %v\ncached %v", statuses(fresh), statuses(cached))
	}
}

func TestConvert_ParentFailsAfterSubtests(t *testing.T) {
	cases, _ := convertFile(t, "mixed.jsonl", false)
	for _, tc := range cases {
		if tc.Name == "TestParentFailsAfter" && !bytes.Contains(tc.Output, []byte("parent body failed")) {
			t.Errorf("parent failure output lost: %q", tc.Output)
		}
		if tc.Name == "TestSkippedParent" {
			t.Error("a skipped parent with subtests is not a leaf")
		}
	}
}

func TestConvert_CountTwo(t *testing.T) {
	cases, _ := convertFile(t, "count2.jsonl", false)
	got := statuses(cases)
	for _, name := range []string{"TestOne", "TestTable/a", "TestTable/b", "TestTable/c"} {
		if s := got["fixture/green "+name]; len(s) != 2 || s[0] != statusPass || s[1] != statusPass {
			t.Errorf("%s: %v, want two passes", name, s)
		}
	}
	if len(cases) != 8 {
		t.Errorf("got %d cases, want 8: %v", len(cases), got)
	}
}

func TestConvert_PanicAndTimeout(t *testing.T) {
	cases, _ := convertFile(t, "panics.jsonl", false)
	wantStatuses(t, cases, map[string]string{
		"fixture/panics TestFailsFirst": statusFail,
		"fixture/panics TestPanics":     statusFail,
	})
	for _, tc := range cases {
		if tc.Name == "TestPanics" && !bytes.Contains(tc.Output, []byte("kaboom")) {
			t.Errorf("panic output lost: %q", tc.Output)
		}
	}
	// A timed-out test never gets an end event; it must still fail.
	cases, _ = convertFile(t, "timeout.jsonl", false)
	wantStatuses(t, cases, map[string]string{
		"fixture/hangs TestQuick": statusPass,
		"fixture/hangs TestHangs": statusFail,
	})
	for _, tc := range cases {
		if tc.Name == "TestHangs" && (!bytes.Contains(tc.Output, []byte(notFinished)) || !bytes.Contains(tc.Output, []byte("timed out"))) {
			t.Errorf("timeout output: %q", tc.Output)
		}
	}
	checkReport(t, cases, 2, 1, 0)
}

func TestConvert_BuildFailure(t *testing.T) {
	cases, console := convertFile(t, "broken.jsonl", false)
	wantStatuses(t, cases, map[string]string{"fixture/broken [build failed]": statusFail})
	if !bytes.Contains(cases[0].Output, []byte("undefined: undefinedFunc")) {
		t.Errorf("build output missing: %q", cases[0].Output)
	}
	if !strings.Contains(console, "undefinedFunc") {
		t.Error("build output not printed")
	}
	checkReport(t, cases, 1, 1, 0)
}

// TestConvert_UnfinishedWithoutPackageEnd: the stream stops mid-test (go
// test killed); the open test fails, a finished one keeps its status.
func TestConvert_UnfinishedWithoutPackageEnd(t *testing.T) {
	in := `{"Action":"run","Package":"p","Test":"TestA"}
{"Action":"pass","Package":"p","Test":"TestA"}
{"Action":"run","Package":"p","Test":"TestB"}
{"Action":"run","Package":"p","Test":"TestB/sub"}
`
	c := newConverter(nil, nil, false)
	if err := c.read(strings.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	cases := c.finish()
	// TestB/sub is open and fails; TestB also never ended and its failed
	// subtest makes it no leaf.
	wantStatuses(t, cases, map[string]string{"p TestA": statusPass, "p TestB/sub": statusFail})
}

// convertString runs the converter over inline events.
func convertString(t *testing.T, in string) []testcase {
	t.Helper()
	c := newConverter(nil, nil, false)
	if err := c.read(strings.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	return c.finish()
}

// TestConvert_SlashInSubtestName: t.Run("a/b") gives TestX/a/b with no
// TestX/a; TestX is still its parent and no leaf.
func TestConvert_SlashInSubtestName(t *testing.T) {
	cases := convertString(t, `{"Action":"run","Package":"p","Test":"TestX"}
{"Action":"run","Package":"p","Test":"TestX/a/b"}
{"Action":"pass","Package":"p","Test":"TestX/a/b"}
{"Action":"pass","Package":"p","Test":"TestX"}
{"Action":"pass","Package":"p"}
`)
	wantStatuses(t, cases, map[string]string{"p TestX/a/b": statusPass})
}

// TestConvert_ParentOwnFailureKept: a parent failing in its own body while a
// subtest failed too keeps its testcase; one failing only through its
// subtest does not.
func TestConvert_ParentOwnFailureKept(t *testing.T) {
	ev := func(test, action, out string) string {
		if out != "" {
			return `{"Action":"output","Package":"p","Test":"` + test + `","Output":"` + out + `\n"}` + "\n"
		}
		return `{"Action":"` + action + `","Package":"p","Test":"` + test + `"}` + "\n"
	}
	in := ev("TestOwn", "run", "") + ev("TestOwn/s", "run", "") + ev("TestOwn/s", "fail", "") +
		ev("TestOwn", "", "    x_test.go:9: own failure") + ev("TestOwn", "", "--- FAIL: TestOwn (0.00s)") + ev("TestOwn", "fail", "") +
		ev("TestVia", "run", "") + ev("TestVia/s", "run", "") + ev("TestVia/s", "fail", "") +
		ev("TestVia", "", "--- FAIL: TestVia (0.00s)") + ev("TestVia", "fail", "") +
		`{"Action":"fail","Package":"p"}` + "\n"
	cases := convertString(t, in)
	wantStatuses(t, cases, map[string]string{
		"p TestOwn/s": statusFail, "p TestOwn": statusFail, "p TestVia/s": statusFail,
	})
}

func TestReader_LongLineAndNonJSON(t *testing.T) {
	big := strings.Repeat("x", 1<<20)
	in := "not json at all\n" +
		`{"Action":"run","Package":"p","Test":"TestBig"}` + "\n" +
		`{"Action":"output","Package":"p","Test":"TestBig","Output":"` + big + `\n"}` + "\n" +
		"{broken json\n" +
		`{"Action":"fail","Package":"p","Test":"TestBig"}` + "\n" +
		`{"Action":"run","Package":"p","Test":"TestAfter"}` + "\n" +
		`{"Action":"pass","Package":"p","Test":"TestAfter"}` + "\n" +
		`{"Action":"fail","Package":"p"}`
	var nonJSON bytes.Buffer
	c := newConverter(nil, &nonJSON, false)
	if err := c.read(strings.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	cases := c.finish()
	wantStatuses(t, cases, map[string]string{"p TestBig": statusFail, "p TestAfter": statusPass})
	if n := len(cases[0].Output); n > 2*caseCap || n < caseCap {
		t.Errorf("kept %d bytes of output, want the tail of about %d", n, caseCap)
	}
	if nonJSON.String() != "not json at all\n{broken json\n" {
		t.Errorf("non-JSON lines: %q", nonJSON.String())
	}
}

func TestXMLSanitisesTextAndAttrs(t *testing.T) {
	bad := "a\x00b\x1bc" + string(rune(0xFFFE)) + "d\xffe\tf"
	cases := []testcase{{Package: "p" + bad, Name: "T" + bad, Status: statusFail, Output: []byte(bad + "é")}}
	doc := checkReport(t, cases, 1, 1, 0)
	if err := xml.Unmarshal(doc, new(struct{})); err != nil {
		t.Fatalf("not well-formed: %v", err)
	}
	if !bytes.Contains(doc, []byte(`name="Tabcde&#x9;f"`)) || !bytes.Contains(doc, []byte("abcde&#x9;fé")) {
		t.Errorf("sanitised wrongly:\n%s", doc)
	}
	// A multi-byte rune cut by truncation is dropped, not kept as garbage.
	cut := string(tail([]byte("ééé"), 5))
	if got := xmlSafe(cut); got != "éé" {
		t.Errorf("cut rune: %q", got)
	}
}

func TestTextBudgetManyFailures(t *testing.T) {
	out := bytes.Repeat([]byte("y"), caseCap)
	cases := make([]testcase, 5000)
	for i := range cases {
		cases[i] = testcase{Package: "p", Name: fmt.Sprintf("TestN%d", i), Status: statusFail, Output: out}
	}
	doc := checkReport(t, cases, 5000, 5000, 0)
	if len(doc) >= 16<<20 {
		t.Errorf("report is %d bytes, over the hub's 16 MiB", len(doc))
	}
	// Escaping grows text: newlines and tabs are written as &#xA; and &#x9;.
	nl := bytes.Repeat([]byte("\n\t"), caseCap/2)
	for i := range cases[:200] {
		cases[i].Output = nl
	}
	doc = checkReport(t, cases[:200], 200, 200, 0)
	if len(doc) > maxReport {
		t.Errorf("newline-heavy report is %d bytes, over %d", len(doc), maxReport)
	}
	// A few failures keep the full 64 KiB each.
	if got := caseTextCap(cases[:3]); got != caseCap {
		t.Errorf("cap for 3 failures = %d", got)
	}
}

func TestVerboseStopsAtArgs(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"./..."}, false},
		{[]string{"-v", "./..."}, true},
		{[]string{"-test.v=true"}, true},
		{[]string{"-run", "-v"}, true}, // ambiguous on purpose: go test reads it as -run's value; only console differs
		{[]string{"./...", "-args", "-v"}, false},
		{[]string{"-vet=off"}, false},
	} {
		if got := verbose(tc.args); got != tc.want {
			t.Errorf("verbose(%q) = %v", tc.args, got)
		}
	}
	_, console := convertFile(t, "green.jsonl", true)
	if !strings.Contains(console, "=== RUN   TestOne") {
		t.Error("-v console lacks test output")
	}
}

func TestFindModuleRoot(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := findModuleRoot(deep); err != nil || got != root {
		t.Errorf("findModuleRoot = %q, %v; want %q", got, err, root)
	}
}

func TestWriteReport_RenameWhileOpen(t *testing.T) {
	saved := renameWait
	renameWait = 0
	defer func() { renameWait = saved }()
	path := filepath.Join(t.TempDir(), ".test-results", "junit.xml")
	if err := writeReport(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path) // on Windows this blocks a rename over the file
	if err != nil {
		t.Fatal(err)
	}
	err = writeReport(path, []byte("new"))
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Errorf("report = %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.tmp")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

func TestHubCounts_Rules(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      counts
		bad       bool
	}{
		{"testsuite root", `<testsuite><testcase/><testcase><failure/></testcase></testsuite>`, counts{2, 1, 1, 0}, false},
		{"bom and declaration", bom + `<?xml version="1.0"?><testsuites><testsuite><testcase><skipped/></testcase></testsuite></testsuites>`, counts{1, 0, 0, 1}, false},
		{"error is failed", `<testsuites><testcase><error/></testcase></testsuites>`, counts{1, 0, 1, 0}, false},
		{"failure beats skipped", `<testsuites><testcase><skipped/><failure/></testcase></testsuites>`, counts{1, 0, 1, 0}, false},
		{"nested suites all count", `<testsuites><testsuite><testsuite><testcase/></testsuite><testcase/></testsuite></testsuites>`, counts{2, 2, 0, 0}, false},
		{"other root refused", `<results><testcase/></results>`, counts{}, true},
		{"not xml", `junk`, counts{}, true},
	} {
		got, err := hubCounts([]byte(tc.doc))
		if (err != nil) != tc.bad || got != tc.want {
			t.Errorf("%s: got %+v, %v", tc.name, got, err)
		}
	}
}

// bom is the UTF-8 byte order mark the hub strips.
var bom = string(rune(0xFEFF))

// counts mirrors the hub's Counts(total, passed, failed, skipped).
type counts struct{ Total, Passed, Failed, Skipped int }

// hubCounts applies the CentrumDowodzenia hub's junit rules
// (centrum/testruns.py parse_junit): a leading BOM is dropped, the root must
// be testsuite or testsuites, every testcase anywhere counts, one with a
// failure or error child is failed, else one with a skipped child is
// skipped, else passed.
func hubCounts(doc []byte) (counts, error) {
	doc = bytes.TrimPrefix(doc, []byte(bom))
	dec := xml.NewDecoder(bytes.NewReader(doc))
	var c counts
	var stack []string
	var caseFailed, caseSkipped bool
	root := ""
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return counts{}, err
		}
		switch el := tok.(type) {
		case xml.StartElement:
			name := el.Name.Local
			if root == "" {
				root = name
				if name != "testsuite" && name != "testsuites" {
					return counts{}, fmt.Errorf("root %q", name)
				}
			}
			if len(stack) > 0 && stack[len(stack)-1] == "testcase" {
				switch name {
				case "failure", "error":
					caseFailed = true
				case "skipped":
					caseSkipped = true
				}
			}
			if name == "testcase" {
				caseFailed, caseSkipped = false, false
			}
			stack = append(stack, name)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
			if el.Name.Local == "testcase" {
				c.Total++
				switch {
				case caseFailed:
					c.Failed++
				case caseSkipped:
					c.Skipped++
				default:
					c.Passed++
				}
			}
		}
	}
	if root == "" {
		return counts{}, fmt.Errorf("no root element")
	}
	return c, nil
}
