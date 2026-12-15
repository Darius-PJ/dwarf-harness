package main

import (
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestOtherTestPackages(t *testing.T) {
	want := []string{agentsPackage + "x", agentsPackage + "/sub", "example.test/other"}
	out := strings.Join(append([]string{agentsPackage}, want...), "\r\n") + "\r\n"
	got, err := otherTestPackages(out)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("other packages = %v, %v; want %v", got, err, want)
	}
	if _, err := otherTestPackages(strings.Join(want, "\n")); err == nil {
		t.Fatal("missing agents package did not fail")
	}
}

func TestTestGroupsFailureStillCompletes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module github.com/Darius-PJ/dwarf-harness\n\ngo 1.27\n")
	writeFile(t, filepath.Join(root, "internal", "core", "agents", "agents_test.go"), `package agents
import "testing"
func TestPromotionFailure(t *testing.T) { t.Fatal("planted failure") }
func TestOther(t *testing.T) { t.Fatal("rest failure") }
`)
	writeFile(t, filepath.Join(root, "other", "other_test.go"), `package other
import "testing"
func TestPromotionOther(t *testing.T) { t.Fatal("others failure") }
`)
	var log strings.Builder
	checks := []step{{"tests", func(w io.Writer) error {
		return runTestGroups(w, goCommand(root, "0", "test", "-count=1", "-timeout", testTimeout, "-v"), "all")
	}}}
	if code := runAll(&log, checks, true, "all"); code != 1 {
		t.Fatalf("failed groups returned %d:\n%s", code, log.String())
	}
	var failLine string
	for _, line := range strings.Split(log.String(), "\n") {
		if strings.HasPrefix(line, "FAIL step ") {
			failLine = line
			break
		}
	}
	for _, group := range []string{"others:", "agents[checks]:", "agents[rest]:"} {
		if !strings.Contains(failLine, group) {
			t.Errorf("FAIL step line omits %s: %s", group, failLine)
		}
	}
	for _, line := range []string{
		"agents[checks]: --- FAIL: TestPromotionFailure",
		"agents[rest]: --- FAIL: TestOther",
		"--- FAIL: TestPromotionOther",
	} {
		if !strings.Contains("\n"+log.String(), "\n"+line) {
			t.Errorf("missing completion %q:\n%s", line, log.String())
		}
	}
}

func TestShardGroups(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module github.com/Darius-PJ/dwarf-harness\n\ngo 1.27\n")
	writeFile(t, filepath.Join(root, "internal", "core", "agents", "agents_test.go"), `package agents
import (
	"fmt"
	"testing"
)
func TestPromotionOne(t *testing.T) {}
func TestValidationOne(t *testing.T) {}
func TestMidTurnOne(t *testing.T) {}
func TestOther(t *testing.T) {}
func FuzzOther(f *testing.F) {
	f.Add("seed")
	f.Fuzz(func(t *testing.T, s string) {})
}
func Example() {
	fmt.Println("example")
	// Output: example
}
`)
	writeFile(t, filepath.Join(root, "other", "other_test.go"), `package other
import "testing"
func TestPromotionOther(t *testing.T) {}
`)
	ran := make(map[string][]string)
	for _, shard := range []string{"all", "agents", "others"} {
		var log strings.Builder
		if err := runTestGroups(&log, goCommand(root, "0", "test", "-count=1", "-timeout", testTimeout, "-v"), shard); err != nil {
			t.Fatalf("%s: %v\n%s", shard, err, log.String())
		}
		for _, line := range strings.Split(log.String(), "\n") {
			_, name, ok := strings.Cut(line, "=== RUN   ")
			if ok && !strings.Contains(name, "/") {
				ran[shard] = append(ran[shard], name)
			}
		}
		slices.Sort(ran[shard])
	}
	wantAgents := []string{"Example", "FuzzOther", "TestMidTurnOne", "TestOther", "TestPromotionOne", "TestValidationOne"}
	if !slices.Equal(ran["agents"], wantAgents) || !slices.Equal(ran["others"], []string{"TestPromotionOther"}) {
		t.Fatalf("wrong group partition: %v", ran)
	}
	union := slices.Concat(ran["agents"], ran["others"])
	slices.Sort(union)
	want := slices.Concat(wantAgents, []string{"TestPromotionOther"})
	slices.Sort(want)
	if !slices.Equal(union, want) || !slices.Equal(ran["all"], union) {
		t.Fatalf("groups repeat or omit tests: %v; want %v", ran, want)
	}
}

func TestTestLineWriter(t *testing.T) {
	var log strings.Builder
	var mu sync.Mutex
	var wg sync.WaitGroup
	// Fragmented writes, multiple lines, a long line, and an unterminated tail
	// must remain attributable even when two child streams write concurrently.
	long := strings.Repeat("x", 128*1024)
	for _, prefix := range []string{"agents[checks]: ", "agents[rest]: "} {
		wg.Go(func() {
			w := &testLineWriter{w: &log, mu: &mu, prefix: prefix}
			for _, part := range []string{"first", " line\nsecond\n", long, "\n", "tail"} {
				if _, err := w.Write([]byte(part)); err != nil {
					t.Error(err)
					return
				}
			}
			if err := w.flush(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got := strings.Split(strings.TrimSuffix(log.String(), "\n"), "\n")
	var want []string
	for _, prefix := range []string{"agents[checks]: ", "agents[rest]: "} {
		for _, line := range []string{"first line", "second", long, "tail"} {
			want = append(want, prefix+line)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("fragmented concurrent output corrupted: got %d lines, want %d", len(got), len(want))
	}
}
