// Package claudesessions reads Claude Code transcripts (JSONL files under the
// owner's ~/.claude/projects) and returns per-transcript token and tool-call
// figures, never their text (EG0142). The gateway service reads them for a
// fenced workspace whose folders Claude sessions elsewhere may not open.
package claudesessions

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Query selects the transcripts and the window.
type Query struct {
	Root    string   // absolute path of the projects folder
	Include []string // folder-name globs (path.Match, case-insensitive)
	Exclude []string // folder-name globs removed from Include
	Start   time.Time
	End     time.Time // exclusive
}

// ModelUsage is one model's calls and token sums in one transcript.
type ModelUsage struct {
	Calls           int64 `json:"calls"`
	Input           int64 `json:"input"`
	Output          int64 `json:"output"`
	CacheRead       int64 `json:"cache_read"`
	CacheCreation   int64 `json:"cache_creation"`
	CacheCreation5m int64 `json:"cache_creation_5m"`
	CacheCreation1h int64 `json:"cache_creation_1h"`
}

// Row is one transcript's figures. It has no field that can carry text.
type Row struct {
	Session     string                 `json:"session"`
	Agent       string                 `json:"agent"`
	Project     string                 `json:"project"`
	First       string                 `json:"first"`
	Last        string                 `json:"last"`
	Models      map[string]*ModelUsage `json:"models"`
	Tools       map[string]int64       `json:"tools"`
	ToolErrors  map[string]int64       `json:"tool_errors"`
	Compactions int64                  `json:"compactions"`

	first, last time.Time
	counted     bool
}

// Reply is the op's answer.
type Reply struct {
	Start string `json:"start"`
	End   string `json:"end"`
	Rows  []*Row `json:"rows"`
}

// Seams for tests: file creation time and opening a file or folder.
var (
	birthTime = fileBirthTime
	openFile  = func(name string) (io.ReadCloser, error) { return os.Open(name) }
	readDir   = os.ReadDir
	statFile  = os.Stat
)

// checkEvery is how many lines pass between context checks.
const checkEvery = 1000

type transcript struct {
	path, project, session, agent string
	birth                         time.Time
}

// Match reports whether a folder name is selected by include and not exclude.
func Match(name string, include, exclude []string) bool {
	n := strings.ToLower(name)
	in := false
	for _, g := range include {
		if ok, _ := path.Match(strings.ToLower(g), n); ok {
			in = true
			break
		}
	}
	if !in {
		return false
	}
	for _, g := range exclude {
		if ok, _ := path.Match(strings.ToLower(g), n); ok {
			return false
		}
	}
	return true
}

// Usage scans the selected transcripts and sums their in-window figures.
func Usage(ctx context.Context, q Query) (*Reply, error) {
	if q.Root == "" || !filepath.IsAbs(q.Root) {
		return nil, errors.New("claude-sessions: transcripts_root must be an absolute path")
	}
	files, err := list(ctx, q)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(files, func(i, j int) bool {
		if !files[i].birth.Equal(files[j].birth) {
			return files[i].birth.Before(files[j].birth)
		}
		return files[i].path < files[j].path
	})
	c := &counter{q: q, msgs: map[string]bool{}, uses: map[string]bool{}, errs: map[string]bool{},
		compacts: map[string]bool{}, toolName: map[string]string{}}
	rows := []*Row{}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("claude-sessions: %w", err)
		}
		row, err := c.scan(ctx, f)
		if err != nil {
			return nil, err
		}
		if row != nil && row.counted {
			row.First = row.first.UTC().Format(time.RFC3339Nano)
			row.Last = row.last.UTC().Format(time.RFC3339Nano)
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].first.Equal(rows[j].first) {
			return rows[i].first.Before(rows[j].first)
		}
		if rows[i].Session != rows[j].Session {
			return rows[i].Session < rows[j].Session
		}
		return rows[i].Agent < rows[j].Agent
	})
	return &Reply{Start: q.Start.UTC().Format(time.RFC3339Nano), End: q.End.UTC().Format(time.RFC3339Nano), Rows: rows}, nil
}

