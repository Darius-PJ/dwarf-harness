package main

import (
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
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module github.com/Darius-PJ/dwarf-harness\n\ngo 1.27\n")
	writeFile(t, filepath.Join(root, "internal", "core", "agents", "agents_test.go"), `package agents
import "testing"
func TestPromotionFailure(t *testing.T) { t.Fatal("planted failure") }
func TestOther(t *testing.T) { t.Log("rest completed") }
`)
	writeFile(t, filepath.Join(root, "other", "other_test.go"), `package other
import "testing"
func TestPromotionOther(t *testing.T) { t.Log("others completed") }
`)
	var log strings.Builder
	err := runTestGroups(&log, goCommand(root, "0", "test", "-count=1", "-timeout", testTimeout, "-v"))
	if err == nil || !strings.Contains(err.Error(), "agents[checks]") {
		t.Fatalf("failed half not reported: %v\n%s", err, log.String())
	}
	for _, line := range []string{
		"agents[checks]: --- FAIL: TestPromotionFailure",
		"agents[rest]: --- PASS: TestOther",
		"--- PASS: TestPromotionOther",
	} {
		if !strings.Contains("\n"+log.String(), "\n"+line) {
			t.Errorf("missing completion %q:\n%s", line, log.String())
		}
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
