package ledger

import (
	"slices"
	"strings"
)

// PythonEnvironmentSpec holds Python-only settings, proposed for freeze (D125).
type PythonEnvironmentSpec struct {
	CPUUnits int64 `json:"cpu_units"`
}

// ValidationCPUUnits returns the selected environment's CPU reservation.
func (p EnvironmentSpec) ValidationCPUUnits() int64 {
	if p.Python != nil {
		return p.Python.CPUUnits
	}
	return p.GOMAXPROCS
}

// UnittestNode splits a file::Class.method name and derives its module from
// the longest containing import root. It checks the lexical name and roots,
// not the package boundary, defining-file pin or files on disk.
func UnittestNode(name string, importRoots []string) (file, module, class, method string, ok bool) {
	file, suffix, found := strings.Cut(name, "::")
	if !found || !validationPath(file) || !strings.HasSuffix(file, ".py") ||
		file[strings.LastIndexByte(file, '/')+1:] == "__init__.py" {
		return "", "", "", "", false
	}
	dot := strings.LastIndexByte(suffix, '.')
	if dot < 0 {
		return "", "", "", "", false
	}
	for part := range strings.SplitSeq(suffix, ".") {
		if !unittestIdentifier(part) {
			return "", "", "", "", false
		}
	}
	start := -1
	for _, root := range importRoots {
		if !validationDirectory(root) {
			return "", "", "", "", false
		}
		offset := 0
		if root != "." {
			if !strings.HasPrefix(file, root+"/") {
				continue
			}
			offset = len(root) + 1
		}
		if offset > start {
			start = offset
		}
	}
	if start < 0 {
		return "", "", "", "", false
	}
	modulePath := strings.TrimSuffix(file[start:], ".py")
	for part := range strings.SplitSeq(modulePath, "/") {
		if !unittestIdentifier(part) {
			return "", "", "", "", false
		}
	}
	return file, strings.ReplaceAll(modulePath, "/", "."), suffix[:dot], suffix[dot+1:], true
}

func unittestIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, b := range []byte(s) {
		if b != '_' && !(b >= 'A' && b <= 'Z') && !(b >= 'a' && b <= 'z') && !(i > 0 && b >= '0' && b <= '9') {
			return false
		}
	}
	return true
}

func validationUnittestOptions(p CheckSpec) bool {
	if len(p.ImportRoots) == 0 {
		return false
	}
	seen := make(map[string]bool, len(p.ImportRoots))
	for _, root := range p.ImportRoots {
		key := strings.ToLower(root)
		if !validationDirectory(root) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func validationUnittestInventory(p CheckSpec) bool {
	if len(p.Inventory) == 0 {
		return false
	}
	previous := ""
	for _, n := range p.Inventory {
		key := n.Package + "\x00" + n.Name
		if n.Package != p.Package || !validationText(n.Package) || !validationText(n.Name) ||
			n.Parent != "" || n.Expected != "passed" || key <= previous {
			return false
		}
		file, _, _, _, ok := UnittestNode(n.Name, p.ImportRoots)
		if !ok || p.Package != "." && !strings.HasPrefix(file, strings.TrimPrefix(p.Package, "./")+"/") {
			return false
		}
		definingPath := file
		if p.WorkingDirectory != "." {
			definingPath = p.WorkingDirectory + "/" + file
		}
		if !slices.ContainsFunc(p.DefiningFiles, func(f ValidationFile) bool { return f.Path == definingPath }) {
			return false
		}
		base := file[strings.LastIndexByte(file, '/')+1:]
		base = strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + ('a' - 'A')
			}
			return r
		}, base)
		if strings.HasPrefix(base, "dwarf_canary_") {
			return false
		}
		previous = key
	}
	return true
}
