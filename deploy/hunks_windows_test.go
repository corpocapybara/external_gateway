package deploy

// Tests for the hunk check of deploy\update.ps1 (EG0123): a config or operations hunk that nobody
// claimed stops the deploy.

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// psQuote returns s as a single-quoted PowerShell string.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// pendingIDs compares two texts with Get-EgwPendingHunks and returns the hunks' ids and the output.
// installed "-" means no installed file. setup runs first; more is appended to the call.
func pendingIDs(t *testing.T, installed, staged, setup, more string) (ids []string, out string, err error) {
	t.Helper()
	dir := t.TempDir()
	old, new := filepath.Join(dir, "old.yaml"), filepath.Join(dir, "new.yaml")
	if installed != "-" {
		write(t, old, installed)
	}
	write(t, new, staged)
	out, err = runPS(t, setup+`
foreach ($h in Get-EgwPendingHunks -Name 'w/operations.yaml' -Installed `+psQuote(old)+` -Staged `+psQuote(new)+` `+more+`) {
    'ID=' + $h.Id; 'B64=' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($h.Text)) }
'EXIT=' + $LASTEXITCODE`)
	return outputLines(out, "ID="), out, err
}

func TestPendingHunks(t *testing.T) {
	t.Parallel()
	const base = "a: 1\nb: 2\nc: 3\nd: 4\n"
	mustIDs := func(t *testing.T, installed, staged, setup string, want int) []string {
		t.Helper()
		ids, out, err := pendingIDs(t, installed, staged, setup, "")
		if err != nil || len(ids) != want {
			t.Fatalf("got %d hunks and error %v, want %d\n%s", len(ids), err, want, out)
		}
		if got := outputLines(out, "EXIT="); want > 0 && (len(got) != 1 || got[0] != "0") {
			t.Errorf("$LASTEXITCODE %q left behind, want 0", got)
		}
		for i, id := range ids {
			if !regexp.MustCompile(`^h[0-9a-f]{8}$`).MatchString(id) || slices.Contains(ids[:i], id) {
				t.Errorf("ids %q, want distinct h + 8 hex digits", ids)
			}
		}
		return ids
	}
	for _, c := range []struct {
		name, installed, staged string
		want                    int
	}{
		{"equal", base, base, 0},
		{"only line ends, trailing blanks, BOM and blank lines at the end differ", "\uFEFFa: 1\r\nb: 2 \t\r\nc: 3\r\nd: 4\r\n\r\n", "a: 1\nb: 2\nc: 3 \nd: 4", 0},
		{"changed value", base, "a: 1\nb: 9\nc: 3\nd: 4\n", 1},
		{"removed line", base, "a: 1\nc: 3\nd: 4\n", 1},
		{"changed indentation", base, "a: 1\n  b: 2\nc: 3\nd: 4\n", 1},
		{"NUL byte", base, base + "e: \x00\n", 1},
		{"a lone CR ends a line", "# off b: 2\n", "# off\rb: 2\n", 1},
		{"other byte that is not UTF-8", "a: \xb9\n", "a: \x9c\n", 1},
		{"other byte that is not UTF-8, after a BOM", "\uFEFFa: \xb9\n", "\uFEFFa: \x9c\n", 1},
		{"byte that is not UTF-8 against its replacement character", "a: 1\nb: \xb9\n", "a: 1\nb: \uFFFD\n", 2},
		{"byte that is not UTF-8 against its Latin-1 character", "a: \xb9\n", "a: \u00b9\n", 1},
		{"no installed file", "-", base, 1},
		{"two equal hunks", base, "a: 1\nx: 1\nb: 2\nx: 1\nc: 3\nd: 4\n", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			mustIDs(t, c.installed, c.staged, "", c.want)
		})
	}

	t.Run("id follows the hunk", func(t *testing.T) {
		t.Parallel()
		own := mustIDs(t, base, "a: 1\nb: 2\nc: 3\nown: 1\nd: 4\n", "", 1)[0]
		if got := mustIDs(t, base, "top: 1\na: 1\nb: 2\nc: 3\nown: 1\nd: 4\n", "", 2); got[1] != own {
			t.Errorf("an unrelated hunk above changed the id: %q, want %s second", got, own)
		}
		if got := mustIDs(t, base, "a: 1\nb: 2\nc: 3\nown: 2\nd: 4\n", "", 1)[0]; got == own {
			t.Error("the id did not change with the hunk's text")
		}
		if got := mustIDs(t, base, "a: 1\nb: 2\nc: 3\nown: 1\nforeign: 1\nd: 4\n", "", 1)[0]; got == own {
			t.Error("the id did not change when a neighbour fused with the hunk")
		}
	})

	t.Run("user git config", func(t *testing.T) {
		t.Parallel()
		staged := "top: 1\n" + base + "x: 1\n"
		cfg := filepath.Join(t.TempDir(), "gitconfig")
		write(t, cfg, "[diff]\n\tnoprefix = true\n\tcontext = 9\n\tinterHunkContext = 9\n\texternal = false\n\talgorithm = patience\n[color]\n\tui = always\n[core]\n\tautocrlf = true\n\tsafecrlf = true\n")
		plain := mustIDs(t, base, staged, "", 2)
		if got := mustIDs(t, base, staged, "$env:GIT_CONFIG_GLOBAL = "+psQuote(cfg), 2); !slices.Equal(got, plain) {
			t.Errorf("ids %q under a user config, want %q", got, plain)
		}
		if got := mustIDs(t, base, staged, "$env:GIT_DIFF_OPTS = '--unified=9'", 2); !slices.Equal(got, plain) {
			t.Errorf("ids %q under GIT_DIFF_OPTS, want %q", got, plain)
		}
	})

	// A workspace typed in other letter case names the same file, so it gives the same id.
	t.Run("letter case of the name", func(t *testing.T) {
		t.Parallel()
		staged := filepath.Join(t.TempDir(), "new")
		write(t, staged, base)
		out, err := runPS(t, `foreach ($n in 'acme/config.yaml', 'Acme/Config.YAML') { 'ID=' + (Get-EgwPendingHunks -Name $n -Installed no-such-file -Staged `+psQuote(staged)+`).Id }`)
		if got := outputLines(out, "ID="); err != nil || len(got) != 2 || got[0] == "" || got[0] != got[1] {
			t.Errorf("ids %q and error %v, want the same id twice\n%s", got, err, out)
		}
	})

	t.Run("text is UTF-8", func(t *testing.T) {
		t.Parallel()
		_, out, err := pendingIDs(t, base, base+"e: zażółć\n", "", "")
		if got := outputLines(out, "B64="); err != nil || len(got) != 1 || got[0] != "K2U6IHphxbzDs8WCxIc=" { // "+e: zażółć"
			t.Errorf("text %q, error %v\n%s", got, err, out)
		}
	})

	for _, c := range []struct{ name, git, want string }{
		{"git missing", "no-such-git", "git not found, so w/operations.yaml cannot be compared"},
		{"git fails", "where.exe", "git diff failed on w/operations.yaml (exit "}, // where.exe refuses the arguments
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if _, out, err := pendingIDs(t, base, base+"e: 5\n", "", "-Git "+c.git); err == nil || !containsUnwrapped(out, c.want) {
				t.Errorf("error %v, want %q\n%s", err, c.want, out)
			}
		})
	}
}

