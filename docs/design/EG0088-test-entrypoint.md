# EG0088 design: egw: one test entrypoint that writes a report the CentrumDowodzenia hub can read

Workspace names are placeholders (EG0038): `acme` maps to the real workspace in the gitignored `.ai/LOCAL.md`.

## Decisions in brief

- Report format junit at `.test-results/junit.xml`; the hub's `report_file` reads junit/trx only today (D1).
- Entrypoint: `go run ./cmd/tools/gotest2junit <go test args>`, a stdlib-only Go tool in this repo that runs `go test -json <args>` and converts the stream; AGENTS.md names `go run ./cmd/tools/gotest2junit ./...` (D2).
- Args pass through verbatim, the tool has no flags of its own; exit status is go test's (`go run` turns any non-zero into 1, go test itself only uses 0/1 here) (D3).
- Report location: the directory holding `go.mod` found by walking up from cwd, `/.test-results/` git-ignored; written to a temp file then renamed, overwritten every run (D4).
- One `testcase` per leaf test (`classname`=package, `name`=full test path); a parent with subtests appears only when it failed and none of its subtests did; repeats (`-count=N`) are one testcase per run (D5).
- Package failure without a failed test (build failure, TestMain exit, timeout) becomes one synthetic failed testcase `[build failed]` / `[package failed]` carrying that output (D6).
- Root `testsuites`, one `testsuite` per package with tests; failure text is the test's output, invalid XML chars dropped, capped at 64 KiB tail per testcase so the file stays far under 16 MB (D7).
- Console: package summary lines, build output and failed tests' output (all output with `-v`), like plain `go test` (D8).
- Tests: unit tests over recorded `go test -json` files in `testdata/`, an integration test that builds the tool and runs it on a fixture module in `testdata/fixture` with `GOPROXY=off`, and a Go copy of the hub counting rules (D9).
- AGENTS.md: new `## Running the tests` section right after `## Testing an operation` (D10).

## Acceptance

Restated from the todo (`todo show EG0088`): (1) AGENTS.md names exactly one test entrypoint with its exact command line; running it from the repo root runs the Go tests, passing `-run`, `-short` and package patterns through to `go test`; exit status is go test's (0 green, non-zero on a failing test). (2) A full run writes `.test-results/junit.xml`, root `testsuite`/`testsuites`, one `testcase` per leaf test (subtests by full path), count > 0, under 16 MB. (3) A `-run <one test>` run rewrites the same file with only the matching tests (count > 0 and smaller than the full run's). (4) Failing test = `testcase` with `failure`, skipped = `testcase` with `skipped`; `t.Parallel` tests each one testcase with the right status; a warm-cache rerun gives the same count, no duplicates; proven by the tool's own tests over recorded `go test -json` events. (5) A build failure still writes a valid report and exits non-zero. (6) The hub's `parse_junit` on the produced file returns total = testcase count and failed 0 on a green run, and an in-repo test asserts the hub's counting rules. (7) `.test-results/` is git-ignored (`git check-ignore -q .test-results/junit.xml` exits 0) and a run leaves `git status --short` unchanged. (8) `go test ./...` still passes with no existing test modified; only go, python, powershell are used, no `go install`, download or network at run time.

## Anchors

- `go.mod`: module `github.com/external_gateway`, `go 1.26.0`; the tool's package is `github.com/external_gateway/cmd/tools/gotest2junit`.
- `cmd/tools/acme-check/main.go`: the existing one-file `package main` tool under `cmd/tools/`, the layout the new tool follows.
- `.gitignore`: the `# Runtime artifacts` block, where `/.test-results/` is added.
- `AGENTS.md`: the `## Testing an operation` section, after which `## Running the tests` is added.
- `C:/dev/apps/centrum-dowodzenia/centrum/testruns.py` `parse_junit` and `MAX_REPORT_BYTES`: the hub contract (other repo, read only).

## Decisions

### D1. The report format is junit
The hub's `report_file` accepts `junit` or `trx` only; gotest-json import would need a hub change (out of scope, root-store todo). junit is the format every runner and the hub agree on.

### D2. The entrypoint is an in-repo Go tool run with `go run`
`cmd/tools/gotest2junit` (files `main.go`: arg handling, exec, exit; `convert.go`: event stream to report model; `junit.go`: XML writing). Stdlib only, so `go run` builds it from the module cache-free tree offline. Rejected: a PowerShell script plus Python converter (two languages, PowerShell 5.1/7 differences, harder to test with `go test`); `gotestsum`/`go-junit-report` (not installed, would need `go install` and network). AGENTS.md names the one command `go run ./cmd/tools/gotest2junit ./...`; a subset run appends its flags before the pattern, e.g. `go run ./cmd/tools/gotest2junit -run TestX ./internal/server/...`.

### D3. Arguments and exit status
`os.Args[1:]` are appended verbatim after `go test -json`; the tool defines no flags, so `-run`, `-short`, `-count`, `-v` and package patterns all reach go test. go test's stderr is passed through. The tool exits with go test's exit code; if go test cannot be started it writes a report with one synthetic failed testcase and exits 1. Through `go run` a non-zero code becomes 1 with an `exit status N` line on stderr; go test returns 1 for failing tests and build failures, so the visible status matches.

### D4. Where the report goes and how it is written
The tool walks up from the working directory to the first directory with `go.mod` (the repo root when run as documented) and writes `<root>/.test-results/junit.xml`, creating the directory. It writes `junit.xml.tmp` in the same directory and renames it over `junit.xml`, so the hub (which imports on mtime/size change) never reads a half-written file. Every run, full or subset, overwrites the one file; the hub classifies a smaller run as a subset itself. `.gitignore` gets `/.test-results/` under `# Runtime artifacts`.

