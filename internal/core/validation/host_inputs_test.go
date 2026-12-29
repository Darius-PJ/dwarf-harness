package validation

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestHostIncludePolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		files  map[string]string
		denied string
		line   int
	}{
		{"own and pinned", map[string]string{
			"asm.s":     "#include \"textflag.h\"\n#include \"go_asm.h\"\n#include \"own.h\"\n",
			"own.h":     "#define COPY(x, y) \\\n MOVQ x, y\n#include \"other.inc\"\n",
			"other.inc": "#include \"own.h\"\n",
		}, "", 0},
		{"unused inputs", map[string]string{
			"asm.s":    "// #include \"../outside\"\n/* #include <foo> */\n",
			"unused.h": "#include <stdlib.h>\n", "cgo.S": "#include <example>\n",
			"_ignored.s": "#other\n", ".ignored.s": "#other\n",
			"../state/gomodcache/module/cache.s": "#other\n",
		}, "", 0},
		{"indirect hidden arm", map[string]string{
			"vendor/pkg/run_arm64.s": "//go:build ignore\n\n#include \"asm.inc\"\n",
			"vendor/pkg/asm.inc":     "#line 90 \"other.s\"\n#ifdef NEVER\n#include \"..\\x2foutside\"\n#endif\n",
		}, "vendor/pkg/asm.inc", 3},
		{"shadow", map[string]string{"run.s": "#include \"textflag.h\"\n", "textflag.h": "#include \"C:\\\\outside\"\n"}, "textflag.h", 1},
		{"sibling package", map[string]string{"a/run.s": "#include \"own.h\"\n", "b/own.h": ""}, "a/run.s", 1},
		{"decoded separator", map[string]string{"run.s": "#include \"sub\\x2fown.h\"\n", "sub/own.h": ""}, "run.s", 1},
		{"rewritten name", map[string]string{"run.s": "#include \"a·b∕c.h\"\n", "a·b∕c.h": ""}, "run.s", 1},
		{"unterminated include", map[string]string{"run.s": "#include \"own.h\"\n", "own.h": "#include \"textflag.h\""}, "own.h", 1},
		{"continued definition", map[string]string{"run.s": "#define BAD \\\n #include \"textflag.h\"\n"}, "run.s", 1},
		{"macro target", map[string]string{"run.s": "#define H \"textflag.h\"\n#include H\n"}, "run.s", 2},
		{"unexpected directive", map[string]string{"run.s": "#pragma once\n"}, "run.s", 1},
		{"trailing tokens", map[string]string{"run.s": "#include \"textflag.h\" other\n"}, "run.s", 1},
		{"lexical error", map[string]string{"run.s": "/* unterminated"}, "run.s", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			subject := filepath.Join(root, "s")
			for name, text := range tc.files {
				path := filepath.Join(subject, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			r := Runner{maxFiles: len(tc.files)}
			r.limits.MaterializedBytes = 1 << 16
			err = r.checkMaterialization(t.Context(), root, subject, map[string]bool{"textflag.h": true})
			if tc.denied == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var denied *hostIncludeError
			if !errors.As(err, &denied) || filepath.ToSlash(denied.file) != tc.denied || denied.line != tc.line {
				t.Fatalf("want refusal at %s:%d, got %v", tc.denied, tc.line, err)
			}
		})
	}
}