func TestAssertHunks(t *testing.T) {
	t.Parallel()
	const none, two = "@()", "@($a, $b)"
	for _, c := range []struct{ name, pending, args, want string }{ // want "": accepted
		{"nothing pending", none, "", ""},
		{"nothing pending, empty claims", none, "-Claimed $null", ""},
		{"none claimed", two, "", "hunks not claimed: w/config.yaml h00000001, w/operations.yaml h00000002; nothing deployed"},
		{"one claimed", two, "-Claimed h00000002", "hunks not claimed: w/config.yaml h00000001; nothing deployed"},
		{"both claimed, two values", two, "-Claimed h00000001, h00000002", ""},
		{"both claimed, one string", two, "-Claimed 'h00000001, h00000002'", ""},
		{"unknown id", two, "-Claimed h00000001,h00000002,h00000003", "no pending hunk has the id h00000003; nothing deployed"},
		{"unknown id, nothing pending", none, "-Claimed h00000003", "no pending hunk has the id h00000003; nothing deployed"},
		{"all", two, "-All", ""},
		{"all with claims", two, "-All -Claimed h00000001", "-Hunks and -AllHunks exclude each other; nothing deployed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, err := runPS(t, `$a = [pscustomobject]@{ File = 'w/config.yaml'; Id = 'h00000001'; Lines = @('+text one'); Text = '+text one' }
$b = [pscustomobject]@{ File = 'w/operations.yaml'; Id = 'h00000002'; Lines = @('+text two'); Text = '+text two' }
try { Assert-EgwHunks -Pending `+c.pending+` `+c.args+`; 'RESULT=' } catch { 'RESULT=' + $_ }`)
			if got := outputLines(out, "RESULT="); err != nil || len(got) != 1 || got[0] != c.want {
				t.Errorf("got %q and error %v, want %q\n%s", got, err, c.want, out)
			}
			if printed := strings.Contains(out, "+text one"); printed != (strings.Contains(c.want, "h00000001,") || strings.Contains(c.want, "h00000001;") || c.args == "-All") {
				t.Errorf("text of the first hunk printed: %v\n%s", printed, out)
			}
		})
	}
}

// The line set-gitlab-token.ps1 appends is claimed only as a hunk of its own.
func TestSelectOwnHunk(t *testing.T) {
	t.Parallel()
	const base = "a: 1\nb: 2\n"
	for _, c := range []struct {
		name, staged string
		own          int // index of the hunk returned, -1: refused
	}{
		{"own line", base + "\nsha: x\n", 0},
		{"own line after another hunk", "top: 1\n" + base + "\nsha: x\n", 1},
		{"fused with a foreign line at the end", base + "foreign: 1\n\nsha: x\n", -1},
		{"fused with a removed line", "a: 1\n\nsha: x\n", -1},
		{"other letter case", base + "\nSHA: x\n", -1},
		{"nothing pending", base, -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			old, new := filepath.Join(dir, "old"), filepath.Join(dir, "new")
			write(t, old, base)
			write(t, new, c.staged)
			out, err := runPS(t, `$p = @(Get-EgwPendingHunks -Name w/config.yaml -Installed `+psQuote(old)+` -Staged `+psQuote(new)+`)
try { 'OWN=' + [array]::IndexOf(@($p | ForEach-Object { $_.Id }), (Select-EgwOwnHunk -Pending $p -Line 'sha: x')) } catch { 'OWN=refused' ; "$_" }`)
			want := "refused"
			if c.own >= 0 {
				want = string(rune('0' + c.own))
			}
			if got := outputLines(out, "OWN="); err != nil || len(got) != 1 || got[0] != want {
				t.Errorf("got %q and error %v, want %q\n%s", got, err, want, out)
			}
		})
	}
}

// printedHunks returns the ids update.ps1 printed, by file.
func printedHunks(out string) map[string]string {
	got := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^(\S+/\S+\.yaml) (h[0-9a-f]{8})\r?$`).FindAllStringSubmatch(out, -1) {
		got[m[1]] = m[2]
	}
	return got
}

// assertUntouched: no service was touched and every installed file is as before.
func assertUntouched(t *testing.T, r deployRun) {
	t.Helper()
	if len(r.calls) != 0 {
		t.Errorf("services touched: %q", r.calls)
	}
	if b, err := os.ReadFile(filepath.Join(r.install, "egw.exe")); string(b) != r.oldExe || (err != nil) != (r.oldExe == "") {
		t.Errorf("installed egw.exe replaced (%d bytes, %v)", len(b), err)
	}
	for _, ws := range []string{goodWS, testWS} {
		assertContent(t, filepath.Join(r.install, ws, "config.yaml"), "old config")
		assertContent(t, filepath.Join(r.install, ws, "operations.yaml"), "old ops")
	}
	if t.Failed() {
		t.Log(r.out)
	}
}

// listHunks runs update.ps1 -ListHunks and returns the four pending hunks' ids by file.
func listHunks(t *testing.T) map[string]string {
	t.Helper()
	r := runUpdateWith(t, updateSetup{args: "-ListHunks"})
	ids := printedHunks(r.out)
	if r.err != nil || len(ids) != 4 {
		t.Fatalf("-ListHunks: error %v, ids %v, want four\n%s", r.err, ids, r.out)
	}
	return ids
}

func TestUpdateListHunks(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	for _, args := range []string{"-ListHunks", "-ListHunks -AllHunks"} {
		t.Run(args, func(t *testing.T) {
			t.Parallel()
			r := runUpdateWith(t, updateSetup{args: args}) // no exe: the build stub would fail
			if got := outputLines(r.out, "CALLER="); r.err != nil || len(got) != 1 || got[0] != "0" {
				t.Errorf("error %v, the calling script saw %q, want 0", r.err, got)
			}
			if ids := printedHunks(r.out); len(ids) != 4 {
				t.Errorf("printed %v, want four hunks", ids)
			}
			if !strings.Contains(r.out, "  -old ops") || !strings.Contains(r.out, "  +operations:") {
				t.Error("the hunks' text is not printed")
			}
			if strings.Contains(r.out, "Building") {
				t.Error("egw.exe was built")
			}
			assertUntouched(t, r)
		})
	}
	t.Run("one file", func(t *testing.T) {
		t.Parallel()
		r := runUpdateWith(t, updateSetup{args: "-ListHunks -File " + testWS + "/operations.yaml"})
		if ids := printedHunks(r.out); r.err != nil || len(ids) != 1 || ids[testWS+"/operations.yaml"] == "" {
			t.Errorf("error %v, printed %v, want the one file's hunk", r.err, ids)
		}
		assertUntouched(t, r)
	})
}

// The incident of 2026-12-23: a hunk of another todo in the copied file went live unseen.
func TestUpdateRefusesUnclaimedHunk(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	exe, ids := fakeExe(t, 0), listHunks(t)
	claims := func(except string) string {
		var c []string
		for file, id := range ids {
			if file != except {
				c = append(c, id)
			}
		}
		return "-Hunks '" + strings.Join(c, ",") + "'"
	}
	for _, foreign := range []string{testWS + "/operations.yaml", goodWS + "/config.yaml"} {
		t.Run(strings.ReplaceAll(foreign, "/", " "), func(t *testing.T) {
			t.Parallel()
			r := runUpdateWith(t, updateSetup{exe: exe, args: claims(foreign)})
			if r.err == nil {
				t.Error("deploy succeeded")
			}
			if !containsUnwrapped(r.out, "hunks not claimed: "+foreign+" "+ids[foreign]+"; nothing deployed") {
				t.Error("the refusal does not name exactly the unclaimed hunk")
			}
			if got := printedHunks(r.out); len(got) != 1 || got[foreign] != ids[foreign] {
				t.Errorf("printed %v, want only the unclaimed hunk", got)
			}
			if text := map[bool]string{true: "  -old ops", false: "  -old config"}[strings.HasSuffix(foreign, "operations.yaml")]; !strings.Contains(r.out, text) {
				t.Errorf("the hunk's text %q is not printed", text)
			}
			assertUntouched(t, r)
		})
	}
	t.Run("all claimed", func(t *testing.T) {
		t.Parallel()
		r := runUpdateWith(t, updateSetup{exe: exe, args: claims("")})
		if r.err != nil {
			t.Fatalf("%v\n%s", r.err, r.out)
		}
		assertDeployDone(t, r)
		assertContent(t, filepath.Join(r.install, testWS, "operations.yaml"), testOps)
		assertContent(t, filepath.Join(r.install, goodWS, "config.yaml"), testConfig)
	})
}

func TestUpdateOneFile(t *testing.T) {
	skipSlow(t)
	t.Parallel()
	refuses, ids := fakeExe(t, 1), listHunks(t)
	// Called as: egw.exe --check-config --config <file> --ops <file>. It accepts only a pair of one new and
	// one installed file, the pair the gateway will start on.
	accepts := buildExe(t, `package main

import "os"

func main() {
	config, _ := os.ReadFile(os.Args[3])
	ops, _ := os.ReadFile(os.Args[5])
	if (string(config) == "old config") == (string(ops) == "old ops") {
		os.Exit(1)
	}
}
`)
	for _, typed := range []string{"operations.yaml", "config.yaml", "Config.YAML"} {
		t.Run(typed, func(t *testing.T) {
			t.Parallel()
			name := strings.ToLower(typed)
			r := runUpdateWith(t, updateSetup{installedExe: accepts, args: "-File " + testWS + "/" + typed + " -Hunks " + ids[testWS+"/"+name]})
			if r.err != nil {
				t.Fatalf("%v\n%s", r.err, r.out)
			}
			assertDeployDone(t, r)
			if got := strings.Join(r.calls, ","); got != "stop egw-"+testWS+",start egw-"+testWS {
				t.Errorf("service calls %q, want only egw-%s", got, testWS)
			}
			want := map[string]string{"config.yaml": "old config", "operations.yaml": "old ops"}
			for _, n := range []string{"config.yaml", "operations.yaml"} {
				assertContent(t, filepath.Join(r.install, goodWS, n), want[n])
			}
			want[name] = map[string]string{"config.yaml": testConfig, "operations.yaml": testOps}[name]
			for _, n := range []string{"config.yaml", "operations.yaml"} {
				assertContent(t, filepath.Join(r.install, testWS, n), want[n])
			}
			if b, err := os.ReadFile(filepath.Join(r.install, "egw.exe")); err != nil || string(b) != r.oldExe {
				t.Errorf("installed egw.exe replaced (%d bytes, %v)", len(b), err)
			}
		})
	}
	ops := testWS + "/operations.yaml"
	for _, c := range []struct{ name, exe, args, want string }{
		{"unclaimed", accepts, "-File " + ops, "hunks not claimed: " + ops + " " + ids[ops] + "; nothing deployed"},
		{"refused by the installed exe", refuses, "-File " + ops + " -AllHunks", "config check failed for " + testWS + "; nothing deployed"},
		{"unknown workspace", accepts, "-File nope/operations.yaml -AllHunks", "-File names the workspace 'nope'"},
		{"unknown file name", accepts, "-File " + testWS + "/roles.yaml -AllHunks", "want <workspace>/config.yaml or <workspace>/operations.yaml"},
		{"no installed exe", "none", "-File " + ops + " -AllHunks", "-File deploys onto the installed egw.exe, and"},
		{"empty -File", accepts, "-File '' -AllHunks", "-File is ''"},
		{"misspelled parameter", accepts, "-Files " + ops + " -AllHunks", "Files"},
		{"stray argument", accepts, "-AllHunks " + ops, "positional parameter"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := runUpdateWith(t, updateSetup{installedExe: c.exe, args: c.args})
			if r.err == nil || !containsUnwrapped(r.out, c.want) {
				t.Errorf("error %v, want %q", r.err, c.want)
			}
			assertUntouched(t, r)
		})
	}
}

