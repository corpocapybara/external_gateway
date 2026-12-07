package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"sort"
	"strings"
)

// event is one line of `go test -json` output (cmd/test2json), including the
// build events Go 1.24+ emits.
type event struct {
	Action      string
	Package     string
	Test        string
	Elapsed     float64
	Output      string
	ImportPath  string
	FailedBuild string
}

// Result statuses.
const (
	statusPass = "pass"
	statusFail = "fail"
	statusSkip = "skip"
)

// caseCap is the most output kept per testcase (its tail), while reading and
// in the report (D7).
const caseCap = 64 << 10

// notFinished is appended to the output of a test that started but never
// reported an end event (D5).
const notFinished = "(test did not finish: panic, timeout or exit)\n"

// testcase is one finished test instance, or a synthetic package-level case.
type testcase struct {
	Package string
	Name    string
	Status  string
	Elapsed float64
	Output  []byte
}

// instance is a test run that has started and not yet ended.
type instance struct {
	pkg, name     string
	parent        *instance
	output        []byte
	hasSubtests   bool
	subtestFailed bool
}

type pkgState struct {
	open    map[string]*instance // test name -> open instance
	results []*finished
	output  []byte // package-level output
	elapsed float64
	done    bool
}

// finished pairs a closed instance with its result, so the parent rule can
// be decided once the package ends.
type finished struct {
	inst *instance
	tc   testcase
}

// converter turns a go test -json stream into testcases. Feed it events with
// handle, then call finish.
type converter struct {
	pkgs    map[string]*pkgState
	order   []string          // package order of first appearance
	build   map[string][]byte // ImportPath -> build output
	verbose bool
	console io.Writer
	nonJSON io.Writer
	cases   []testcase
}

func newConverter(console, nonJSON io.Writer, verbose bool) *converter {
	return &converter{
		pkgs:    map[string]*pkgState{},
		build:   map[string][]byte{},
		verbose: verbose,
		console: console,
		nonJSON: nonJSON,
	}
}

// read consumes the whole stream. Lines are read without a length limit.
func (c *converter) read(r io.Reader) error {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			c.line(line)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (c *converter) line(line []byte) {
	trimmed := bytes.TrimSpace(line)
	var ev event
	if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, &ev) != nil || ev.Action == "" {
		if c.nonJSON != nil {
			c.nonJSON.Write(line)
		}
		return
	}
	c.handle(ev)
}

func (c *converter) pkg(name string) *pkgState {
	p, ok := c.pkgs[name]
	if !ok {
		p = &pkgState{open: map[string]*instance{}}
		c.pkgs[name] = p
		c.order = append(c.order, name)
	}
	return p
}

func (c *converter) print(s string) {
	if c.console != nil {
		io.WriteString(c.console, s)
	}
}

func (c *converter) handle(ev event) {
	switch ev.Action {
	case "build-output":
		c.build[ev.ImportPath] = appendTail(c.build[ev.ImportPath], ev.Output)
		c.print(ev.Output)
		return
	case "build-fail":
		return
	}
	if ev.Package == "" {
		return
	}
	p := c.pkg(ev.Package)
	if ev.Test == "" {
		switch ev.Action {
		case "output":
			p.output = appendTail(p.output, ev.Output)
			if c.verbose || ev.Output != "PASS\n" { // plain go test shows only "ok pkg"
				c.print(ev.Output)
			}
		case statusPass, statusFail, statusSkip:
			c.endPackage(ev.Package, ev.Action, ev.Elapsed, ev.FailedBuild)
		}
		return
	}
	switch ev.Action {
	case "run":
		inst := &instance{pkg: ev.Package, name: ev.Test}
		// The parent is the nearest open prefix: a subtest named "a/b" makes
		// TestX/a/b with no TestX/a.
		for i := strings.LastIndex(ev.Test, "/"); i > 0; i = strings.LastIndex(ev.Test[:i], "/") {
			if parent := p.open[ev.Test[:i]]; parent != nil {
				inst.parent = parent
				parent.hasSubtests = true
				break
			}
		}
		p.open[ev.Test] = inst
	case "output":
		if c.verbose {
			c.print(ev.Output)
		}
		if framing(ev.Output) {
			return // === RUN/PAUSE/CONT/NAME: plain go test hides them, the report does too
		}
		inst := p.open[ev.Test]
		if inst == nil { // output after the end event (rare): keep it with the package
			p.output = appendTail(p.output, ev.Output)
		} else {
			inst.output = appendTail(inst.output, ev.Output)
		}
	case statusPass, statusFail, statusSkip:
		inst := p.open[ev.Test]
		if inst == nil { // an end event without run: still a result
			inst = &instance{pkg: ev.Package, name: ev.Test}
		}
		delete(p.open, ev.Test)
		if ev.Action == statusFail && !c.verbose {
			c.print(string(inst.output))
		}
		c.close(p, inst, ev.Action, ev.Elapsed)
	}
}

