package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledgerexport"
)

type exportResult struct{}

func parseExport(raw string) (launcher.InspectExport, string, error) {
	var out launcher.InspectExport
	invalid := func() (launcher.InspectExport, string, error) {
		return out, "", inspectionFailure("inspection_invalid_selection")
	}
	n, err := parseStrict([]byte(raw))
	r := reader{kind: ErrCommand}
	if err != nil || !r.object(n, "", []string{"selector", "out"}, []string{"bodies", "diagnostic"}) {
		return invalid()
	}
	destination := r.text(n.members["out"], "out", 32768)
	selector := n.members["selector"]
	if !r.object(selector, "selector", []string{"kind"}, []string{"agent_id", "from", "until", "id"}) {
		return invalid()
	}
	out.Selector.Kind = r.choice(selector.members["kind"], "kind", "agent", "turn", "task", "landing")
	if out.Selector.Kind == "agent" {
		if selector.members["id"] != nil {
			return invalid()
		}
		out.Selector.AgentID = r.id(selector.members["agent_id"], "agent_id")
		values := map[string]string{}
		for _, key := range []string{"from", "until"} {
			if value := selector.members[key]; value != nil {
				values[key] = r.text(value, key, 64)
			}
		}
		encoded, _ := json.Marshal(values)
		bounds, err := parseTimeline(string(encoded), out.Selector.AgentID)
		if err != nil {
			return invalid()
		}
		out.Selector.From, out.Selector.Until = bounds.From, bounds.Until
	} else {
		if selector.members["agent_id"] != nil || selector.members["from"] != nil || selector.members["until"] != nil {
			return invalid()
		}
		out.Selector.ID = r.id(selector.members["id"], "id")
	}
	out.Bodies = []launcher.ExportBodySelector{}
	if bodies := n.members["bodies"]; bodies != nil {
		seen := map[launcher.ExportBodySelector]bool{}
		for _, body := range r.array(bodies, "bodies", 0) {
			if !r.object(body, "bodies", []string{"source_sequence", "artifact"}, nil) {
				return invalid()
			}
			selected := launcher.ExportBodySelector{SourceSequence: r.integer(body.members["source_sequence"], "source_sequence", 1, 1<<63-1), Artifact: r.choice(body.members["artifact"], "artifact", "events", "stderr", "stdout")}
			if seen[selected] {
				return invalid()
			}
			seen[selected] = true
			out.Bodies = append(out.Bodies, selected)
		}
	}
	if r.err != nil {
		return invalid()
	}
	if flag := n.members["diagnostic"]; flag != nil {
		if flag.kind != 'b' {
			return invalid()
		}
		var value struct {
			Diagnostic bool `json:"diagnostic"`
		}
		if json.Unmarshal([]byte(raw), &value) != nil {
			return invalid()
		}
		out.Diagnostic = value.Diagnostic
	}
	return out, destination, nil
}

func exportDestination(destination, colony string) (string, error) {
	if colony == "" {
		return "", inspectionFailure("export_destination_unavailable")
	}
	absolute, err := filepath.Abs(destination)
	if err != nil {
		return "", inspectionFailure("export_io_failed")
	}
	name := filepath.Base(absolute)
	if !filepath.IsLocal(name) || strings.ContainsAny(name, ":\x00") {
		return "", inspectionFailure("export_io_failed")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(absolute))
	if err != nil {
		return "", inspectionFailure("export_io_failed")
	}
	root, err := filepath.Abs(colony)
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		return "", inspectionFailure("export_destination_unavailable")
	}
	target := filepath.Join(parent, name)
	relative, err := filepath.Rel(root, target)
	if err == nil && (relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))) {
		return "", inspectionFailure("export_inside_colony")
	}
	return target, nil
}