// Both scripts that call update.ps1 need administrator rights and prompt, so their use of the claims is
// read from the parsed script.
func TestCallersPassClaims(t *testing.T) {
	t.Parallel()
	out, err := runPS(t, `function Read-Script($p) { [System.Management.Automation.Language.Parser]::ParseFile((Resolve-Path $p).Path, [ref]$null, [ref]$null) }
function Find-Calls($ast, $match) { $ast.FindAll({ param($n) $n -is [System.Management.Automation.Language.CommandAst] -or $n -is [System.Management.Automation.Language.InvokeMemberExpressionAst] }, $true) | Where-Object { $_.Extent.Text -match $match } }
$token = Read-Script 'set-gitlab-token.ps1'
$at = @{}
foreach ($k in @{ assert = '^Assert-EgwHunks '; write = '^\[IO\.File\]::(Write|Append)AllText'; own = '^Select-EgwOwnHunk '; deploy = "update\.ps1'\) " }.GetEnumerator()) { $at[$k.Key] = @(Find-Calls $token $k.Value)[0] }
'ORDER=' + (($at.GetEnumerator() | Where-Object { $_.Value } | Sort-Object { $_.Value.Extent.StartOffset } | ForEach-Object { $_.Key }) -join ',')
'ASSERT=' + $at.assert.Extent.Text
'DEPLOY=' + $at.deploy.Extent.Text
$own = $at.own; while ($own -and $own -isnot [System.Management.Automation.Language.AssignmentStatementAst]) { $own = $own.Parent }
'OWN=' + $own.Extent.Text
$token.FindAll({ param($n) $n -is [System.Management.Automation.Language.AssignmentStatementAst] }, $true) | ForEach-Object {
    $v = $_.Left.Extent.Text; if ($v -eq '$line' -or $v -eq '$pending' -or ($v -eq '$config' -and $_.Right.Extent.Text -match 'TrimEnd')) { 'SET' + $v + '=' + $_.Right.Extent.Text } }
$slack = Read-Script '..\tools\slack-provision\Provision-Slack.ps1'
'SLACKPARAM=' + @($slack.ParamBlock.Parameters | Where-Object { $_.Name.Extent.Text -eq '$Hunks' }).Count
'SLACK=' + (Find-Calls $slack "update\.ps1'\) ").Extent.Text
$slack.FindAll({ param($n) $n -is [System.Management.Automation.Language.IfStatementAst] -and $n.Clauses[0].Item1.Extent.Text -eq '$Hunks' }, $true) | ForEach-Object { 'RESTART=' + $_.Clauses[0].Item2.Extent.Text }`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for prefix, want := range map[string]string{
		"ORDER=":  "assert,write,own,deploy",
		"ASSERT=": `Assert-EgwHunks -Pending (& $pending)`,
		"OWN=":    `$own = Select-EgwOwnHunk -Line $line -Pending (& $pending)`,
		// The line claimed is the line written.
		"SET$line=":    "\"admin_token_sha256: `\"$sha`\"\"",
		"SET$config=":  "$config.TrimEnd() + \"`r`n`r`n$line`r`n\"",
		"SET$pending=": `{ Get-EgwPendingHunks -Name $configName -Installed $installed -Staged $ConfigFile }`,
		"SLACKPARAM=":  "1",
		"DEPLOY=":      `& (Join-Path $PSScriptRoot 'update.ps1') -InstallDir $InstallDir -File $configName -Hunks $own`,
		"SLACK=":       `& (Join-Path $Repo 'deploy\update.ps1') -GoExe $GoExe -Hunks $Hunks`,
		"RESTART=":     `{ $argList += @('-Hunks', ($Hunks -join ',')) }`,
	} {
		if got := outputLines(out, prefix); len(got) != 1 || strings.TrimSpace(got[0]) != want {
			t.Errorf("%s got %q, want %q", prefix, got, want)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
}
