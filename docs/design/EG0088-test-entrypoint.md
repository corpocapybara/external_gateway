# EG0088 design: egw: one test entrypoint that writes a report the CentrumDowodzenia hub can read

Workspace names are placeholders (EG0038): `acme` maps to the real workspace in the gitignored `.ai/LOCAL.md`.

## Decisions in brief

- Report format junit at `.test-results/junit.xml`; the hub's `report_file` reads junit/trx only today (D1).
- Entrypoint: `go run ./cmd/tools/gotest2junit <go test args>`, a stdlib-only Go tool here that runs `go test -json <args>` and converts the stream; AGENTS.md names `go run ./cmd/tools/gotest2junit ./...` (D2).
- Args pass through verbatim, no flags of its own; exit status is go test's (`go run` shows any non-zero as 1; go test uses 1 for failures, 2 for usage errors); a failed report write exits non-zero (D3).
- Report at `<go.mod dir>/.test-results/junit.xml`, `/.test-results/` git-ignored; temp file then rename with retries, direct write as fallback; overwritten every run (D4).
- Events read with `bufio.Reader` (no line limit); one `testcase` per leaf test instance; a parent instance appears only when it failed and none of its subtests did; started tests with no end event (panic, timeout, TestMain exit) become failed testcases (D5).
- A failed package with no failed testcase gets one synthetic failed testcase `[build failed]` / `[package failed]` (D6).
- Root `testsuites`, one `testsuite` per package; text and attributes sanitised for XML; per-testcase text capped at 64 KiB tail while reading and shrunk until the escaped file is at most 12 MiB (D7).
- Console like plain `go test` (summaries, build output, failed tests' output; all output with `-v`, detected before `-args`) (D8).
- Tests: recorded `go test -json` files; integration on `testdata/fixture` with `GOPROXY=off`, `GOTOOLCHAIN=local`, slow tier (skipped under `-short`); a Go copy of the hub counting rules (D9).
- Docs: AGENTS.md `## Running the tests` after `## Testing an operation`; `.ai/DEVELOPMENT.md` "Running tests" commands go through the entrypoint (D10).

## Acceptance

Restated from the todo (`todo show EG0088`): (1) AGENTS.md names exactly one test entrypoint with its exact command line; running it from the repo root runs the Go tests, passing `-run`, `-short` and package patterns through to `go test`; exit status is go test's (0 green, non-zero on a failing test). (2) A full run writes `.test-results/junit.xml`, root `testsuite`/`testsuites`, one `testcase` per leaf test (subtests by full path), count > 0, under 16 MB. (3) A `-run <one test>` run rewrites the same file with only the matching tests (count > 0 and smaller than the full run's). (4) Failing test = `testcase` with `failure`, skipped = `testcase` with `skipped`; `t.Parallel` tests each one testcase with the right status; a warm-cache rerun gives the same count, no duplicates; proven by the tool's own tests over recorded `go test -json` events. (5) A build failure still writes a valid report and exits non-zero. (6) The hub's `parse_junit` on the produced file returns total = testcase count and failed 0 on a green run, and an in-repo test asserts the hub's counting rules. (7) `.test-results/` is git-ignored (`git check-ignore -q .test-results/junit.xml` exits 0) and a run leaves `git status --short` unchanged. (8) `go test ./...` still passes with no existing test modified; only go, python, powershell are used, no `go install`, download or network at run time.

## Anchors

- `go.mod`: module `github.com/external_gateway`, `go 1.26.0`; the tool's package is `github.com/external_gateway/cmd/tools/gotest2junit`.
- `cmd/tools/leakcheck`: the existing multi-file tool with tests and a README the new tool follows; its `skipSlow` helper in `leakcheck_test.go` is the slow-tier pattern copied.
- `.gitignore`: the `# Runtime artifacts` block, where `/.test-results/` is added.
- `AGENTS.md`: the `## Testing an operation` section, after which `## Running the tests` is added.
- `.ai/DEVELOPMENT.md`: the `## Running tests` section ("Affected subset", "Speed tiers").
- `C:/dev/apps/centrum-dowodzenia/centrum/testruns.py` `parse_junit` and `MAX_REPORT_BYTES`: the hub contract (other repo, read only).

## Decisions

### D1. The report format is junit
The hub's `report_file` accepts `junit` or `trx` only; gotest-json import would need a hub change (out of scope, root-store todo).

### D2. The entrypoint is an in-repo Go tool run with `go run`
`cmd/tools/gotest2junit`: `main.go` (args, exec, exit), `convert.go` (event stream to report model), `junit.go` (XML writing), `README.md`. Stdlib only, so `go run` builds it offline. Rejected: a PowerShell script plus Python converter (two languages, 5.1/7 differences, not testable by `go test`); `gotestsum`/`go-junit-report` (not installed; need `go install` and network). AGENTS.md names `go run ./cmd/tools/gotest2junit ./...`; a subset run puts its flags before the pattern, e.g. `go run ./cmd/tools/gotest2junit -run TestX ./internal/server/...`.

