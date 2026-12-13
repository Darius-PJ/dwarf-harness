package validation

import (
	"crypto/sha256"
	"encoding/json"
	"os"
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

func preparePythonEnvironment(root, subject string, a Attempt, binding canaryBinding, canary []byte, sandbox bool) (environment, *unittestPlan, error) {
	var result environment
	paths := map[string]string{}
	if sandbox {
		for _, name := range []string{"home", "temp", "bytecode"} {
			paths[name] = "work:state/" + name
		}
	} else {
		state := filepath.Join(root, "state")
		if err := os.Mkdir(state, 0700); err != nil {
			return result, nil, err
		}
		for _, name := range []string{"home", "temp", "bytecode"} {
			path := filepath.Join(state, name)
			if err := os.Mkdir(path, 0700); err != nil {
				return result, nil, err
			}
			paths[name] = path
		}
	}
	vars := []concreteVariable{{"USERPROFILE", paths["home"]}}
	if !sandbox {
		vars = append(vars, concreteVariable{"TMP", paths["temp"]}, concreteVariable{"TEMP", paths["temp"]})
	}
	for _, v := range a.Environment.Variables {
		value := paths[v.RunPath]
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
	result = environment{program: a.Environment.ExecutablePath, variables: vars, digest: sha256.Sum256(body)}
	if sandbox {
		program, err := filepath.Rel(a.Environment.ToolchainRoot, a.Environment.ExecutablePath)
		if err != nil {
			return result, nil, err
		}
		result.program = "py/" + filepath.ToSlash(program)
	} else {
		for _, v := range vars {
			result.values = append(result.values, v.Name+"="+v.Value)
		}
	}
	plan := &unittestPlan{Nonce: binding.Nonce, ToolchainVersion: a.Environment.ToolchainVersion, BytecodeCache: paths["bytecode"], Canary: filepath.Join(root, a.Check.Canary.File)}
	cwd := filepath.Join(subject, filepath.FromSlash(a.Check.WorkingDirectory))
	if sandbox {
		cwd = filepath.Join("..", "s", filepath.FromSlash(a.Check.WorkingDirectory))
		plan.BytecodeCache, plan.Canary = "../state/bytecode", a.Check.Canary.File
	}
	for _, path := range a.Check.ImportRoots {
		value := filepath.Join(cwd, filepath.FromSlash(path))
		if sandbox {
			value = filepath.ToSlash(value)
		}
		plan.ImportRoots = append(plan.ImportRoots, value)
	}
	for _, node := range a.Check.Inventory {
		file, module, class, method, ok := ledger.UnittestNode(node.Name, a.Check.ImportRoots)
		if !ok {
			return result, nil, ledger.ErrInvalid
		}
		value := filepath.Join(cwd, filepath.FromSlash(file))
		if sandbox {
			value = filepath.ToSlash(value)
		}
		plan.Inventory = append(plan.Inventory, unittestPlanNode{node.Name, value, module, class, method})
	}
	if sandbox {
		return result, plan, nil
	}
	body, err = json.Marshal(plan)
	if err != nil {
		return result, nil, err
	}
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"driver.py", []byte(unittestDriver)}, {"plan.json", body}, {a.Check.Canary.File, canary},
	} {
		if err := os.WriteFile(filepath.Join(root, file.name), file.data, 0600); err != nil {
			return result, nil, err
		}
	}
	return result, plan, nil
}
