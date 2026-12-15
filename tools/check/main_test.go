package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestStaticChecksCoverTargets(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.test/static\n\ngo 1.27\n")
	writeFile(t, filepath.Join(root, "base.go"), "package fixture\n")
	linuxFile := filepath.Join(root, "only_linux.go")
	writeFile(t, linuxFile, "//go:build linux\n\npackage fixture\nfunc broken() { value := 1; value = value }\n")
	var log strings.Builder
	err := checkStatic(&log, "vet", goCommand(root, "0", "vet", "./..."))
	if err == nil {
		t.Fatalf("Linux-only vet error was missed:\n%s", log.String())
	}
	failed := regexp.MustCompile(`[a-z]+/(?:amd64|arm64)`).FindAllString(err.Error(), -1)
	if !slices.Equal(failed, []string{"linux/amd64", "linux/arm64"}) {
		t.Fatalf("wrong failed targets: %v: %v\n%s", failed, err, log.String())
	}
	writeFile(t, linuxFile, "//go:build linux\n\npackage fixture\nfunc valid() {}\n")
	log.Reset()
	if err := checkStatic(&log, "vet", goCommand(root, "0", "vet", "./...")); err != nil {
		t.Fatalf("valid module failed static analysis: %v\n%s", err, log.String())
	}
}

func TestParseGoVersion(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want string // empty when the output must be rejected
	}{
		{"release", "go version go1.27.1 windows/amd64\n", "go1.27.1"},
		{"release with experiment", "go version go1.27.1 X:nodwarf5 linux/arm64\n", "go1.27.1"},
		{"other release", "go version go1.27.10 darwin/arm64\n", "go1.27.10"},
		{"development build", "go version devel go1.28-0d2d5a8 Mon Oct 5 12:00:00 2026 +0000 windows/amd64\n", ""},
		{"missing platform", "go version go1.27.1\n", ""},
		{"not go version", "gofmt version go1.27.1 windows/amd64\n", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseGoVersion(tt.out)
			if tt.want == "" {
				if err == nil {
					t.Fatalf("parseGoVersion(%q) = %q, want an error", tt.out, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("parseGoVersion(%q) = %q, %v; want %q", tt.out, got, err, tt.want)
			}
		})
	}
}

func TestToolchainGoEnvFlags(t *testing.T) {
	// A module pinned to the installed toolchain, so that only GOFLAGS decides
	// the verdict of step 0.
	out, err := goCommand("", "0", "env", "GOVERSION").cmd().Output()
	if err != nil {
		t.Fatalf("go env GOVERSION: %v", err)
	}
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/m\n\ngo 1.27\n\ntoolchain "+strings.Fields(string(out))[0]+"\n")

	tests := []struct {
		name    string
		absent  bool   // no go env file at all
		goenv   string // content of the go env file
		ambient string // GOFLAGS in the environment, which the check clears
		ok      bool
	}{
		{name: "no go env file", absent: true, ok: true},
		{name: "empty go env file", ok: true},
		{name: "GOFLAGS only in the environment", ambient: "-tags=planted", ok: true},
		{name: "GOFLAGS in the go env file", goenv: "GOFLAGS=-mod=mod\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "go.env")
			if !tt.absent {
				writeFile(t, file, tt.goenv)
			}
			t.Setenv("GOENV", file)
			t.Setenv("GOFLAGS", tt.ambient)

			var log strings.Builder
			err := checkToolchain(&log, root)
			if tt.ok {
				if err != nil {
					t.Fatalf("step 0 failed: %v\n%s", err, log.String())
				}
				return
			}
			if err == nil {
				t.Fatalf("step 0 passed; want a failure naming %s\n%s", file, log.String())
			}
			for _, want := range []string{file, "GOFLAGS=-mod=mod", "go env -u GOFLAGS"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %q", err, want)
				}
			}
		})
	}
}

func TestRunAll(t *testing.T) {
	tests := []struct {
		name     string
		failing  []int
		wantCode int
	}{
		{"all pass", nil, 0},
		{"first fails", []int{0}, 1},
		{"middle fails", []int{1}, 1},
		{"last fails", []int{3}, 1},
		{"all fail", []int{0, 1, 2, 3}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ran []int
			steps := make([]step, 4)
			for i := range len(steps) {
				steps[i] = step{title: "s", run: func(io.Writer) error {
					ran = append(ran, i)
					if slices.Contains(tt.failing, i) {
						return errors.New("planted failure")
					}
					return nil
				}}
			}
			var out strings.Builder
			code := runAll(&out, steps, true, "all")
			if code != tt.wantCode {
				t.Errorf("exit status %d, want %d", code, tt.wantCode)
			}
			if want := []int{0, 1, 2, 3}; !slices.Equal(ran, want) {
				t.Errorf("steps run %v, want %v", ran, want)
			}
		})
	}
}

func TestShardSteps(t *testing.T) {
	t.Parallel()
	for _, race := range []bool{true, false} {
		t.Run(fmt.Sprintf("race=%t", race), func(t *testing.T) {
			t.Parallel()
			ran := make(map[string][]string)
			for _, shard := range []string{"all", "agents", "others"} {
				checks, cleanup := steps("", shard)
				t.Cleanup(func() {
					if err := cleanup(); err != nil {
						t.Error(err)
					}
				})
				for i := range checks {
					title := checks[i].title
					checks[i].run = func(io.Writer) error {
						ran[shard] = append(ran[shard], title)
						return nil
					}
				}
				if code := runAll(io.Discard, checks, race, shard); code != 0 {
					t.Fatalf("%s returned %d", shard, code)
				}
			}
			want := []string{"toolchain", "gofmt", "vet", "staticcheck", "govulncheck", "import boundary", "tests", "cross builds"}
			groupSteps := []string{"tests"}
			if race {
				want = append(want[:7], "race", "cross builds")
				groupSteps = append(groupSteps, "race")
			}
			if !slices.Equal(ran["all"], want) || !slices.Equal(ran["others"], want) ||
				!slices.Equal(ran["agents"], groupSteps) {
				t.Fatalf("wrong step partition: %v", ran)
			}
			// Tests/race divide their groups, not their step headings. Every
			// other step must execute exactly once across the two shards.
			union := append([]string{}, ran["others"]...)
			for _, title := range ran["agents"] {
				if !slices.Contains(groupSteps, title) {
					union = append(union, title)
				}
			}
			slices.Sort(union)
			all := slices.Clone(ran["all"])
			slices.Sort(all)
			if !slices.Equal(union, all) {
				t.Fatalf("shards repeat or omit a step: union %v, all %v", union, all)
			}
		})
	}
}

func TestRunRejectsArguments(t *testing.T) {
	// Even a parser regression must not start the real check or its race step.
	t.Chdir(t.TempDir())
	tests := []struct {
		name string
		args []string
	}{
		{"unknown flag", []string{"-unknown"}},
		{"unknown shard", []string{"-shard=bogus"}},
		{"malformed boolean", []string{"-race=maybe"}},
		{"positional argument", []string{"-race=false", "extra"}},
		{"argument after terminator", []string{"--", "extra"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			if code := run(&out, tt.args); code != 2 {
				t.Errorf("exit status %d, want 2", code)
			}
			log := out.String()
			if strings.Contains(log, "$ ") || strings.Contains(log, "== Step") {
				t.Errorf("invalid arguments launched a check:\n%s", log)
			}
		})
	}
}