### D3. Arguments and exit status
`os.Args[1:]` are appended verbatim after `go test -json`; the tool defines no flags, so `-run`, `-short`, `-count`, `-v` and package patterns reach go test. go test's stderr passes through. The tool exits with go test's exit code. If go test cannot be started it writes a report with one synthetic failed testcase `[go test did not start]` and exits 1. If the report cannot be written it prints the error to stderr and exits with go test's code, or 1 when that was 0. Through `go run` a non-zero code shows as 1 plus an `exit status N` line on stderr; go test returns 1 for failing tests and build failures, so the status matches.

### D4. Where the report goes and how it is written
The tool walks up from the working directory to the first directory with `go.mod` (the repo root when run as documented) and writes `<root>/.test-results/junit.xml`, creating the directory. It writes `junit.xml.tmp` there and renames it over `junit.xml`, so the hub (which imports on mtime/size change) never reads a half-written file. On Windows a rename fails while a reader has the target open, so it retries 10 times 100 ms apart, then writes `junit.xml` directly and removes the temp file. Every run, full or subset, overwrites the one file; the hub classifies a smaller run as a subset itself. `.gitignore` gets `/.test-results/` under `# Runtime artifacts`.

### D5. Reading events and choosing testcases
Stdout is read with `bufio.Reader.ReadBytes('\n')`, so one huge line never ends the stream; each line is decoded as one JSON event. A `run` event opens an instance of (package, test); its parent instance is the open instance of the name up to the last `/`, which is marked as having subtests (and having a failed subtest when that child fails). Output events append to the open instance of their test, kept to the last 64 KiB while reading. `pass`/`fail`/`skip` closes the instance into a result. When the package ends (its package-level `pass`/`fail`/`skip`, or end of stream), every still-open instance becomes a failed result with its output plus `(test did not finish: panic, timeout or exit)`. A result with subtests is dropped unless it failed and none of its subtests failed, decided per instance, so `-count=N` (N instances) is handled run by run and a parent failing after passing subtests is kept. Parallel tests interleave but every event names its test, so attribution is by key, never by order. A warm-cache run replays the per-test events once, so it yields the same testcases; `(cached)` appears only in package output.

### D6. Package failures with no failed testcase
A package `fail` event with no failed result in that package adds one failed testcase: `[build failed]` with the `build-output` lines whose `ImportPath` equals the event's `FailedBuild`, else `[package failed]` with the package-level output (TestMain exit, a panic outside any test). Package `skip` (`[no test files]`) adds nothing. Lines on stdout that are not JSON are copied to stderr and otherwise ignored.

### D7. XML shape and size
`<?xml version="1.0" encoding="UTF-8"?>`, then `<testsuites tests failures skipped time>` with one `<testsuite name tests failures skipped time>` per package that has results, each `<testcase classname=package name=test time=seconds>` with a `<failure message="Failed">` or `<skipped message="Skipped">` child holding the output. Written with `encoding/xml` escaping; in text and attribute values, runes XML 1.0 forbids (controls other than tab, LF, CR; U+FFFE/FFFF; invalid UTF-8, including a rune cut by truncation) are dropped. Text budget: each testcase keeps its last min(64 KiB, 8 MiB / testcases with text) bytes; since escaping can grow text up to 5x (a newline is written `&#xA;`), the share is then halved until the rendered file is at most 12 MiB (with no text left, names alone remain), so the file stays under the hub's 16 MiB `MAX_REPORT_BYTES` (code review round 1). A parent with subtests is also kept when it failed with output of its own (a `t.Error` in its body), and its parent is the nearest open name prefix, since `t.Run("a/b")` yields `TestX/a/b` with no `TestX/a`. The hub counts every `testcase` anywhere, a `failure`/`error` child as failed and `skipped` as skipped, so this shape counts exactly.

### D8. Console output
Without `-v`: package-level output lines (`ok`, `FAIL`, `?`), build output, and a failed test's buffered output when it fails, as plain `go test` shows. With `-v` (an argument exactly `-v`, `-v=true`, `-test.v` or `-test.v=true`, looked for only before an `-args` argument): every output line as it arrives. A final line names the report path and its counts.

