package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledgerexport"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
)

type exportTransport struct{ reader, writer *os.File }

func (p exportTransport) ReadFrame(bool) ([]byte, error) { return launcher.ReadFrame(p.reader) }
func (p exportTransport) WriteFrame(raw []byte) error    { return launcher.WriteFrame(p.writer, raw) }
func (p exportTransport) Close() error                   { return errors.Join(p.writer.Close(), p.reader.Close()) }

// This adversarial peer uses the real framed codec/client over OS pipes. The
// malformed evidence is transport-valid, so only the view's format boundary can
// prevent it reaching the file; no Store or Inspector is mocked.
func exportPeer(t *testing.T, pages []launcher.InspectionPage) *launcherclient.Client {
	t.Helper()
	return inspectionPeer(t, func(request launcher.Request) any {
		if request.Operation != "inspect.export" && request.Operation != "inspect.next" {
			t.Error("unexpected export operation", request.Operation)
			return nil
		}
		if len(pages) == 0 {
			t.Error("view read past the malformed evidence")
			return nil
		}
		page := pages[0]
		pages = pages[1:]
		return page
	})
}

func inspectionPeer(t *testing.T, respond func(launcher.Request) any) *launcherclient.Client {
	t.Helper()
	toServer, clientWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	clientReader, fromServer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	colony := uuid.NewV7()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer toServer.Close()
		defer fromServer.Close()
		decoder := launcher.NewServerDecoder()
		raw, err := launcher.ReadFrame(toServer)
		if err != nil {
			t.Error(err)
			return
		}
		message, err := decoder.Decode(raw)
		if err != nil {
			t.Error(err)
			return
		}
		hello := message.(launcher.Hello)
		uid := uint32(1000)
		welcome := launcher.Welcome{Kind: "welcome", Version: launcher.DraftVersion, Profile: "base", ConnectionID: hello.ConnectionID, HostID: uuid.NewV7(), ColonyID: colony, Principal: launcher.Principal{Kind: "unix_uid", UID: &uid}, State: "ready", LifecycleRevision: 3, MaxFrameBytes: launcher.MaxFrameBytes}
		raw, err = launcher.Encode(welcome, "")
		if err != nil {
			t.Error(err)
			return
		}
		if err = decoder.AcceptWelcome(welcome); err != nil {
			t.Error(err)
			return
		}
		if err = launcher.WriteFrame(fromServer, raw); err != nil {
			t.Error(err)
			return
		}
		var sequence int64
		for {
			raw, err = launcher.ReadFrame(toServer)
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			message, err = decoder.Decode(raw)
			if err != nil {
				t.Error(err)
				return
			}
			request := message.(launcher.Request)
			var result any
			switch request.Operation {
			case "host.status":
				result = launcher.HostStatusResult{HostID: welcome.HostID, ColonyID: colony, State: "ready", LifecycleRevision: 3}
			case "inspect.close":
				result = launcher.EmptyResult{}
			default:
				result = respond(request)
				if request.Operation == "session.events" && result == nil {
					// Hold the next page until detach. Other reads can finish.
					continue
				}
				if result == nil {
					return
				}
			}
			sequence++
			response := launcher.Response{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: hello.ConnectionID, Seq: sequence, Kind: "response"}, RPCID: request.RPCID, Part: 0, Last: true, Code: launcher.OK, Result: result}
			if reply, ok := result.(launcher.Response); ok {
				response.Code, response.Refusal, response.Result = reply.Code, reply.Refusal, reply.Result
			}
			raw, err = launcher.Encode(response, request.Operation)
			if err != nil {
				t.Error(err)
				return
			}
			if err = decoder.SentResponse(response); err != nil {
				t.Error(err)
				return
			}
			if err = launcher.WriteFrame(fromServer, raw); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	client, err := launcherclient.New(exportTransport{clientReader, clientWriter}, colony)
	if err != nil {
		clientReader.Close()
		clientWriter.Close()
		<-done
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); <-done })
	return client
}

