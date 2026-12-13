package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

func runChecksManifest(root, output string, asJSON bool, out io.Writer) int {
	if root == "" || output == "" {
		return writeSetupFailure(out, asJSON, commandFailure("review_invalid", "root/out", "checks manifest --root DIR --out NEW", setup.Target{}), 2)
	}
	result, err := setup.BuildManifest(context.Background(), root, output)
	if err != nil {
		return writeSetupFailure(out, asJSON, err, 1)
	}
	if asJSON {
		err = json.NewEncoder(out).Encode(result)
	} else {
		_, err = fmt.Fprintf(out, "manifest rows=%d bytes=%d sha256=%s\n", result.Rows, result.Bytes, result.SHA256)
	}
	if err != nil {
		return 1
	}
	return 0
}

func prepareChecksPaths(members map[string]json.RawMessage, base string) ([]byte, error) {
	raw, err := json.Marshal(members)
	if err != nil {
		return nil, err
	}
	var input setup.ChecksInput
	if err := terminal.DecodeObject(raw, setup.MaxReviewBytes, &input); err != nil {
		return nil, commandFailure("review_invalid", "checks", "checks set --input --review-out", setup.Target{})
	}
	path := func(value string) string {
		if value == "" || filepath.IsAbs(value) {
			return value
		}
		return filepath.Join(base, value)
	}
	input.FieldLawFile, input.ValidationPolicyFile = path(input.FieldLawFile), path(input.ValidationPolicyFile)
	for n := range input.Workspaces {
		w := &input.Workspaces[n]
		w.ChecksFile, w.EnvironmentFile, w.DefiningRoot = path(w.ChecksFile), path(w.EnvironmentFile), path(w.DefiningRoot)
		for n := range w.ManifestFiles {
			w.ManifestFiles[n] = path(w.ManifestFiles[n])
		}
	}
	return json.Marshal(input)
}

func writeChecksReview(out io.Writer, doc setup.ReviewDocument) error {
	for _, artifact := range doc.Artifacts {
		if checks, _, err := ledger.LoadWorkspaceChecks(artifact.Data); err == nil {
			if _, err := fmt.Fprintf(out, "workspace=%s checks_sha256=%s required=%v\n", checks.WorkspaceID, artifact.SHA256, checks.Required); err != nil {
				return err
			}
			for _, check := range checks.Checks {
				line := fmt.Sprintf("check=%s package=%s cwd=%s inventory=%d defining_files=%d environment=%s executable=%s wall_ms=%d output_bytes=%d processes=%d adapter=%s/%d", check.CheckID, check.Package, check.WorkingDirectory, len(check.Inventory), len(check.DefiningFiles), check.EnvironmentID, check.ExecutableID, check.WallMS, check.OutputBytes, check.Processes, check.Adapter, check.AdapterVersion)
				if check.Adapter == "python-unittest" {
					line += fmt.Sprintf(" import_roots=%v", check.ImportRoots)
				}
				if _, err := fmt.Fprintln(out, line); err != nil {
					return err
				}
			}
			continue
		}
		if environment, _, err := ledger.LoadEnvironmentPolicy(artifact.Data); err == nil {
			for _, env := range environment.Environments {
				lockFiles := make([]string, 0, len(env.LockFiles))
				for _, file := range env.LockFiles {
					lockFiles = append(lockFiles, file.Path)
				}
				if _, err := fmt.Fprintf(out, "workspace=%s environment=%s executable=%s executable_sha256=%s toolchain_manifest=%s dependency_manifest=%s toolchain_version=%q lock_files=%v\n", environment.WorkspaceID, env.EnvironmentID, env.ExecutablePath, env.ExecutableSHA256, env.ToolchainManifestSHA256, env.DependencyManifestSHA256, env.ToolchainVersion, lockFiles); err != nil {
					return err
				}
			}
			continue
		}
		var reader io.Reader = bytes.NewReader(artifact.Data)
		var file *os.File
		if artifact.File != "" {
			var err error
			file, err = os.Open(artifact.File)
			if err != nil {
				return commandFailure("review_changed", "manifest_files", "checks set --input --review-out", setup.Target{})
			}
			reader = file
		}
		rows := int64(0)
		digest, err := ledger.LoadFileManifest(reader, setup.MaxManifestRows, func(ledger.ValidationFile) error { rows++; return nil })
		if file != nil {
			if closeErr := file.Close(); closeErr != nil {
				return closeErr
			}
		}
		if err == nil {
			if digest != artifact.SHA256 {
				return commandFailure("review_changed", "manifest_files", "checks set --input --review-out", setup.Target{})
			}
			if _, err := fmt.Fprintf(out, "manifest rows=%d bytes=%d sha256=%s\n", rows, artifact.Bytes, digest); err != nil {
				return err
			}
		} else if artifact.File != "" {
			return commandFailure("review_changed", "manifest_files", "checks set --input --review-out", setup.Target{})
		}
	}
	_, err := fmt.Fprintf(out, "approve review_sha256=%s with --apply --approve\n", doc.ReviewSHA256)
	return err
}
