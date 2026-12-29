package validation

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/scanner"
	"unicode"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type hostIncludeError struct {
	file string
	line int
}

func (e *hostIncludeError) Error() string {
	return fmt.Sprintf("This Go check was not built: an assembler include or input is outside the supported private build files. Use a simple header name in the same package or a pinned Go header, then run the check again. No outside include was opened.\n%s:%d\n", filepath.ToSlash(e.file), e.line)
}

// The materialization walk admits only regular files. Keep its exact spellings:
// an alias must not let an own file escape inspection by shadowing a Go header.
type hostInputs struct {
	root    string
	headers map[string]bool
	queued  map[string]bool // absent: not in the copy; false: not yet reached
	queue   []string
}

func (h *hostInputs) add(name string) {
	base := filepath.Base(name)
	assembly := strings.HasSuffix(base, ".s") && base[0] != '.' && base[0] != '_'
	h.queued[name] = assembly
	if assembly {
		h.queue = append(h.queue, name)
	}
}

func (h *hostInputs) include(source, name string) bool {
	if !headerName(name) {
		return false
	}
	target := filepath.Join(filepath.Dir(source), name)
	if queued, own := h.queued[target]; own {
		if !queued {
			h.queued[target] = true
			h.queue = append(h.queue, target)
		}
		return true
	}
	// cmd/go supplies the private object directory (generated go_asm.h),
	// then the verified toolchain's pkg/include. Neither outranks the package.
	if name != "go_asm.h" && !h.headers[name] {
		return false
	}
	_, err := os.Lstat(filepath.Join(h.root, target))
	return os.IsNotExist(err)
}

func headerName(name string) bool {
	if name == "" || !ledger.ValidResourcePath(name) || strings.Contains(name, "..") || strings.HasSuffix(name, ".") {
		return false
	}
	// Keep names ASCII: cmd/asm rewrites · to . and ∕ to / even inside macro string tokens.
	for _, c := range name {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '_', c == '-', c == '.':
		default:
			return false
		}
	}
	// Windows devices remain reserved with an extension.
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(base)
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return false
	}
	if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		switch base[3:] {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9":
			return false
		}
	}
	return true
}

func (h *hostInputs) check(ctx context.Context) error {
	// Includes extend the queue as we scan. Mark on enqueue, not on return:
	// even a cycle visits each file once.
	for i := 0; i < len(h.queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := h.queue[i]
		file, err := os.Open(filepath.Join(h.root, name))
		if err != nil {
			return &hostIncludeError{name, 1}
		}
		line := scanAssembly(assemblyReader{ctx, file}, func(header string) bool { return h.include(name, header) })
		closeErr := file.Close()
		if err := ctx.Err(); err != nil {
			return err
		}
		if line != 0 || closeErr != nil {
			return &hostIncludeError{name, max(1, line)}
		}
	}
	return nil
}

// Check cancellation even within one long token or comment.
type assemblyReader struct {
	ctx context.Context
	r   io.Reader
}

func (r assemblyReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// scanAssembly returns the physical line of the first refusal, or zero. Match
// cmd/asm's token boundaries; neither #line nor conditional state changes which
// includes we inspect. Never print the scanner's source-derived diagnostics.
func scanAssembly(r io.Reader, include func(string) bool) int {
	var s scanner.Scanner
	s.Init(r)
	s.Whitespace = 1<<' ' | 1<<'\t' | 1<<'\r'
	s.Mode = scanner.ScanIdents | scanner.ScanInts | scanner.ScanFloats | scanner.ScanStrings | scanner.ScanChars | scanner.ScanComments | scanner.SkipComments
	s.IsIdentRune = func(ch rune, i int) bool {
		return unicode.IsLetter(ch) || ch == '_' || ch == '·' || ch == '∕' || i > 0 && unicode.IsDigit(ch)
	}
	s.Error = func(*scanner.Scanner, string) {}
	var seenElse []bool
	begin := true
	for {
		tok := s.Scan()
		if s.ErrorCount != 0 {
			return s.Line
		}
		switch tok {
		case scanner.EOF:
			if len(seenElse) != 0 {
				return s.Line
			}
			return 0
		case '\n':
			begin = true
		case '#':
			line := s.Line
			if !begin || s.Scan() != scanner.Ident {
				return line
			}
			// Every directive needs a newline: at EOF cmd/asm can continue it in the including file.
			switch s.TokenText() {
			case "include":
				if s.Scan() != scanner.String {
					return line
				}
				name, err := strconv.Unquote(s.TokenText())
				if err != nil || s.Scan() != '\n' || !include(name) {
					return line
				}
			case "define":
				if !scanDefine(&s) {
					return line
				}
			case "ifdef", "ifndef", "undef":
				conditional := s.TokenText() != "undef"
				if s.Scan() != scanner.Ident || s.Scan() != '\n' {
					return line
				}
				if conditional {
					seenElse = append(seenElse, false)
				}
			case "else", "endif":
				otherwise := s.TokenText() == "else"
				last := len(seenElse) - 1
				if last < 0 || s.Scan() != '\n' || otherwise && seenElse[last] {
					return line
				}
				if otherwise {
					seenElse[last] = true
				} else {
					seenElse = seenElse[:last]
				}
			case "line":
				if s.Scan() != scanner.Int {
					return line
				}
				if _, err := strconv.Atoi(s.TokenText()); err != nil || s.Scan() != scanner.String || s.Scan() != '\n' {
					return line
				}
			default:
				return line
			}
			if s.ErrorCount != 0 {
				return line
			}
		default:
			begin = false
		}
	}
}

func scanDefine(s *scanner.Scanner) bool {
	if s.Scan() != scanner.Ident {
		return false
	}
	// Only an immediately adjacent '(' begins a formal parameter list.
	if s.Peek() == '(' {
		s.Scan()
		args := map[string]bool{}
		for tok := s.Scan(); tok != ')'; tok = s.Scan() {
			if tok != scanner.Ident || args[s.TokenText()] {
				return false
			}
			args[s.TokenText()] = true
			if sep := s.Scan(); sep == ')' {
				break
			} else if sep != ',' {
				return false
			}
		}
	}
	// No replacement, including a continued line, can introduce a directive.
	for {
		switch s.Scan() {
		case '#', scanner.EOF:
			return false
		case '\n':
			return true
		case '\\':
			if next := s.Scan(); next != '\n' && next != '\\' {
				return false
			}
		}
	}
}
