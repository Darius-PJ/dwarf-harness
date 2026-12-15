// Command check is the integration gate (D42), run as go run ./tools/check
// from the module. By default, -shard=all runs all nine steps. With -shard=agents,
// only tests and race run, each with the two agents halves (D198). With
// -shard=others, every step runs, but tests and race exclude agents (D199).
// The Windows jobs use these disjoint shards; other hosts use all.
// Use -race=false to skip step 7 in any shard without requiring DWARF_CC.
//
// It runs the enabled steps in order, even after a failure, prints each step's
// commands and its PASS, FAIL or SKIP verdict, and exits non-zero if any step
// failed. Verdicts and the summary include elapsed seconds for executed steps
// and the total. Every child go command sets GOTOOLCHAIN=local and an explicit
// CGO_ENABLED itself instead of inheriting them (D28, D45).
// Vet, staticcheck and govulncheck analyze every supported target.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

func main() {
	os.Exit(run(os.Stdout, os.Args[1:]))
}

// run parses arguments, locates the module and returns the check's exit status.
func run(w io.Writer, args []string) int {
	race, shard, err := parseArgs(w, args)
	if err != nil {
		return 2
	}
	root, err := moduleRoot(w)
	if err != nil {
		fmt.Fprintf(w, "FAIL: locating the module: %v\n", err)
		return 1
	}
	fmt.Fprintf(w, "module root: %s\n", root)
	checks, cleanup := steps(root, shard)
	code := runAll(w, checks, race, shard)
	if err := cleanup(); err != nil {
		fmt.Fprintf(w, "FAIL: removing check-owned tools: %v\n", err)
		return 1
	}
	return code
}