// list finds the main and subagent transcripts of the selected folders whose
// modification time is not before the window start.
func list(ctx context.Context, q Query) ([]transcript, error) {
	entries, err := readDir(q.Root)
	if err != nil {
		return nil, fmt.Errorf("claude-sessions: cannot read transcripts_root: %w", bare(err))
	}
	var out []transcript
	for _, e := range entries {
		if !Match(e.Name(), q.Include, q.Exclude) {
			continue
		}
		if !e.IsDir() { // a junction or symlink to a folder is followed, as os.path.isdir
			st, err := statFile(filepath.Join(q.Root, e.Name()))
			if errors.Is(err, fs.ErrNotExist) || (err == nil && !st.IsDir()) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("claude-sessions: cannot stat folder %s: %w", e.Name(), bare(err))
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("claude-sessions: %w", err)
		}
		project := e.Name()
		dir := filepath.Join(q.Root, project)
		items, err := readDir(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("claude-sessions: cannot read folder %s: %w", project, bare(err))
		}
		for _, it := range items {
			name := it.Name()
			if it.IsDir() || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			stem := strings.TrimSuffix(name, ".jsonl")
			if t, ok, err := keep(filepath.Join(dir, name), q.Start); err != nil {
				return nil, fmt.Errorf("claude-sessions: folder %s: %w", project, err)
			} else if ok {
				out = append(out, transcript{path: filepath.Join(dir, name), project: project, session: stem, birth: t})
			}
		}
		// subagent transcripts: every *.jsonl under <stem>/subagents/, whatever the main file's time
		for _, it := range items {
			if !it.IsDir() {
				continue
			}
			sub := filepath.Join(dir, it.Name(), "subagents")
			subs, err := walkJSONL(sub)
			if err != nil {
				return nil, fmt.Errorf("claude-sessions: cannot read a subagents folder of %s: %w", project, bare(err))
			}
			for _, rel := range subs {
				p := filepath.Join(sub, filepath.FromSlash(rel))
				t, ok, err := keep(p, q.Start)
				if err != nil {
					return nil, fmt.Errorf("claude-sessions: folder %s: %w", project, err)
				}
				if ok {
					out = append(out, transcript{path: p, project: project, session: it.Name(),
						agent: strings.TrimSuffix(rel, ".jsonl"), birth: t})
				}
			}
		}
	}
	return out, nil
}

// walkJSONL lists the *.jsonl files under dir (slash-separated, relative);
// a missing dir is empty.
func walkJSONL(dir string) ([]string, error) {
	var out []string
	var walk func(rel string) error
	walk = func(rel string) error {
		items, err := readDir(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		for _, it := range items {
			r := it.Name()
			if rel != "" {
				r = rel + "/" + r
			}
			if it.IsDir() {
				if err := walk(r); err != nil {
					return err
				}
			} else if strings.HasSuffix(r, ".jsonl") {
				out = append(out, r)
			}
		}
		return nil
	}
	return out, walk("")
}

// keep stats a file: its birth time, and whether it was modified at or after
// start. A file gone since listing is skipped.
func keep(p string, start time.Time) (time.Time, bool, error) {
	st, err := statFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return time.Time{}, false, nil
		}
		return time.Time{}, false, fmt.Errorf("cannot stat a transcript: %w", bare(err))
	}
	if st.ModTime().Before(start) {
		return time.Time{}, false, nil
	}
	return birthTime(p, st), true, nil
}

type counter struct {
	q                          Query
	msgs, uses, errs, compacts map[string]bool
	toolName                   map[string]string
}

