package claudesessions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	wStart = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	wEnd   = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
)

const sentinel = "SENTINEL-TEXT-42"

func asst(ts, id, model string, in, out, cr, cw, c5, c1 int64, tools ...string) string {
	content := []map[string]interface{}{{"type": "text", "text": sentinel + " reply"}}
	for _, t := range tools {
		parts := strings.SplitN(t, ":", 2)
		content = append(content, map[string]interface{}{"type": "tool_use", "id": parts[0], "name": parts[1],
			"input": map[string]string{"command": sentinel + " input"}})
	}
	r := map[string]interface{}{"type": "assistant", "timestamp": ts, "uuid": "u-" + id + ts,
		"message": map[string]interface{}{"id": id, "model": model, "content": content,
			"usage": map[string]interface{}{"input_tokens": in, "output_tokens": out, "cache_read_input_tokens": cr,
				"cache_creation_input_tokens": cw,
				"cache_creation":              map[string]int64{"ephemeral_5m_input_tokens": c5, "ephemeral_1h_input_tokens": c1}}}}
	b, _ := json.Marshal(r)
	return string(b)
}

func result(ts, toolID string, isErr bool) string {
	r := map[string]interface{}{"type": "user", "timestamp": ts, "uuid": "r-" + toolID + ts,
		"message": map[string]interface{}{"role": "user", "content": []map[string]interface{}{
			{"type": "tool_result", "tool_use_id": toolID, "is_error": isErr, "content": sentinel + " result"}}}}
	b, _ := json.Marshal(r)
	return string(b)
}

func compact(ts, uuid string) string {
	return `{"type":"system","subtype":"compact_boundary","uuid":"` + uuid + `","timestamp":"` + ts + `","content":"` + sentinel + `"}`
}

func title(ts string) string {
	return `{"type":"summary","summary":"` + sentinel + ` title","timestamp":"` + ts + `"}`
}

func prompt(ts string) string {
	return `{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":"` + sentinel + ` prompt"}}`
}

// write puts lines into root/rel and sets its modification time inside the window.
func write(t *testing.T, root, rel string, lines ...string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mt := wStart.Add(12 * time.Hour)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	return p
}