func TestExportRejectsDisclosureBeforeWritingPartialLine(t *testing.T) {
	t.Parallel()
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "contract", "ledgerexport", "testdata", "v1", "export.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(golden, []byte{'\n'})
	header := bytes.Replace(lines[0], []byte(`"mode":"diagnostic"`), []byte(`"mode":"ordinary"`), 1)
	var h ledgerexport.Header
	if err = json.Unmarshal(header, &h); err != nil {
		t.Fatal(err)
	}
	const sentinel = "private-diagnostic-path-must-not-reach-file"
	var record ledgerexport.Record
	if err = json.Unmarshal(lines[1], &record); err != nil {
		t.Fatal(err)
	}
	record.Payload.Facts[0].WorkspacePath = sentinel
	badRecord, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	badRecord = append(badRecord, '\n')
	body := bytes.Replace(lines[3], []byte(`"status":"included"`), []byte(`"status":"redacted"`), 1)
	body = append(body, lines[4]...)
	for _, tc := range []struct {
		name   string
		prefix []byte
		bad    []byte
	}{
		{"path_split_across_transport_chunks", header, badRecord},
		{"ordinary_body_even_if_labelled_redacted", bytes.Join(lines[:3], nil), body},
		{"header_mode_disagrees_with_page", nil, lines[0]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			prefix := bytes.Replace(tc.prefix, []byte(`"mode":"diagnostic"`), []byte(`"mode":"ordinary"`), 1)
			id := uuid.NewV7()
			var pages []launcher.InspectionPage
			add := func(data []byte) {
				if len(data) > 0 {
					pages = append(pages, launcher.InspectionPage{QueryID: id, ThroughSequence: 4, Kind: "export", Mode: "ordinary", Rows: []launcher.TimelineRow{}, Next: true, Export: &launcher.InspectionExport{Ordinal: int64(len(pages)), Data: data}})
				}
			}
			add(prefix)
			split := len(tc.bad) - 4
			add(tc.bad[:split])
			add(tc.bad[split:])
			root := filepath.Join(t.TempDir(), "colony")
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			destination := filepath.Join(filepath.Dir(root), "rejected.jsonl")
			r := &runner{cfg: Config{Format: Log, ColonyRoot: root}}
			_, err := r.exportFile(context.Background(), exportPeer(t, pages), &inspectionCommand{export: launcher.InspectExport{Selector: launcher.ExportSelector{Kind: h.Selector.Kind, ID: h.Selector.ID}}, destination: destination}, nil)
			var failure interface{ InspectionCause() string }
			if !errors.As(err, &failure) || failure.InspectionCause() != "export_incomplete" {
				t.Fatalf("wrong refusal: %v", err)
			}
			written, e := os.ReadFile(destination)
			if e != nil {
				t.Fatal(e)
			}
			if !bytes.Equal(written, prefix) || bytes.Contains(written, []byte(sentinel)) {
				t.Fatal("unvalidated partial line reached file")
			}
			decoder := ledgerexport.NewDecoder(bytes.NewReader(written))
			for {
				_, e = decoder.Next()
				if e != nil {
					break
				}
			}
			if !errors.Is(e, ledgerexport.ErrIncomplete) {
				t.Fatalf("failed export appears complete: %v", e)
			}
		})
	}
}

func TestExportDestinationRefusesColonyAndPreservesExistingFile(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	root := filepath.Join(parent, "colony")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(root, "export.jsonl"), filepath.Join(root, "..", "colony", "nested.jsonl")} {
		_, err := exportDestination(path, root)
		var failure interface{ InspectionCause() string }
		if !errors.As(err, &failure) || failure.InspectionCause() != "export_inside_colony" {
			t.Fatalf("managed destination accepted: %v", err)
		}
	}
	destination := filepath.Join(parent, "existing.jsonl")
	const retained = "owner's existing evidence\n"
	if err := os.WriteFile(destination, []byte(retained), 0600); err != nil {
		t.Fatal(err)
	}
	r := &runner{cfg: Config{Format: Log, ColonyRoot: root}}
	_, err := r.exportFile(context.Background(), nil, &inspectionCommand{destination: destination}, nil)
	var failure interface{ InspectionCause() string }
	if !errors.As(err, &failure) || failure.InspectionCause() != "export_exists" {
		t.Fatalf("existing-file refusal: %v", err)
	}
	raw, err := os.ReadFile(destination)
	if err != nil || string(raw) != retained {
		t.Fatal("existing destination changed", err)
	}
}

func TestExportParserUsesPrintedSelectorsWithoutDestinationOnWire(t *testing.T) {
	t.Parallel()
	command := `{"selector":{"kind":"turn","id":"019a1700-0000-7000-8000-000000000002"},"bodies":[{"source_sequence":74,"artifact":"events"}],"out":"private-destination"}`
	selected, destination, err := parseExport(command)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(selected)
	if err != nil {
		t.Fatal(err)
	}
	if destination != "private-destination" || strings.Contains(string(raw), destination) {
		t.Fatal("destination crossed owner RPC boundary")
	}
	for _, bad := range []string{strings.Replace(command, `"artifact":"events"`, `"artifact":"diagnostic"`, 1), strings.Replace(command, `"source_sequence":74`, `"reference_index":0`, 1), strings.Replace(command, `"out":"private-destination"`, `"out":"one","out":"two"`, 1)} {
		if _, _, err = parseExport(bad); err == nil {
			t.Fatal("ambiguous/unsupported selector accepted")
		}
	}
}