### D9. How it is tested
Unit tests over recorded `go test -json` files in `cmd/tools/gotest2junit/testdata/*.jsonl`, recorded from the fixture: pass, fail, skip, subtests, `t.Parallel` interleaving, a warm-cache rerun, a build failure, a parent failing after passing subtests, a panic, a `-timeout`, a failure plus a panic in one package, `-count=2`, non-JSON lines and a 1 MB output line. Integration tests (slow tier: `skipSlow` under `-short`, not parallel) build the tool once (`sync.Once`) into a temp dir, copy `testdata/fixture` (own `go.mod`, `go 1.26`; packages `green`, `mixed`, `broken`; `testdata` is skipped by `./...`, so no recursion into the repo suite) to a temp dir and run the binary there with `GOPROXY=off`, `GOTOOLCHAIN=local`, `GOFLAGS=` and the inherited `GOCACHE`; temp dirs are removed with retries since Windows holds exiting test binaries briefly. `hubCounts`, a Go copy of the hub rules (root `testsuite`/`testsuites`, every `testcase` anywhere, `failure`/`error` failed, else `skipped` skipped), checks every produced file. The real repo full run, the hub probe and `git status` are delivery checks recorded in the move notes.

### D10. Docs
AGENTS.md gets `## Running the tests` after `## Testing an operation`: the one command in a fenced block, a subset example in prose, that it writes `.test-results/junit.xml` for the CentrumDowodzenia hub, and that plain `go test` writes no report. `.ai/DEVELOPMENT.md` "Running tests": the affected-subset and fast-tier commands run through the entrypoint (`go run ./cmd/tools/gotest2junit -count=1 (go list …)`, `go run ./cmd/tools/gotest2junit -short ./...`). The tool's `README.md` describes the mapping rules.

## Test plan

All in `cmd/tools/gotest2junit`.
- Acceptance 1: `TestRun_PassesArgsAndExitStatus` (integration: `./green/...` exits 0, `./mixed/...` non-zero; `-run TestOne` changes the testcase set; `-short` turns the fixture's `TestSlow` from passed into skipped; a pattern limits the packages in the report) and `TestAgentsMDNamesEntrypoint` (`go run ./cmd/tools/gotest2junit ./...` appears exactly once in AGENTS.md and no line in a fenced block there starts with `go test`). Delivery check: the run from the repo root.
- Acceptance 2: `TestRun_FullRunWritesReport` (fixture `./green/... ./mixed/...`: `.test-results/junit.xml` at the module root, root `testsuites`, one testcase per leaf test with full subtest paths, count > 0, size < 16 MiB). Delivery check: the repo full run.
- Acceptance 3: `TestRun_SubsetRewritesReport` (`-run TestOne ./green/...` after a full run: same path, count > 0 and below the full run's) and `TestRun_NoMatchWritesEmptyReport` (`-run NoSuchTest`: valid XML, 0 testcases, exit 0).
- Acceptance 4: `TestConvert_FailSkip`, `TestConvert_ParallelInterleaved`, `TestConvert_CachedRerunSameCases`, `TestConvert_ParentFailsAfterSubtests`, `TestConvert_CountTwo`, `TestConvert_PanicAndTimeout` (recorded), plus `TestRun_WarmCacheSameCount` (integration: `./green/...` twice without `-count=1`, equal counts, no duplicate names).
- Acceptance 5: `TestConvert_BuildFailure` (recorded) and `TestRun_BuildFailureWritesValidReport` (integration on `./green/... ./broken`: well-formed XML, root `testsuites`, green results kept plus one `[build failed]` failure, non-zero exit).
- Acceptance 6: `TestHubCounts_Rules` (hand-written XML per rule) and every report test asserts `hubCounts`. Delivery check: the hub `parse_junit` probe on the repo full run.
- Acceptance 7: `TestGitIgnoresReportDir` (`git -C <module root> check-ignore -q .test-results/junit.xml`; fails, not skips, when git is missing and `.git` exists). Delivery check: `git status --short` before and after a run.
- Acceptance 8: `TestToolImportsStdlibOnly` (`go/parser` on the tool's non-test files: no import whose first path element has a dot; the module's own packages are not used either) and the integration tests run with `GOPROXY=off`. Delivery check: `go test ./...` green and `git diff --stat master...` lists no existing `_test.go`.
- Edge: `TestReader_LongLineAndNonJSON`, `TestXMLSanitisesTextAndAttrs`, `TestTextBudgetManyFailures` (5,000 failing cases with 64 KiB output stay under 16 MiB), `TestWriteReport_RenameWhileOpen` (target held open: the report is still written), `TestVerboseStopsAtArgs`, `TestFindModuleRoot`.

## Not changed

- CentrumDowodzenia (hub): adding `report_file` to the egw suite in `centrum-dowodzenia/tools.json`, and any gotest-json support there (root-store todo).
- Every existing Go test and all production code.
- Plain `go test` keeps working and still writes no report.