### D5. Which tests become testcases
Events are keyed by (package, test name). A `pass`/`fail`/`skip` event with a `Test` closes a run of that test and records a result with its buffered output; events of parallel tests interleave but each carries its own `Test`, so attribution is by key, never by order. After the package ends, a result whose name has subtests (another result starts with `name + "/"`) is dropped unless it failed and none of its subtests failed, so a failure in the parent body after its subtests is not lost. `-count=N` gives N results for a test (each a real run). A warm-cache run replays the same per-test events once, so it yields the same testcases; the `(cached)` marker is only in a package output line, which is console text, not a testcase.

### D6. Package failures with no failed test
A package `fail` event (a build failure carries `FailedBuild`) with no failed result in that package adds one failed testcase: name `[build failed]` with the `build-output` lines whose `ImportPath` equals `FailedBuild`, else `[package failed]` with the package-level output (TestMain exit, panic outside a test, timeout). Package `skip` (`[no test files]`) adds nothing. Lines on stdout that are not JSON are copied to stderr and otherwise ignored.

### D7. XML shape and size
`<?xml version="1.0" encoding="UTF-8"?>` then `<testsuites tests failures skipped time>` with one `<testsuite name=package tests failures skipped time>` per package that has results, each `<testcase classname=package name=test time=seconds>`, with a `<failure message="Failed">output</failure>` or `<skipped message="Skipped">output</skipped>` child. Written with `encoding/xml` escaping; runes XML 1.0 forbids (control chars except tab, LF, CR; U+FFFE/FFFF; invalid UTF-8) are dropped. Each testcase's text keeps only its last 64 KiB. The hub counts every `testcase` anywhere in the tree, a `failure`/`error` child as failed and `skipped` as skipped, so this shape counts exactly.

### D8. Console output
Without `-v`: package-level output lines (`ok`, `FAIL`, `?`), build output, and a failed test's buffered output when it fails, which is what plain `go test` shows. With `-v` (an argument exactly `-v`, `-v=true`, `-test.v` or `-test.v=true`): every output line as it arrives. A final line names the report path and its counts.

### D9. How it is tested
Unit tests over recorded `go test -json` files in `cmd/tools/gotest2junit/testdata/*.jsonl`, recorded from the fixture module: pass, fail, skip, subtests, `t.Parallel` interleaving, a warm-cache rerun, a build failure, and a parent failing after passing subtests. An integration test builds the tool into `t.TempDir()`, copies `testdata/fixture` (its own `go.mod`, packages `green`, `mixed`, `broken`; `testdata` is skipped by `./...`, so no recursion into the repo suite) to a temp dir and runs the binary there with `GOPROXY=off` and `GOFLAGS=-mod=mod`. A Go copy of the hub counting rules (`hubCounts`: root `testsuite`/`testsuites`, every `testcase` anywhere, `failure`/`error` failed, `skipped` skipped) checks every produced file. The real repo full run, the hub probe and `git check-ignore` are delivery checks recorded in the move notes.

### D10. AGENTS.md
A new `## Running the tests` section after `## Testing an operation`: the one command, a subset example, that it writes `.test-results/junit.xml` for the CentrumDowodzenia hub, and that plain `go test` writes no report.

## Test plan

All in `cmd/tools/gotest2junit`.
- Acceptance 1: `TestRun_PassesArgsAndExitStatus` (integration: `-run`, `-short` and a package pattern reach go test, exit 0 on `./green/...`, non-zero on `./mixed/...`) and `TestAgentsMDNamesEntrypoint` (AGENTS.md contains the command exactly once and no other `go test` entrypoint).
- Acceptance 2: `TestRun_FullRunWritesReport` (fixture `./green/... ./mixed/...`: file at `.test-results/junit.xml`, root `testsuites`, one testcase per leaf test with full subtest paths, count > 0, size < 16 MB); delivery check: the repo full run.
- Acceptance 3: `TestRun_SubsetRewritesReport` (`-run TestOne ./green/...` after a full run: same path, count > 0 and below the full run's).
- Acceptance 4: `TestConvert_FailSkip`, `TestConvert_ParallelInterleaved`, `TestConvert_CachedRerunSameCases`, `TestConvert_ParentFailsAfterSubtests` over the recorded files.
- Acceptance 5: `TestConvert_BuildFailure` (recorded) and `TestRun_BuildFailureWritesValidReport` (integration on `./broken`: well-formed XML, root `testsuites`, one `[build failed]` failure, non-zero exit).
- Acceptance 6: `TestHubCounts_Rules` (hand-written XML cases for each rule) and every report test asserts `hubCounts` equals the expected counts; delivery check: the hub `parse_junit` probe on the repo full run.
- Acceptance 7: `TestGitIgnoresReportDir` (`git check-ignore -q .test-results/junit.xml` from the repo, skipped when git is absent); delivery check: `git status --short` before and after a run.
- Acceptance 8: `TestToolImportsStdlibOnly` (every import in the tool's non-test files has no dot in its first path element) and the integration tests run with `GOPROXY=off`; delivery check: `go test ./...` green and `git diff --stat master` lists no existing `_test.go`.
- Edge: `TestXMLDropsInvalidChars`, `TestOutputCappedAt64KiB`, `TestFindModuleRoot`.

## Not changed

- CentrumDowodzenia (hub): adding `report_file` to the egw suite in `centrum-dowodzenia/tools.json`, and any gotest-json support there (root-store todo).
- Every existing Go test and all production code.
- Plain `go test` keeps working and still writes no report.