func (r *runner) exportFile(ctx context.Context, inspector Inspector, command *inspectionCommand, progress func()) (result any, err error) {
	if command.export.Diagnostic && !r.inspectionDiagnostic {
		return nil, inspectionFailure("diagnostic_required")
	}
	destination, err := exportDestination(command.destination, r.cfg.ColonyRoot)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil, inspectionFailure("export_exists")
	}
	if err != nil {
		return nil, inspectionFailure("export_io_failed")
	}
	defer func() {
		if file != nil {
			if closeErr := file.Close(); closeErr != nil {
				err = inspectionFailure("export_io_failed")
			}
		}
	}()
	if command.export.Diagnostic {
		r.post(r.inspectionConnection, func() {
			if r.cfg.Format == Plain {
				r.report(command.origin, "Diagnostic export includes local detail. Choose a private directory; its permissions govern privacy on Windows. The guard can't recognize revoked, released or never-held secrets.")
				return
			}
			r.say(lineIDs{}, "export", "diagnostic evidence contains local detail; choose a private directory; directory ACLs govern privacy on Windows; resident-credential veto cannot recognize revoked/released or never-held secrets")
		})
	}
	page, err := inspector.Export(ctx, command.export, progress)
	if err != nil {
		return nil, err
	}
	id := page.QueryID
	defer func() {
		if err != nil {
			_ = inspector.InspectionClose(ctx, id)
		}
	}()
	var validator ledgerexport.Validator
	var pending []byte
	var written uint64
	var headerChecked bool
	var ordinal int64
	mode := "ordinary"
	if command.export.Diagnostic {
		mode = "diagnostic"
	}
	height := page.ThroughSequence
	for {
		if page.QueryID != id || page.ThroughSequence != height || page.Kind != "export" || page.Mode != mode {
			return nil, inspectionFailure("export_incomplete")
		}
		chunk := page.Export
		if chunk != nil {
			if len(chunk.Data) == 0 || len(chunk.Data) > 32<<10 || chunk.Ordinal != ordinal || chunk.Last == page.Next {
				return nil, inspectionFailure("export_incomplete")
			}
			if chunk.Last {
				// The final reply contains only the footer. Prefix durability is checked
				// before its bytes can make the file structurally complete.
				var footer ledgerexport.Footer
				if json.Unmarshal(chunk.Data, &footer) != nil || footer.Kind != "footer" {
					return nil, inspectionFailure("export_incomplete")
				}
				if err = file.Sync(); err != nil {
					return nil, inspectionFailure("export_io_failed")
				}
			}
			if _, err = validator.Write(chunk.Data); err != nil {
				return nil, inspectionFailure("export_incomplete")
			}
			if !chunk.Last && validator.Finish() == nil {
				return nil, inspectionFailure("export_incomplete")
			}
			pending = append(pending, chunk.Data...)
			accepted := validator.ValidatedBytes() - written
			if accepted > uint64(len(pending)) {
				return nil, inspectionFailure("export_incomplete")
			}
			if accepted > 0 {
				if !headerChecked {
					end := bytes.IndexByte(pending, '\n')
					var header ledgerexport.Header
					selector := command.export.Selector
					expected := ledgerexport.Selector{Kind: selector.Kind, AgentID: selector.AgentID, From: selector.From, Until: selector.Until, ID: selector.ID}
					if end < 0 || json.Unmarshal(pending[:end], &header) != nil || header.Mode != mode || header.ThroughSequence != uint64(height) || !reflect.DeepEqual(header.Selector, expected) {
						return nil, inspectionFailure("export_incomplete")
					}
					headerChecked = true
				}
				n, writeErr := file.Write(pending[:accepted])
				if writeErr != nil || uint64(n) != accepted {
					return nil, inspectionFailure("export_io_failed")
				}
				written += accepted
				pending = append(pending[:0], pending[accepted:]...)
			}
			ordinal++
		} else if !page.ScanPending || !page.Next {
			return nil, inspectionFailure("export_incomplete")
		}
		if !page.Next {
			if chunk == nil || !chunk.Last || validator.Finish() != nil {
				return nil, inspectionFailure("export_incomplete")
			}
			if err = file.Sync(); err != nil {
				return nil, inspectionFailure("export_io_failed")
			}
			closeErr := file.Close()
			file = nil
			if closeErr != nil {
				return nil, inspectionFailure("export_io_failed")
			}
			return exportResult{}, nil
		}
		page, err = inspector.InspectionNext(ctx, id, progress)
		if err != nil {
			var cause interface{ InspectionCause() string }
			if errors.As(err, &cause) {
				return nil, err
			}
			return nil, inspectionFailure("export_incomplete")
		}
	}
}
