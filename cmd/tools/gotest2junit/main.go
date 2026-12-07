// Command gotest2junit is egw's test entrypoint (EG0088): it runs
// `go test -json <args>`, prints what plain `go test` would, and writes the
// run as junit to .test-results/junit.xml at the module root, where the
// CentrumDowodzenia hub reads it. See README.md.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// reportRel is the report path relative to the module root.
var reportRel = filepath.Join(".test-results", "junit.xml")

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes go test with args and returns the exit code to use.
func run(args []string, stdout, stderr io.Writer) int {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "gotest2junit:", err)
		return 1
	}
	root, err := findModuleRoot(wd)
	if err != nil {
		fmt.Fprintln(stderr, "gotest2junit:", err)
		return 1
	}
	report := filepath.Join(root, reportRel)

	conv := newConverter(stdout, stderr, verbose(args))
	cmd := exec.Command("go", append([]string{"test", "-json"}, args...)...)
	errTail := &tailWriter{}
	cmd.Stderr = io.MultiWriter(stderr, errTail)
	cmd.Stdin = os.Stdin
	code := 0
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		fmt.Fprintln(stderr, "gotest2junit: go test did not start:", err)
		conv.cases = append(conv.cases, testcase{
			Package: "gotest2junit", Name: "[go test did not start]", Status: statusFail,
			Output: []byte(err.Error() + "\n"),
		})
		code = 1
	} else {
		readErr := conv.read(out)
		waitErr := cmd.Wait()
		var exitErr *exec.ExitError
		switch {
		case waitErr == nil:
		case errors.As(waitErr, &exitErr):
			code = exitErr.ExitCode()
			if code <= 0 {
				code = 1
			}
		default:
			fmt.Fprintln(stderr, "gotest2junit:", waitErr)
			code = 1
		}
		if readErr != nil {
			fmt.Fprintln(stderr, "gotest2junit: reading go test output:", readErr)
			if code == 0 {
				code = 1
			}
		}
	}
	cases := conv.finish()
	if code != 0 && !anyFailed(cases) {
		// go test failed without a failed test (a bad flag, no packages):
		// say so in the report rather than show a green run.
		cases = append(cases, testcase{
			Package: "gotest2junit", Name: "[go test failed]", Status: statusFail,
			Output: append([]byte(fmt.Sprintf("go test exited %d with no failed test; its stderr:\n", code)), errTail.b...),
		})
	}
	if err := writeReport(report, renderJUnit(cases)); err != nil {
		fmt.Fprintln(stderr, "gotest2junit: report not written:", err)
		if code == 0 {
			code = 1
		}
		return code
	}
	var failed, skipped int
	for _, tc := range cases {
		switch tc.Status {
		case statusFail:
			failed++
		case statusSkip:
			skipped++
		}
	}
	fmt.Fprintf(stdout, "gotest2junit: %d tests, %d failed, %d skipped; report %s\n",
		len(cases), failed, skipped, filepath.ToSlash(filepath.Join(filepath.Base(root), reportRel)))
	return code
}

func anyFailed(cases []testcase) bool {
	for _, tc := range cases {
		if tc.Status == statusFail {
			return true
		}
	}
	return false
}

// tailWriter keeps the last caseCap bytes written to it.
type tailWriter struct{ b []byte }

func (w *tailWriter) Write(p []byte) (int, error) {
	w.b = appendTail(w.b, string(p))
	return len(p), nil
}

// verbose reports whether go test runs verbose, looking only at arguments
// before -args (later ones go to the test binary).
func verbose(args []string) bool {
	for _, a := range args {
		switch a {
		case "-args", "--args":
			return false
		case "-v", "-v=true", "-test.v", "-test.v=true", "--v", "--v=true":
			return true
		}
	}
	return false
}

// findModuleRoot returns the nearest directory at or above dir holding go.mod.
func findModuleRoot(dir string) (string, error) {
	for d := dir; ; {
		if fi, err := os.Stat(filepath.Join(d, "go.mod")); err == nil && !fi.IsDir() {
			return d, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("no go.mod at or above %s", dir)
		}
		d = parent
	}
}