func parseArgs(w io.Writer, args []string) (bool, string, error) {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	flags.SetOutput(w)
	race := flags.Bool("race", true, "run step 7 with the race detector (D129)")
	shard := flags.String("shard", "all", "run all, agents or others (D199)")
	flags.Usage = func() {
		fmt.Fprintln(w, "usage: go run ./tools/check [-race=false] [-shard all|agents|others]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return false, "", err
	}
	if flags.NArg() != 0 {
		err := fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
		fmt.Fprintln(w, err)
		flags.Usage()
		return false, "", err
	}
	if *shard != "all" && *shard != "agents" && *shard != "others" {
		err := fmt.Errorf("unknown shard: %q", *shard)
		fmt.Fprintln(w, err)
		flags.Usage()
		return false, "", err
	}
	return *race, *shard, nil
}

// testTimeout applies in each of the three concurrent invocations in the tests
// and race steps (D127, D198). Go enforces it per package test binary;
// agents' real-check half and remaining half each get this limit.
const testTimeout = "30m"

// step is one check. run returns nil when the step passes.
type step struct {
	title string
	run   func(w io.Writer) error
}

func steps(root, shard string) ([]step, func() error) {
	var helperDir, staticDir string
	var nativeEnv []string
	var provisionErr error
	provisioned := false
	staticStep := func(name, pkg string, args ...string) func(io.Writer) error {
		return func(w io.Writer) error {
			if staticDir == "" {
				var err error
				staticDir, err = os.MkdirTemp("", "dwarf-check-static-")
				if err != nil {
					return err
				}
			}
			tool := filepath.Join(staticDir, name+exeSuffix())
			// go tool would build the analyzer for the analysis target too.
			// Build the pinned module tool for this host, then vary its inputs.
			build := goCommand(root, "0", "build", "-trimpath", "-o", tool, pkg).
				with("GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
			if err := stream(w, build); err != nil {
				return err
			}
			c := goCommand(root, "0", args...)
			c.name = tool
			return checkStatic(w, name, c)
		}
	}
	return []step{
		{"toolchain", func(w io.Writer) error { return checkToolchain(w, root) }},
		{"gofmt", func(w io.Writer) error { return checkFormat(w, root) }},
		{"vet", func(w io.Writer) error { return checkStatic(w, "vet", goCommand(root, "0", "vet", "./...")) }},
		{"staticcheck", staticStep("staticcheck", "honnef.co/go/tools/cmd/staticcheck", "./...")},
		{"govulncheck", staticStep("govulncheck", "golang.org/x/vuln/cmd/govulncheck", "-db", "https://vuln.go.dev", "./...")},
		{"import boundary", func(w io.Writer) error { return checkBoundary(w, root) }},
		// Disable test caching: validating and storing results re-stats every logged path
		// (863,700 for internal/core/workspace; a cache hit took 293 s on Windows).
		// Every test runs instead (D131). Both steps select from the other packages
		// and two agents halves, with a timeout per invocation (D198, D199).
		{"tests", func(w io.Writer) error {
			if !provisioned {
				provisioned = true
				helperDir, nativeEnv, provisionErr = buildGoAnalyzer(w, root)
			}
			if provisionErr != nil {
				return provisionErr
			}
			return runTestGroups(w, goCommand(root, "0", "test", "-count=1", "-timeout", testTimeout).with(nativeEnv...), shard)
		}},
		{"race", func(w io.Writer) error {
			if !provisioned || provisionErr != nil {
				return fmt.Errorf("native Go analyzer prerequisite from the tests step is unavailable: %v", provisionErr)
			}
			return checkRace(w, root, nativeEnv, shard)
		}},
		{"cross builds", func(w io.Writer) error { return checkCrossBuilds(w, root) }},
	}, func() error {
		return errors.Join(os.RemoveAll(helperDir), os.RemoveAll(staticDir))
	}
}

// buildGoAnalyzer provisions one host binary for both test passes (D132).
// The caller retains even a failed build's directory until every step joins.
func buildGoAnalyzer(w io.Writer, root string) (dir string, env []string, err error) {
	goPath, err := exec.LookPath("go")
	if err != nil {
		return "", nil, err
	}
	goPath, err = filepath.Abs(goPath)
	if err != nil {
		return "", nil, err
	}
	query := goCommand(root, "0", "env", "GOROOT")
	query.name = goPath
	out, err := capture(w, query)
	if err != nil {
		return "", nil, err
	}
	goroot := strings.TrimSpace(string(out))
	if !filepath.IsAbs(goroot) {
		return "", nil, errors.New("the pinned go command returned a non-absolute GOROOT")
	}
	dir, err = os.MkdirTemp("", "dwarf-check-go-analyzer-")
	if err != nil {
		return "", nil, err
	}
	helper := filepath.Join(dir, "go-analyzer"+exeSuffix())
	build := goCommand(root, "0", "build", "-trimpath", "-o", helper, "./helpers/go-analyzer").
		with("GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	build.name = goPath
	if err = stream(w, build); err != nil {
		return dir, nil, err
	}
	return dir, []string{
		"DWARF_GRAPH_GO_HELPER=" + helper,
		"DWARF_GRAPH_GO=" + goPath,
		"DWARF_GRAPH_GOROOT=" + goroot,
	}, nil
}

// runAll runs the enabled steps, whatever the earlier verdicts, and returns 1
// if any step failed and 0 otherwise. Shards skip unrelated steps (D199);
// -race=false skips race regardless of the shard (D129).
func runAll(w io.Writer, steps []step, race bool, shard string) int {
	start := time.Now()
	verdicts := make([]string, len(steps))
	durations := make([]time.Duration, len(steps))
	skipped := 0
	for i, s := range steps {
		fmt.Fprintf(w, "\n== Step %d: %s\n", i, s.title)
		reason := ""
		if s.title == "race" && !race {
			reason = "-race=false (D129)"
		} else if shard == "agents" && s.title != "tests" && s.title != "race" {
			reason = "-shard=agents (D199)"
		}
		if reason != "" {
			verdicts[i] = "SKIP"
			skipped++
			fmt.Fprintf(w, "SKIP step %d (%s): %s\n", i, s.title, reason)
			continue
		}
		stepStart := time.Now()
		err := s.run(w)
		durations[i] = time.Since(stepStart)
		if err != nil {
			verdicts[i] = "FAIL"
			fmt.Fprintf(w, "FAIL step %d (%s) in %.1fs: %v\n", i, s.title, durations[i].Seconds(), err)
			continue
		}
		verdicts[i] = "PASS"
		fmt.Fprintf(w, "PASS step %d (%s) in %.1fs\n", i, s.title, durations[i].Seconds())
	}

	fmt.Fprintf(w, "\n== Summary\n")
	n := 0
	for i, s := range steps {
		if verdicts[i] == "FAIL" {
			n++
		}
		if verdicts[i] == "SKIP" {
			fmt.Fprintf(w, "%s  %d %s\n", verdicts[i], i, s.title)
			continue
		}
		fmt.Fprintf(w, "%s  %d %s in %.1fs\n", verdicts[i], i, s.title, durations[i].Seconds())
	}
	total := time.Since(start)
	if n > 0 {
		fmt.Fprintf(w, "check FAILED: %d of %d steps failed in %.1fs\n", n, len(steps), total.Seconds())
		return 1
	}
	if shard == "agents" {
		fmt.Fprintf(w, "check PASSED: %d of %d steps passed, %d skipped in %.1fs\n", len(steps)-skipped, len(steps), skipped, total.Seconds())
	} else if skipped > 0 {
		fmt.Fprintf(w, "check PASSED: %d of %d steps passed, race skipped (D129) in %.1fs\n", len(steps)-skipped, len(steps), total.Seconds())
	} else {
		fmt.Fprintf(w, "check PASSED: all %d steps passed in %.1fs\n", len(steps), total.Seconds())
	}
	return 0
}

// command is a child process together with the environment overrides it
// sets, so that the printed command line is the one that runs.
type command struct {
	dir  string
	env  []string // KEY=VALUE overrides applied on top of the inherited environment
	name string
	args []string
}

// goCommand returns a go command that sets GOTOOLCHAIN=local and
// CGO_ENABLED=cgo itself, and clears GOFLAGS so that flags from the caller's
// environment cannot change go.mod or the files a step sees.
func goCommand(dir, cgo string, args ...string) command {
	return command{
		dir:  dir,
		env:  []string{"GOTOOLCHAIN=local", "CGO_ENABLED=" + cgo, "GOFLAGS="},
		name: "go",
		args: args,
	}
}

// with returns c with further environment overrides.
func (c command) with(env ...string) command {
	c.env = slices.Concat(c.env, env)
	return c
}

func (c command) String() string {
	parts := slices.Concat(c.env, []string{c.name}, c.args)
	for i, p := range parts {
		if p == "" || strings.ContainsAny(p, " \t") {
			parts[i] = `"` + p + `"`
		}
	}
	return strings.Join(parts, " ")
}

func (c command) cmd() *exec.Cmd {
	cmd := exec.Command(c.name, c.args...)
	cmd.Dir = c.dir
	// For a duplicated key, exec.Cmd uses the last value, so the overrides win
	// over anything inherited.
	cmd.Env = append(os.Environ(), c.env...)
	return cmd
}

// stream prints c, runs it and copies its output to w as it runs.
func stream(w io.Writer, c command) error {
	fmt.Fprintf(w, "$ %s\n", c)
	cmd := c.cmd()
	cmd.Stdout = w
	cmd.Stderr = w
	return cmd.Run()
}

// capture prints c, runs it and returns its standard output. Standard error
// is copied to w on success and returned in the error on failure.
func capture(w io.Writer, c command) ([]byte, error) {
	fmt.Fprintf(w, "$ %s\n", c)
	cmd := c.cmd()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, fmt.Errorf("%s: %w\n%s", c.name, err, msg)
		}
		return out, fmt.Errorf("%s: %w", c.name, err)
	}
	w.Write(stderr.Bytes())
	return out, nil
}

// moduleRoot returns the directory of the go.mod that governs the current
// directory.
func moduleRoot(w io.Writer) (string, error) {
	out, err := capture(w, goCommand("", "0", "env", "GOMOD"))
	if err != nil {
		return "", err
	}
	gomod := strings.TrimSpace(string(out))
	if gomod == "" || gomod == os.DevNull {
		return "", errors.New("the current directory is not inside a Go module")
	}
	return filepath.Dir(gomod), nil
}

// checkToolchain is step 0: go version must report the toolchain pinned by
// the toolchain line in go.mod, and the go env file must not set GOFLAGS.
func checkToolchain(w io.Writer, root string) error {
	return errors.Join(checkPin(w, root), checkGoEnvFlags(w, root))
}

// checkPin compares go version with the toolchain line in go.mod.
// GOTOOLCHAIN=local means nothing is downloaded.
func checkPin(w io.Writer, root string) error {
	out, err := capture(w, goCommand(root, "0", "mod", "edit", "-json"))
	if err != nil {
		return err
	}
	var mod struct{ Toolchain string }
	if err := json.Unmarshal(out, &mod); err != nil {
		return fmt.Errorf("reading go mod edit -json: %w", err)
	}
	if mod.Toolchain == "" {
		return errors.New("go.mod has no toolchain line")
	}

	out, err = capture(w, goCommand(root, "0", "version"))
	if err != nil {
		return err
	}
	fmt.Fprint(w, string(out))
	got, err := parseGoVersion(string(out))
	if err != nil {
		return err
	}
	if got != mod.Toolchain {
		return fmt.Errorf("go version reports %s, but go.mod pins %s; install %s (GOTOOLCHAIN=local downloads nothing)", got, mod.Toolchain, mod.Toolchain)
	}
	fmt.Fprintf(w, "%s is the toolchain pinned in go.mod\n", got)
	return nil
}

// checkGoEnvFlags fails when the go env file (go env -w) sets GOFLAGS. Every
// child go command clears GOFLAGS in its environment, but the go command
// treats an empty variable as unset and falls back to the go env file.
func checkGoEnvFlags(w io.Writer, root string) error {
	out, err := capture(w, goCommand(root, "0", "env", "-json", "GOFLAGS", "GOENV"))
	if err != nil {
		return err
	}
	var env struct{ GOFLAGS, GOENV string }
	if err := json.Unmarshal(out, &env); err != nil {
		return fmt.Errorf("reading go env -json: %w", err)
	}
	if env.GOFLAGS != "" {
		return fmt.Errorf("the go env file %s sets GOFLAGS=%s, which would apply to every go command the check runs; remove it with go env -u GOFLAGS", env.GOENV, env.GOFLAGS)
	}
	fmt.Fprintln(w, "GOFLAGS is not set in the go env file")
	return nil
}

// parseGoVersion returns the toolchain name, such as go1.27.1, from the
// output of go version, for example "go version go1.27.1 windows/amd64".
func parseGoVersion(out string) (string, error) {
	line, _, _ := strings.Cut(out, "\n")
	f := strings.Fields(line)
	if len(f) < 4 || f[0] != "go" || f[1] != "version" || !strings.HasPrefix(f[2], "go1.") {
		return "", fmt.Errorf("unexpected go version output %q", strings.TrimSpace(line))
	}
	return f[2], nil
}

// checkFormat is step 1: the pinned toolchain's gofmt, not the one on PATH,
// must list no file of the module. gofmt walks every directory it is given,
// so it receives every top-level directory and .go file except .git.
func checkFormat(w io.Writer, root string) error {
	out, err := capture(w, goCommand(root, "0", "env", "GOROOT"))
	if err != nil {
		return err
	}
	gofmt := filepath.Join(strings.TrimSpace(string(out)), "bin", "gofmt"+exeSuffix())

	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	args := []string{"-l"}
	for _, e := range entries {
		if e.Name() != ".git" && (e.IsDir() || strings.HasSuffix(e.Name(), ".go")) {
			args = append(args, e.Name())
		}
	}
	out, err = capture(w, command{dir: root, name: gofmt, args: args})
	if err != nil {
		return err
	}
	if listed := strings.TrimSpace(string(out)); listed != "" {
		fmt.Fprintln(w, listed)
		return fmt.Errorf("%d files are not gofmt-formatted", len(strings.Split(listed, "\n")))
	}
	return nil
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// checkStatic analyzes every supported target, retaining all failed targets.
func checkStatic(w io.Writer, name string, c command) error {
	var failed []string
	for _, t := range targets {
		if err := stream(w, c.with("GOOS="+t.goos, "GOARCH="+t.goarch)); err != nil {
			failed = append(failed, t.String())
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s failed for %s", name, strings.Join(failed, ", "))
	}
	return nil
}

// checkCrossBuilds is step 8: the module builds without cgo for every target.
// A null -o builds and writes nothing; without it, go build writes an
// executable into the module whenever ./... matches a single main package.
func checkCrossBuilds(w io.Writer, root string) error {
	var failed []string
	for _, t := range targets {
		c := goCommand(root, "0", "build", "-o", os.DevNull, "./...").with("GOOS="+t.goos, "GOARCH="+t.goarch)
		if err := stream(w, c); err != nil {
			failed = append(failed, t.String())
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("go build failed for %s", strings.Join(failed, ", "))
	}
	return nil
}
