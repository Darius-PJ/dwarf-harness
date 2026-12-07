package ledger

import (
	"slices"
	"strings"
)

// PythonEnvironmentSpec holds Python-only settings, proposed for freeze (D125).
// Versions are exact reported text, not parsed constraints.
type PythonEnvironmentSpec struct {
	PytestVersion string `json:"pytest_version"`
	CPUUnits      int64  `json:"cpu_units"`
}

// ValidationCPUUnits returns the selected environment's CPU reservation.
func (p EnvironmentSpec) ValidationCPUUnits() int64 {
	if p.Python != nil {
		return p.Python.CPUUnits
	}
	return p.GOMAXPROCS
}

func validationPytestOptions(p CheckSpec) bool {
	if p.PytestConfig != "" && !slices.ContainsFunc(p.DefiningFiles, func(f ValidationFile) bool {
		return f.Path == p.PytestConfig
	}) {
		return false
	}
	if p.ImportRoots != nil && len(p.ImportRoots) == 0 {
		return false
	}
	seen := make(map[string]bool, len(p.ImportRoots))
	for _, root := range p.ImportRoots {
		if !validationDirectory(root) || seen[root] {
			return false
		}
		seen[root] = true
	}
	return true
}

func validationPytestInventory(nodes []ValidationInventoryNode, pkg string) bool {
	if len(nodes) == 0 {
		return false
	}
	previous := ""
	for _, n := range nodes {
		key := n.Package + "\x00" + n.Name
		if n.Package != pkg || !validationText(n.Package) || !validationText(n.Name) ||
			n.Parent != "" || n.Expected != "passed" || key <= previous {
			return false
		}
		file, suffix, found := strings.Cut(n.Name, "::")
		if !found || suffix == "" || !validationPath(file) || !strings.HasSuffix(file, ".py") ||
			pkg != "." && !strings.HasPrefix(file, strings.TrimPrefix(pkg, "./")+"/") {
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
