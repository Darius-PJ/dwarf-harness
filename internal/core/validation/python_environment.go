package validation

import (
	"crypto/sha256"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type unittestPlanNode struct {
	Name   string `json:"name"`
	File   string `json:"file"`
	Module string `json:"module"`
	Class  string `json:"class"`
	Method string `json:"method"`
}

type unittestPlan struct {
	Nonce            string             `json:"nonce"`
	ToolchainVersion string             `json:"toolchain_version"`
	ImportRoots      []string           `json:"import_roots"`
	Inventory        []unittestPlanNode `json:"inventory"`
	BytecodeCache    string             `json:"bytecode_cache"`
	Canary           string             `json:"canary"`
}

func preparePythonEnvironment(a Attempt, binding canaryBinding) (environment, *unittestPlan, error) {
	var result environment
	vars := []concreteVariable{{"USERPROFILE", "work:state/home"}}
	for _, v := range a.Environment.Variables {
		value := "work:state/" + v.RunPath
		if v.Value != nil {
			value = *v.Value
		}
		vars = append(vars, concreteVariable{v.Name, value})
	}
	slices.SortFunc(vars, func(a, b concreteVariable) int { return strings.Compare(a.Name, b.Name) })
	body, err := json.Marshal(struct {
		Schema    int                `json:"schema"`
		Variables []concreteVariable `json:"variables"`
	}{1, vars})
	if err != nil {
		return result, nil, err
	}
	program, err := filepath.Rel(a.Environment.ToolchainRoot, a.Environment.ExecutablePath)
	if err != nil {
		return result, nil, err
	}
	result = environment{program: "py/" + filepath.ToSlash(program), variables: vars, digest: sha256.Sum256(body)}
	plan := &unittestPlan{Nonce: binding.Nonce, ToolchainVersion: a.Environment.ToolchainVersion, BytecodeCache: "../state/bytecode", Canary: a.Check.Canary.File}
	cwd := filepath.Join("..", "s", filepath.FromSlash(a.Check.WorkingDirectory))
	for _, path := range a.Check.ImportRoots {
		plan.ImportRoots = append(plan.ImportRoots, filepath.ToSlash(filepath.Join(cwd, filepath.FromSlash(path))))
	}
	for _, node := range a.Check.Inventory {
		file, module, class, method, ok := ledger.UnittestNode(node.Name, a.Check.ImportRoots)
		if !ok {
			return result, nil, ledger.ErrInvalid
		}
		value := filepath.ToSlash(filepath.Join(cwd, filepath.FromSlash(file)))
		plan.Inventory = append(plan.Inventory, unittestPlanNode{node.Name, value, module, class, method})
	}
	return result, plan, nil
}
