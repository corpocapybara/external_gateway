# gotest2junit

egw's test entrypoint (EG0088; design `docs/design/EG0088-test-entrypoint.md`). It runs `go test -json` with the
arguments it is given, prints what plain `go test` would, exits with go test's status and writes the run as junit
to `.test-results/junit.xml` at the module root, where the CentrumDowodzenia hub imports it (the suite's
`report_file`). Standard library only: it builds and runs offline.

```powershell
go run ./cmd/tools/gotest2junit ./...                                   # full run
go run ./cmd/tools/gotest2junit -run TestX -short ./internal/server/... # a subset
```

The tool has no flags of its own: every argument goes to `go test`, so flags come before the package pattern.
Through `go run` any non-zero status shows as 1 (plus an `exit status N` line); go test itself uses 1 for failing
tests and build failures and 2 for a usage error such as a bad flag value.

## What lands in the report

- One `testsuite` per package, one `testcase` per leaf test (`classname` = package, `name` = full test path such
  as `TestX/sub`). A parent test with subtests is left out, unless it failed and none of its subtests did, or it
  failed with output of its own (a `t.Error` in its body).
- `-count=N` gives one testcase per run (N testcases of one name, each counted by the hub). A warm-cache run replays the same tests, so it gives the same testcases.
- A test that started but never ended (a timeout, a panic that kills the binary, `os.Exit` in TestMain) is failed.
- A failed package with no failed test gets one failed testcase `[build failed]` (with the build output) or
  `[package failed]` (with the package output); a run where go test failed without any failed test (a bad flag, no
  such package) gets `[go test failed]` with go test's stderr.
- Failed and skipped testcases carry their output (the framing `=== RUN` lines dropped), cut to its last 64 KiB, less when
  there are many (8 MiB of raw text in all), and halved again until the escaped file is at most 12 MiB, under the
  hub's 16 MiB limit; passed tests carry none.
- The file is written to a unique `junit.xml.*.tmp` and renamed over `junit.xml` (retried while the hub has it
  open, then written in place), so the hub never reads a half-written report.
- When no report can be written (no `go.mod` found, a write error) or the run is killed, the previous report stays;
  the non-zero exit says so. Turning `-json` off (`-json=false`) leaves nothing to convert: an empty report when the run passes, a single
  `[go test failed]` case when it fails.

## Tests

`go test ./cmd/tools/gotest2junit/`: unit tests over recorded `go test -json` streams in `testdata/*.jsonl`, and
(slow tier, skipped under `-short`) runs of the built tool on the fixture module `testdata/fixture`, offline.
Re-record a stream from `testdata/fixture` with `go test -json -count=1 ./<pkg> > ../<name>.jsonl` when the
fixture changes.
