package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Private-looking values are put together here, so that this file holds none itself.
var (
	fakeUUID  = "ab12cd34-" + "ab12-4b12-8b12-ab12cd34ef56"
	fakeUser  = "C:/" + "Users/" + "realname/x"
	fakeToken = "glpat" + "-" + strings.Repeat("a1", 10)
)

func TestMatchKinds(t *testing.T) {
	path, session, token := "<local user path>", "<session id>", "<token>"
	for _, c := range []struct{ line, want string }{
		{"see " + fakeUser, path},
		{`"C:\\` + `Users\\realname\\x"`, path},
		{"cd /c/" + "Users/realname", path},
		{"cat /mnt/c/" + "users/realname/x", path},
		{"open /" + "Users/realname/x", path},
		{"ls /" + "home/realname", path},
		{".claude/projects/C--" + "Users-realname-src", path},
		{"C:/" + "Users/<user>/x, C:/" + "Users/%USERNAME%, C:\\" + "Users\\$env:USERNAME, C:/" + "Users/you/x, C:/" + "Users/...", ""},
		{"GET /api/v3/core/" + "users/realname and /api/" + "home/x", ""},
		{"local_" + fakeUUID, session},
		{"old Session " + fakeUUID, session},
		{"Temp/claude/0123/" + strings.ToUpper(fakeUUID) + "/tasks", session},
		{"const propID = " + fakeUUID, ""},
		{"session 00000000-0000-0000-0000-000000000000", ""},
		{"key " + fakeToken, token},
		{"xoxc" + "-" + strings.Repeat("1", 24), token},
		{"-----BEGIN RSA " + "PRIVATE KEY-----", token},
		{"glpat-xxx and xoxc- and risk-assessment-of-the-whole-gateway-config", ""},
		{fakeUser + " " + fakeToken, path + "," + token},
	} {
		if got := strings.Join(matchKinds(c.line), ","); got != c.want {
			t.Errorf("matchKinds(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

func TestOpenEdgeTerm(t *testing.T) {
	for _, c := range []struct {
		term, line string
		want       bool
	}{
		{"zork", "zork_config zorkco", false}, {"*zork*", "zork_config", true}, {"*zork*", "azorkb", true},
		{"zork*", "zorkco", true}, {"zork*", "azork", false}, {"*zork", "zorkco", false}, {"*", "x", false},
	} {
		if got := contains(c.line, c.term); got != c.want {
			t.Errorf("contains(%q, %q) = %v, want %v", c.line, c.term, got, c.want)
		}
	}
}

func TestBlobText(t *testing.T) {
	terms := []string{"qq", "*zo*", "zork"}
	if text, use := blobText([]byte("\xff\xfez\x00o\x00"), terms); text != "zo" || len(use) != 3 {
		t.Errorf("UTF-16 LE: %q %q", text, use)
	}
	if text, use := blobText([]byte("\xfe\xff\x00z\x00o"), terms); text != "zo" || len(use) != 3 {
		t.Errorf("UTF-16 BE: %q %q", text, use)
	}
	if _, use := blobText([]byte("PNG\x00 qq"), terms); strings.Join(use, ",") != "zork" {
		t.Errorf("binary keeps terms %q, want zork", use)
	}
	if _, use := blobText([]byte("text qq"), terms); len(use) != 3 {
		t.Errorf("text keeps terms %q, want all", use)
	}
}

const zero = "0000000000000000000000000000000000000000"

// TestPrePush runs the check on one repo: each kind of leak on its own branch over a clean, published main.
func TestPrePush(t *testing.T) {
	r := newRepo(t, testTerms+"*blorb*\n")
	const me = "t <t@example.invalid>"
	var s strings.Builder
	n := 0
	commit := func(branch, from, author, msg string, files ...string) {
		n++
		fmt.Fprintf(&s, "commit refs/heads/%s\nauthor %s %d +0000\ncommitter %s %d +0000\n%s", branch, author, 1700000000+n, me, 1700000000+n, fiData(msg))
		if from != "" && from != branch {
			fmt.Fprintf(&s, "from refs/heads/%s\n", from)
		}
		for i := 0; i < len(files); i += 2 {
			if files[i+1] == "" {
				fmt.Fprintf(&s, "D %s\n", files[i])
			} else {
				fmt.Fprintf(&s, "M 100644 inline %s\n%s", files[i], fiData(files[i+1]))
			}
		}
	}
	commit("main", "", me, "start", "a.txt", "fine\n")
	commit("clean", "main", me, "more", "b.txt", "still fine\n")
	commit("term", "main", me, "x", "n.txt", "one\nuse zork\n")
	commit("inner", "main", me, "x", "n.txt", "blorb_config\n")
	commit("user", "main", me, "x", "n.txt", fakeUser+"\n")
	commit("session", "main", me, "x", "n.txt", "local_"+fakeUUID+"\n")
	commit("token", "main", me, "x", "n.txt", fakeToken+"\n")
	commit("path", "main", me, "x", "zork/a.txt", "fine\n") // the blob is published, the path is new
	commit("message", "main", me, "x\n\nabout zork")
	commit("author", "main", "Z <zork@example.invalid>", "x")
	commit("removed", "main", me, "x", "n.txt", "zork\n")
	commit("removed", "removed", me, "x", "n.txt", "") // the tip is clean, the commit under it is not
	commit("marker", "main", me, "x", "n.txt", "zork "+allowMarker+"\n")
	commit("listed", "main", me, "x", "n.txt", "  a listed zork line\n")
	commit("utf16", "main", me, "x", "n.txt", "\xff\xfez\x00o\x00r\x00k\x00")
	commit("oldleak", "", me, "x", "o.txt", "zork\n") // stands for a published history that already leaks
	commit("overleak", "oldleak", me, "x", "p.txt", "fine\n")
	r.fastImport(s.String())
	r.gitIn("tag about zork\n", "tag", "-a", "v1", "-F", "-", "main")
	r.write(allowRel, "# lines\na listed zork line\n")
	oid := map[string]string{"v1": strings.TrimSpace(r.git("rev-parse", "v1"))}
	for _, l := range strings.Split(strings.TrimSpace(r.git("for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads")), "\n") {
		k, v, _ := strings.Cut(l, " ")
		oid[k] = v
	}
	r.git("update-ref", "refs/remotes/origin/main", oid["main"])
	r.git("update-ref", "refs/remotes/origin/oldleak", oid["oldleak"])

	push := func(lines ...string) (int, string) {
		var stderr bytes.Buffer
		code := runPrePush([]string{"origin", "url"}, r.dir, strings.NewReader(strings.Join(lines, "")), &stderr)
		return code, stderr.String()
	}
	line := func(local, remoteRef, remoteOid string) string {
		return fmt.Sprintf("refs/heads/x %s %s %s\n", local, remoteRef, remoteOid)
	}
	const priv = "private name (" + termsRel + " or a config host)"
	in := func(b, rest string) string { return "leakcheck: commit " + short(oid[b]) + " " + rest }
	msgLine := func(kind, b string, n int) string {
		return fmt.Sprintf("leakcheck: %s %s header and message:%d: %s", kind, short(oid[b]), n, priv)
	}
	under := strings.TrimSpace(r.git("rev-parse", "removed~1"))
	for _, c := range []struct {
		name, in string
		want     []string // hit lines; none: the push goes through
	}{
		{"new branch, clean", line(oid["clean"], "refs/heads/clean", zero), nil},
		{"fast-forward, clean", line(oid["clean"], "refs/heads/main", oid["main"]), nil},
		{"nothing new", line(oid["main"], "refs/heads/main", oid["main"]), nil},
		{"no refs", "", nil},
		{"term", line(oid["term"], "refs/heads/main", oid["main"]), []string{in("term", "file n.txt:2: "+priv)}},
		{"term inside a word", line(oid["inner"], "refs/heads/b", zero), []string{in("inner", "file n.txt:1: "+priv)}},
		{"user path", line(oid["user"], "refs/heads/b", zero), []string{in("user", "file n.txt:1: local user path")}},
		{"session id", line(oid["session"], "refs/heads/b", zero), []string{in("session", "file n.txt:1: session id")}},
		{"token", line(oid["token"], "refs/heads/b", zero), []string{in("token", "file n.txt:1: token")}},
		{"path of a published blob", line(oid["path"], "refs/heads/b", zero), []string{in("path", "path ***/a.txt: "+priv)}},
		{"message", line(oid["message"], "refs/heads/b", zero), []string{msgLine("commit", "message", 8)}},
		{"author", line(oid["author"], "refs/heads/b", zero), []string{msgLine("commit", "author", 3)}},
		{"tag message", line(oid["v1"], "refs/tags/v1", zero), []string{msgLine("tag", "v1", 6)}},
		{"ref name", line(oid["main"], "refs/heads/zork", zero), []string{"leakcheck: ref refs/heads/***: " + priv}},
		{"leak removed again", line(oid["removed"], "refs/heads/b", zero),
			[]string{"leakcheck: commit " + short(under) + " file n.txt:1: " + priv}},
		{"UTF-16", line(oid["utf16"], "refs/heads/b", zero), []string{in("utf16", "file n.txt:1: "+priv)}},
		{"allow marker", line(oid["marker"], "refs/heads/b", zero), nil},
		{"allow file", line(oid["listed"], "refs/heads/b", zero), nil},
		{"second ref leaks", line(oid["clean"], "refs/heads/c", zero) + line(oid["token"], "refs/heads/b", zero),
			[]string{in("token", "file n.txt:1: token")}},
		{"old leak is not new", line(oid["overleak"], "refs/heads/oldleak", oid["oldleak"]), nil},
		{"forced push scans everything", line(oid["overleak"], "refs/heads/main", oid["main"]), []string{in("oldleak", "file o.txt:1: "+priv)}},
		{"remote commit unknown here", line(oid["overleak"], "refs/heads/main", strings.Repeat("1", 40)),
			[]string{in("oldleak", "file o.txt:1: "+priv)}},
	} {
		code, out := push(c.in)
		want := ""
		if len(c.want) > 0 {
			want = strings.Join(c.want, "\n") + "\n" + pushHint + "\n"
		}
		if out != want || (code != 0) != (want != "") {
			t.Errorf("%s: exit %d, stderr\n%swant\n%s", c.name, code, out, want)
		}
	}

	if code, _ := push("one two\n"); code != 1 {
		t.Errorf("malformed input: exit %d, want 1", code)
	}
	if err := os.Remove(filepath.Join(r.dir, filepath.FromSlash(termsRel))); err != nil {
		t.Fatal(err)
	}
	if code, out := push(line(oid["clean"], "refs/heads/clean", zero)); code != 1 || !strings.Contains(out, "terms file") {
		t.Errorf("no terms file: exit %d, %q; want a refusal that names it", code, out)
	}
	if code, out := push(fmt.Sprintf("(delete) %s refs/heads/b %s\n", zero, oid["main"])); code != 0 || out != "" {
		t.Errorf("deletion: exit %d, %q; want it through", code, out)
	}
}

// TestPrePushEndToEnd pushes to a bare repo through the installed hook.
func TestPrePushEndToEnd(t *testing.T) {
	r := newRepo(t, testTerms)
	r.write("a.txt", "fine\n")
	r.commitAll("start")
	bare := t.TempDir()
	r.git("init", "-q", "--bare", bare)
	r.git("remote", "add", "origin", bare)
	var so, se bytes.Buffer
	if code := runInstall(r.dir, &so, &se); code != 0 {
		t.Fatalf("install: exit %d, %s", code, se.String())
	}
	r.git("push", "-q", "origin", "main")
	good := strings.TrimSpace(r.git("rev-parse", "main"))
	r.write("b.txt", "about zork\n")
	r.commitAll("second") // --no-verify: a commit that skipped the commit hooks, as the todo tool's do
	_, err := git(r.dir, "push", "-q", "origin", "main")
	if err == nil || !strings.Contains(err.Error(), "leakcheck: push refused") || strings.Contains(err.Error(), "zork") {
		t.Fatalf("leaky push: %v; want a refusal without the value", err)
	}
	if got := strings.Fields(r.git("ls-remote", bare, "refs/heads/main"))[0]; got != good {
		t.Fatalf("remote main %s, want %s", got, good)
	}
	r.git("push", "-q", "origin", ":main") // a deletion
}