func (c *converter) close(p *pkgState, inst *instance, status string, elapsed float64) {
	if status == statusFail && inst.parent != nil {
		inst.parent.subtestFailed = true
	}
	out := inst.output
	if status == statusPass {
		out = nil // a passed test's output is not reported
	}
	inst.output = nil
	p.results = append(p.results, &finished{inst: inst, tc: testcase{
		Package: inst.pkg, Name: inst.name, Status: status, Elapsed: elapsed, Output: out,
	}})
}

// endPackage closes the package: unfinished tests fail, parents are dropped
// by the parent rule, and a failed package with no failed case gets a
// synthetic one (D5, D6).
func (c *converter) endPackage(name, status string, elapsed float64, failedBuild string) {
	p := c.pkg(name)
	if p.done {
		return
	}
	p.done = true
	p.elapsed = elapsed
	// Close unfinished tests, children before parents, in a stable order.
	open := make([]*instance, 0, len(p.open))
	for _, inst := range p.open {
		open = append(open, inst)
	}
	sort.Slice(open, func(i, j int) bool {
		if strings.Count(open[i].name, "/") != strings.Count(open[j].name, "/") {
			return strings.Count(open[i].name, "/") > strings.Count(open[j].name, "/")
		}
		return open[i].name < open[j].name
	})
	for _, inst := range open {
		inst.output = appendTail(inst.output, notFinished)
		c.close(p, inst, statusFail, 0)
	}
	p.open = map[string]*instance{}

	failed := false
	for _, f := range p.results {
		if f.inst.hasSubtests && !keepParent(f) {
			continue
		}
		if f.tc.Status == statusFail {
			failed = true
		}
		c.cases = append(c.cases, f.tc)
	}
	if status == statusFail && !failed {
		tc := testcase{Package: name, Status: statusFail, Elapsed: elapsed}
		if failedBuild != "" {
			tc.Name = "[build failed]"
			tc.Output = c.build[failedBuild]
		} else {
			tc.Name = "[package failed]"
			tc.Output = p.output
		}
		c.cases = append(c.cases, tc)
	}
}

// finish ends every package still open (the stream stopped early) and
// returns the testcases in package order.
func (c *converter) finish() []testcase {
	for _, name := range c.order {
		if p := c.pkgs[name]; !p.done {
			status := statusPass
			if len(p.open) > 0 {
				status = statusFail
			}
			c.endPackage(name, status, 0, "")
		}
	}
	return c.cases
}

// keepParent decides whether a test with subtests is a testcase: only when
// it failed and either no subtest failed or it failed with output of its own
// (a t.Error in its body), so that failure is not lost (D5).
func keepParent(f *finished) bool {
	if f.tc.Status != statusFail {
		return false
	}
	if !f.inst.subtestFailed {
		return true
	}
	for _, line := range strings.Split(string(f.tc.Output), "\n") {
		if line != "" && !strings.HasPrefix(line, "--- ") && line+"\n" != notFinished {
			return true
		}
	}
	return false
}

// framing reports whether a test output line is one of the -v framing lines
// go test -json always produces.
func framing(s string) bool {
	for _, p := range []string{"=== RUN ", "=== PAUSE ", "=== CONT ", "=== NAME "} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// appendTail appends s to b and keeps only the last caseCap bytes.
func appendTail(b []byte, s string) []byte {
	b = append(b, s...)
	if len(b) > 2*caseCap {
		b = append([]byte(nil), b[len(b)-caseCap:]...)
	}
	return b
}

// tail returns the last n bytes of b.
func tail(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[len(b)-n:]
}