func run(t *testing.T, root string, inc, exc []string) *Reply {
	t.Helper()
	r, err := Usage(context.Background(), Query{Root: root, Include: inc, Exclude: exc, Start: wStart, End: wEnd})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestUsageCountsTokensAndTools(t *testing.T) {
	root := t.TempDir()
	write(t, root, "C--dev-acme/s1.jsonl",
		title("2027-01-01T01:00:00Z"),
		prompt("2027-01-01T01:00:00Z"),
		asst("2026-12-31T23:59:59.999Z", "m0", "opus", 1000, 1000, 0, 0, 0, 0, "t0:Read"), // before start
		asst("2027-01-01T00:00:00Z", "m1", "opus", 10, 20, 30, 40, 15, 25, "t1:Bash"),     // at start: counts
		asst("2027-01-01T00:00:00Z", "m1", "opus", 10, 20, 30, 40, 15, 25, "t2:Grep"),     // same message id: usage once, new tool counts
		result("2027-01-01T00:00:01Z", "t1", true),
		result("2027-01-01T00:00:02Z", "t1", true),                              // repeated error: once
		result("2027-01-01T00:00:03Z", "t0", true),                              // in-window error of an out-of-window use: name kept
		asst("2027-01-01T02:00:00.500+02:00", "m2", "sonnet", 1, 2, 3, 4, 0, 4), // 00:00:00.5Z: counts
		compact("2027-01-01T05:00:00Z", "c1"),
		compact("2027-01-01T05:00:00Z", "c1"),
		"not json {",
		asst("2027-01-02T00:00:00Z", "m3", "opus", 1000, 1000, 0, 0, 0, 0, "t3:Read"), // at end: out
		asst("2027-01-02T01:00:00+01:00", "m4", "opus", 1000, 1000, 0, 0, 0, 0),       // = end: out
	)
	// a row with only an error
	write(t, root, "C--dev-acme/s2.jsonl",
		asst("2026-12-31T10:00:00Z", "m9", "opus", 5, 5, 0, 0, 0, 0, "t9:Edit"),
		result("2027-01-01T03:00:00Z", "t9", true))
	rep := run(t, root, []string{"C--dev-acme*"}, nil)
	if len(rep.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rep.Rows))
	}
	r := rep.Rows[0]
	if r.Session != "s1" || r.Agent != "" || r.Project != "C--dev-acme" {
		t.Fatalf("row ids = %+v", r)
	}
	if r.First != "2027-01-01T00:00:00Z" || r.Last != "2027-01-01T05:00:00Z" {
		t.Errorf("first/last = %s %s", r.First, r.Last)
	}
	if got := *r.Models["opus"]; got != (ModelUsage{Calls: 1, Input: 10, Output: 20, CacheRead: 30, CacheCreation: 40, CacheCreation5m: 15, CacheCreation1h: 25}) {
		t.Errorf("opus = %+v", got)
	}
	if got := *r.Models["sonnet"]; got != (ModelUsage{Calls: 1, Input: 1, Output: 2, CacheRead: 3, CacheCreation: 4, CacheCreation1h: 4}) {
		t.Errorf("sonnet = %+v", got)
	}
	if len(r.Models) != 2 || r.Tools["Bash"] != 1 || r.Tools["Grep"] != 1 || len(r.Tools) != 2 {
		t.Errorf("models/tools = %v %v", r.Models, r.Tools)
	}
	if r.ToolErrors["Bash"] != 1 || r.ToolErrors["Read"] != 1 || len(r.ToolErrors) != 2 || r.Compactions != 1 {
		t.Errorf("errors/compactions = %v %d", r.ToolErrors, r.Compactions)
	}
	r2 := rep.Rows[1]
	if r2.Session != "s2" || r2.ToolErrors["Edit"] != 1 || len(r2.Models) != 0 || len(r2.Tools) != 0 {
		t.Errorf("error-only row = %+v", r2)
	}
	b, _ := json.Marshal(rep)
	if strings.Contains(string(b), sentinel) || strings.Contains(string(b), filepath.ToSlash(root)) ||
		strings.Contains(string(b), strings.ReplaceAll(root, `\`, `\\`)) || strings.Contains(string(b), "s1.jsonl") {
		t.Errorf("reply leaks text or paths: %s", b)
	}
	// nothing in window: rows is [] not null
	empty := run(t, root, []string{"nomatch*"}, nil)
	if b, _ := json.Marshal(empty); !strings.Contains(string(b), `"rows":[]`) {
		t.Errorf("empty reply = %s", b)
	}
}

func TestUsageForkDedupe(t *testing.T) {
	root := t.TempDir()
	shared := []string{
		asst("2027-01-01T01:00:00Z", "m1", "opus", 10, 10, 0, 0, 0, 0, "t1:Bash"),
		result("2027-01-01T01:00:01Z", "t1", true),
		compact("2027-01-01T01:00:02Z", "c1"),
	}
	older := write(t, root, "C--dev-acme/zz-original.jsonl", shared...)
	write(t, root, "C--dev-acme/aa-fork.jsonl", append(append([]string{}, shared...),
		asst("2027-01-01T02:00:00Z", "m2", "opus", 1, 1, 0, 0, 0, 0))...)
	orig := birthTime
	t.Cleanup(func() { birthTime = orig })
	birthTime = func(p string, _ os.FileInfo) time.Time {
		if p == older {
			return wStart.Add(-48 * time.Hour)
		}
		return wStart.Add(-24 * time.Hour)
	}
	rep := run(t, root, []string{"C--dev-acme"}, nil)
	by := map[string]*Row{}
	for _, r := range rep.Rows {
		by[r.Session] = r
	}
	o, f := by["zz-original"], by["aa-fork"]
	if o == nil || f == nil {
		t.Fatalf("rows = %+v", rep.Rows)
	}
	if o.Models["opus"].Calls != 1 || o.Tools["Bash"] != 1 || o.ToolErrors["Bash"] != 1 || o.Compactions != 1 {
		t.Errorf("original = %+v", o)
	}
	if f.Models["opus"].Calls != 1 || f.Models["opus"].Input != 1 || len(f.Tools) != 0 || len(f.ToolErrors) != 0 || f.Compactions != 0 {
		t.Errorf("fork = %+v %+v", f, f.Models["opus"])
	}
}

func TestUsageIncludeExclude(t *testing.T) {
	root := t.TempDir()
	line := asst("2027-01-01T01:00:00Z", "", "opus", 1, 1, 0, 0, 0, 0)
	n := 0
	mk := func(rel string) {
		n++
		write(t, root, rel, strings.Replace(line, `"id":""`, `"id":"m`+string(rune('a'+n))+`"`, 1))
	}
	mk("C--dev-acme/a.jsonl")
	mk("C--dev-ACME-api/b.jsonl")
	mk("C--dev-acme-dev-tools/c.jsonl")
	mk("C--dev-Acme-Dev-Tools-x/d.jsonl")
	mk("C--dev-other/e.jsonl")
	mk("C--dev-acme/a/subagents/agent-1.jsonl")
	mk("C--dev-acme/old/subagents/workflows/wf_1/agent-2.jsonl") // main transcript absent or old: kept
	mk("C--dev-acme-dev-tools/c/subagents/agent-3.jsonl")
	// a session folder with no subagents folder (only tool-results) lists no error
	if err := os.MkdirAll(filepath.Join(root, "C--dev-acme", "nosub", "tool-results"), 0o755); err != nil {
		t.Fatal(err)
	}
	// modified in the window but no in-window record: no row
	write(t, root, "C--dev-acme/quiet.jsonl", strings.Replace(asst("2026-12-30T01:00:00Z", "", "opus", 1, 1, 0, 0, 0, 0), `"id":""`, `"id":"mq"`, 1))
	// a file modified before start is not read
	p := write(t, root, "C--dev-acme/stale.jsonl", strings.Replace(line, `"id":""`, `"id":"mz"`, 1))
	old := wStart.Add(-time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	rep := run(t, root, []string{"C--dev-acme*"}, []string{"c--dev-acme-dev-tools*"})
	got := map[string]bool{}
	for _, r := range rep.Rows {
		got[r.Project+"|"+r.Session+"|"+r.Agent] = true
	}
	want := map[string]bool{
		"C--dev-acme|a|":                         true,
		"C--dev-ACME-api|b|":                     true,
		"C--dev-acme|a|agent-1":                  true,
		"C--dev-acme|old|workflows/wf_1/agent-2": true,
	}
	if len(got) != len(want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	for k := range want {
		if !got[k] {
			t.Errorf("missing row %s (got %v)", k, got)
		}
	}
	if !Match("C--DEV-ACME", []string{"c--dev-acme"}, nil) || Match("C--dev-acme-dev-tools", []string{"C--dev-acme*"}, []string{"C--DEV-ACME-DEV-TOOLS*"}) {
		t.Error("Match is not case-insensitive on include and exclude")
	}
}

type errFile struct{}

func (errFile) Read([]byte) (int, error) { return 0, errors.New("disk") }
func (errFile) Close() error             { return nil }

func TestUsageFailures(t *testing.T) {
	root := t.TempDir()
	long := asst("2027-01-01T01:00:00Z", "m1", "opus", 7, 7, 0, 0, 0, 0)
	long = strings.Replace(long, sentinel+" reply", strings.Repeat("x", 2<<20), 1)
	p := write(t, root, "C--dev-acme/a.jsonl", "{bad", long, "")
	rep := run(t, root, []string{"C--dev-acme"}, nil)
	if len(rep.Rows) != 1 || rep.Rows[0].Models["opus"].Input != 7 {
		t.Fatalf("2 MiB line not read: %+v", rep.Rows)
	}

	q := Query{Root: root, Include: []string{"C--dev-acme"}, Start: wStart, End: wEnd}
	origOpen, origRead := openFile, readDir
	t.Cleanup(func() { openFile, readDir = origOpen, origRead })

	openFile = func(string) (io.ReadCloser, error) { return nil, fs.ErrNotExist }
	if r, err := Usage(context.Background(), q); err != nil || len(r.Rows) != 0 {
		t.Errorf("vanished file: %v %+v", err, r)
	}
	openFile = func(string) (io.ReadCloser, error) { return nil, fs.ErrPermission }
	if _, err := Usage(context.Background(), q); err == nil || strings.Contains(err.Error(), p) {
		t.Errorf("unreadable file: err = %v", err)
	}
	openFile = func(string) (io.ReadCloser, error) { return errFile{}, nil }
	if _, err := Usage(context.Background(), q); err == nil {
		t.Error("read error: no error")
	}
	openFile = origOpen

	readDir = func(name string) ([]os.DirEntry, error) {
		if filepath.Base(name) == "subagents" {
			return nil, fs.ErrPermission
		}
		return origRead(name)
	}
	write(t, root, "C--dev-acme/a/subagents/x.jsonl", long)
	if _, err := Usage(context.Background(), q); err == nil {
		t.Error("unreadable subfolder: no error")
	}
	readDir = origRead

	q2 := q
	q2.Root = filepath.Join(root, "missing")
	if _, err := Usage(context.Background(), q2); err == nil {
		t.Error("missing root: no error")
	}
	q3 := q
	q3.Root = "relative/path"
	if _, err := Usage(context.Background(), q3); err == nil {
		t.Error("relative root: no error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Usage(ctx, q); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled context: err = %v", err)
	}
}

func TestUsageOrder(t *testing.T) {
	root := t.TempDir()
	// names oppose time order: rows sort by first record, not by name
	write(t, root, "C--dev-acme/aa.jsonl", asst("2027-01-01T05:00:00Z", "m1", "opus", 1, 1, 0, 0, 0, 0))
	write(t, root, "C--dev-acme/zz.jsonl", asst("2027-01-01T01:00:00Z", "m2", "opus", 1, 1, 0, 0, 0, 0))
	rep := run(t, root, []string{"C--dev-acme"}, nil)
	if len(rep.Rows) != 2 || rep.Rows[0].Session != "zz" || rep.Rows[1].Session != "aa" {
		t.Fatalf("row order = %+v", rep.Rows)
	}
	// equal birth times: the copied record goes to the path that sorts first
	root2 := t.TempDir()
	shared := asst("2027-01-01T01:00:00Z", "m1", "opus", 1, 1, 0, 0, 0, 0)
	write(t, root2, "C--dev-acme/bb.jsonl", shared)
	write(t, root2, "C--dev-acme/aa.jsonl", shared)
	orig := birthTime
	t.Cleanup(func() { birthTime = orig })
	birthTime = func(string, os.FileInfo) time.Time { return wStart }
	rep = run(t, root2, []string{"C--dev-acme"}, nil)
	if len(rep.Rows) != 1 || rep.Rows[0].Session != "aa" {
		t.Fatalf("tie-break rows = %+v", rep.Rows)
	}
}

func TestUsageStatVanished(t *testing.T) {
	root := t.TempDir()
	write(t, root, "C--dev-acme/a.jsonl", asst("2027-01-01T01:00:00Z", "m1", "opus", 1, 1, 0, 0, 0, 0))
	orig := statFile
	t.Cleanup(func() { statFile = orig })
	statFile = func(string) (os.FileInfo, error) { return nil, &fs.PathError{Op: "stat", Path: root, Err: fs.ErrNotExist} }
	if rep := run(t, root, []string{"C--dev-acme"}, nil); len(rep.Rows) != 0 {
		t.Errorf("vanished at stat: rows = %+v", rep.Rows)
	}
	statFile = func(string) (os.FileInfo, error) { return nil, &fs.PathError{Op: "stat", Path: root, Err: fs.ErrPermission} }
	_, err := Usage(context.Background(), Query{Root: root, Include: []string{"C--dev-acme"}, Start: wStart, End: wEnd})
	if err == nil || !errors.Is(err, fs.ErrPermission) || strings.Contains(err.Error(), root) {
		t.Errorf("stat denied: err = %v (want permission, no path)", err)
	}
}

func TestUsageNamesAndLinkStat(t *testing.T) {
	root := t.TempDir()
	write(t, root, "C--dev-acme/a.jsonl",
		asst("2027-01-01T01:00:00Z", "m1", "claude-opus-5-5", 1, 1, 0, 0, 0, 0, "t1:mcp__srv__do_thing", "t2:please run rm -rf and tell "+sentinel),
		asst("2027-01-01T01:00:01Z", "m2", "model with "+sentinel, 1, 1, 0, 0, 0, 0),
		asst("2027-01-01T01:00:02Z", "m3", "<synthetic>", 0, 0, 0, 0, 0, 0),
		result("2027-01-01T01:00:03Z", "t2", true))
	rep := run(t, root, []string{"C--dev-acme*"}, nil)
	r := rep.Rows[0]
	if r.Tools["mcp__srv__do_thing"] != 1 || r.Tools["?"] != 1 || r.ToolErrors["?"] != 1 || len(r.ToolErrors) != 1 ||
		r.Models["claude-opus-5-5"] == nil || r.Models["?"] == nil || r.Models["<synthetic>"] == nil {
		t.Errorf("names = %v %v", r.Tools, r.Models)
	}
	if b, _ := json.Marshal(rep); strings.Contains(string(b), sentinel) {
		t.Errorf("free text in a name leaked: %s", b)
	}
	// a matched non-folder entry (a link) whose stat is denied fails the call
	if err := os.WriteFile(filepath.Join(root, "C--dev-acme-link"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	orig := statFile
	t.Cleanup(func() { statFile = orig })
	statFile = func(p string) (os.FileInfo, error) {
		if filepath.Base(p) == "C--dev-acme-link" {
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrPermission}
		}
		return orig(p)
	}
	if _, err := Usage(context.Background(), Query{Root: root, Include: []string{"C--dev-acme*"}, Start: wStart, End: wEnd}); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("denied link stat: err = %v", err)
	}
	statFile = orig
	if rep := run(t, root, []string{"C--dev-acme*"}, nil); len(rep.Rows) != 1 {
		t.Errorf("a plain file matching include is skipped: rows = %d", len(rep.Rows))
	}
}