// record holds only the fields counted; text fields are never decoded.
type record struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	UUID      string `json:"uuid"`
	Timestamp string `json:"timestamp"`
	Message   *struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Usage   *usage          `json:"usage"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type usage struct {
	Input         int64 `json:"input_tokens"`
	Output        int64 `json:"output_tokens"`
	CacheRead     int64 `json:"cache_read_input_tokens"`
	CacheCreation int64 `json:"cache_creation_input_tokens"`
	Split         *struct {
		M5 int64 `json:"ephemeral_5m_input_tokens"`
		H1 int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

type item struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	ToolUseID string `json:"tool_use_id"`
	IsError   bool   `json:"is_error"`
}

func (c *counter) scan(ctx context.Context, f transcript) (*Row, error) {
	rc, err := openFile(f.path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("claude-sessions: cannot open a transcript in folder %s: %w", f.project, bare(err))
	}
	defer rc.Close()
	row := &Row{Session: f.session, Agent: f.agent, Project: f.project, Models: map[string]*ModelUsage{},
		Tools: map[string]int64{}, ToolErrors: map[string]int64{}}
	br := bufio.NewReaderSize(rc, 64*1024)
	n := 0
	for {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			c.line(row, line)
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return nil, fmt.Errorf("claude-sessions: cannot read a transcript in folder %s: %w", f.project, bare(rerr))
		}
		n++
		if n%checkEvery == 0 {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("claude-sessions: %w", err)
			}
		}
	}
	return row, nil
}

func (c *counter) line(row *Row, line []byte) {
	var r record
	if json.Unmarshal(line, &r) != nil || r.Timestamp == "" {
		return
	}
	var items []item
	if r.Message != nil && len(r.Message.Content) > 0 && r.Message.Content[0] == '[' {
		_ = json.Unmarshal(r.Message.Content, &items)
	}
	// tool names are learnt from every tool use, in window or not, so an
	// in-window error of an earlier use keeps its name (walk() gives "?" there)
	if r.Type == "assistant" {
		for _, it := range items {
			if it.Type == "tool_use" && it.ID != "" {
				if _, ok := c.toolName[it.ID]; !ok {
					c.toolName[it.ID] = it.Name
				}
			}
		}
	}
	t, err := time.Parse(time.RFC3339Nano, r.Timestamp)
	if err != nil || t.Before(c.q.Start) || !t.Before(c.q.End) {
		return
	}
	hit := false
	switch r.Type {
	case "assistant":
		if m := r.Message; m != nil && m.ID != "" && m.Usage != nil && !c.msgs[m.ID] {
			c.msgs[m.ID] = true
			model := safeName(m.Model)
			mu := row.Models[model]
			if mu == nil {
				mu = &ModelUsage{}
				row.Models[model] = mu
			}
			u := m.Usage
			mu.Calls++
			mu.Input += u.Input
			mu.Output += u.Output
			mu.CacheRead += u.CacheRead
			mu.CacheCreation += u.CacheCreation
			if u.Split != nil {
				mu.CacheCreation5m += u.Split.M5
				mu.CacheCreation1h += u.Split.H1
			}
			hit = true
		}
		for _, it := range items {
			if it.Type == "tool_use" && it.ID != "" && !c.uses[it.ID] {
				c.uses[it.ID] = true
				row.Tools[safeName(it.Name)]++
				hit = true
			}
		}
	case "user":
		for _, it := range items {
			if it.Type == "tool_result" && it.IsError && it.ToolUseID != "" && !c.errs[it.ToolUseID] {
				c.errs[it.ToolUseID] = true
				row.ToolErrors[safeName(c.toolName[it.ToolUseID])]++
				hit = true
			}
		}
	case "system":
		if r.Subtype == "compact_boundary" && r.UUID != "" && !c.compacts[r.UUID] {
			c.compacts[r.UUID] = true
			row.Compactions++
			hit = true
		}
	}
	if hit {
		if !row.counted || t.Before(row.first) {
			row.first = t
		}
		if !row.counted || t.After(row.last) {
			row.last = t
		}
		row.counted = true
	}
}

// bare drops the path of a *fs.PathError, so an error reply names no file.
func bare(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// nameRe is what a tool name or model id may look like; anything else (free
// text in a hallucinated tool name) is reported as "?", so no text leaves.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9_.:@/-]{1,128}$`)

func safeName(s string) string {
	if nameRe.MatchString(s) || s == "<synthetic>" { // Claude Code's own no-API record keeps its name
		return s
	}
	return "?"
}
