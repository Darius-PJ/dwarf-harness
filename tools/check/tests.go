package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
)

const agentsPackage = "github.com/Darius-PJ/dwarf-harness/internal/core/agents"

// D198: a new real-check test in agents takes one of these prefixes.
// Both halves use this expression; fuzz seeds and examples run in the rest.
const agentsChecksPattern = "^Test(Promotion|Validation|MidTurn)"

// otherTestPackages removes only agents itself, not siblings or subpackages.
// A missing agents package is an error rather than a silently incomplete gate.
func otherTestPackages(output string) ([]string, error) {
	var others []string
	found := false
	for _, pkg := range strings.Fields(output) {
		if pkg == agentsPackage {
			found = true
		} else {
			others = append(others, pkg)
		}
	}
	if !found {
		return nil, fmt.Errorf("go list ./... did not include %s", agentsPackage)
	}
	return others, nil
}

// runTestGroups runs the shard's groups concurrently (D198, D199).
// c carries this step's test flags and native analyzer/compiler environment.
func runTestGroups(w io.Writer, c command, shard string) error {
	type group struct {
		name   string
		prefix string
		args   []string
	}
	var groups []group
	if shard != "agents" {
		list := c
		list.args = []string{"list"}
		if slices.Contains(c.args, "-race") {
			list.args = append(list.args, "-race")
		}
		list.args = append(list.args, "./...")
		out, err := capture(w, list)
		if err != nil {
			return err
		}
		others, err := otherTestPackages(string(out))
		if err != nil {
			return err
		}
		// An empty argument list would test the current directory, not no packages.
		if len(others) == 0 {
			return errors.New("go list ./... found no packages besides agents")
		}
		groups = append(groups, group{"others", "", others})
	}
	if shard != "others" {
		groups = append(groups,
			group{"agents[checks]", "agents[checks]: ", []string{"-run", agentsChecksPattern, "./internal/core/agents"}},
			group{"agents[rest]", "agents[rest]: ", []string{"-skip", agentsChecksPattern, "./internal/core/agents"}},
		)
	}
	commands := make([]command, len(groups))
	for i, group := range groups {
		commands[i] = c
		commands[i].args = slices.Concat(c.args, group.args)
		fmt.Fprintf(w, "$ %s\n", commands[i])
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	errs := make([]error, len(groups))
	for i, group := range groups {
		wg.Go(func() {
			output := &testLineWriter{w: w, mu: &mu, prefix: group.prefix}
			cmd := commands[i].cmd()
			// The same writer makes os/exec serialize stdout and stderr copies.
			cmd.Stdout, cmd.Stderr = output, output
			err := cmd.Run()
			if err = errors.Join(err, output.flush()); err != nil {
				errs[i] = fmt.Errorf("%s: %w", group.name, err)
			}
		})
	}
	wg.Wait()
	var failures []string
	for _, err := range errs {
		if err != nil {
			failures = append(failures, err.Error())
		}
	}
	if len(failures) != 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

// testLineWriter buffers incomplete lines per invocation; only complete lines
// hold the shared writer lock. There is no scanner token-size limit.
// os/exec serializes Write calls, and flush runs after the command has joined.
type testLineWriter struct {
	w      io.Writer
	mu     *sync.Mutex
	prefix string
	line   []byte
}

func (w *testLineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.line = append(w.line, p...)
			break
		}
		w.line = append(w.line, p[:i+1]...)
		if err := w.emit(); err != nil {
			return n - len(p), err
		}
		p = p[i+1:]
	}
	return n, nil
}

func (w *testLineWriter) emit() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := fmt.Fprintf(w.w, "%s%s", w.prefix, w.line)
	w.line = w.line[:0]
	return err
}

func (w *testLineWriter) flush() error {
	if len(w.line) == 0 {
		return nil
	}
	// A final unterminated line must not merge with another invocation's line.
	w.line = append(w.line, '\n')
	return w.emit()
}
