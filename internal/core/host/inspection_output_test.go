package host

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

func TestInspectionRetainedOutputRPC(t *testing.T) {
	// The composition fixture binds a real process-environment Secret.
	ctx := context.Background()
	root, settings, binding := compositionFixture(t)
	h, failure := NewCandidate(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := h.Abort(); err != nil {
			t.Error(err)
		}
	})
	if failure = h.Start(ctx, Configuration{Load: func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error) {
		return settings, false, nil
	}}); failure != nil {
		t.Fatal(failure)
	}
	reader, err := ledger.OpenReaderWithCheckpoint(filepath.Join("..", "..", "..", "contract", "ledger", "testdata", "f2", "20", "log"), ledger.ReadOptions{Colony: uuid.MustParse("019a1700-0000-7000-8000-000000000001"), Through: 76, AllTypes: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var finish ledger.ValidationAttemptFinished
	for {
		commit, e := reader.Next()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		for _, record := range commit.Records {
			if record.Seq == 74 {
				finish, e = ledger.DecodeValidationAttemptFinished(record.Payload)
				if e != nil {
					t.Fatal(e)
				}
			}
		}
	}
	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}
	client := inspectionClient(t, h, root)
	defer client.Close()
	list, err := client.Sessions(ctx)
	views := list.Rows
	if err != nil || len(views) != 1 {
		t.Fatalf("fixture sessions: %v", err)
	}
	for _, sample := range []struct{ output, state string }{{"retained-rpc-output", "available"}, {"synthetic-host-test-only", "content_withheld"}} {
		body := `{"Action":"output","Output":"` + sample.output + `"}` + "\n"
		digest, size, e := h.composition.Store.PublishBody(ctx, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		finish.ValidationID, finish.AttemptID = uuid.NewV7(), uuid.NewV7()
		finish.Artifacts = []ledger.ValidationArtifact{{Kind: "events", SHA256: digest, Bytes: size, Complete: true}}
		payload, e := finish.Encode()
		if e != nil {
			t.Fatal(e)
		}
		_, e = h.composition.Store.Append(ctx, []ledger.Draft{{Type: ledger.TypeValidationAttemptFinished, TypeVersion: 1, Actor: ledger.ActorCore, AgentID: binding.AgentID, ExecutionSessionID: views[0].SessionID, ContextID: binding.ContextID, BodyRefs: []ledger.Digest{digest}, Payload: payload}})
		if e != nil {
			t.Fatal(e)
		}
		selection := launcher.InspectOutput{Sequence: int64(h.composition.Store.Durable()), Artifact: "events"}
		off := false
		if _, e = client.Diagnostic(ctx, &off); e != nil {
			t.Fatal(e)
		}
		ordinary, e := client.Output(ctx, selection, nil)
		if e != nil {
			t.Fatal(e)
		}
		if len(ordinary.Rows) != 1 || ordinary.Rows[0].Text != "" {
			t.Fatalf("ordinary RPC leaked body: %+v", ordinary)
		}
		on := true
		if _, e = client.Diagnostic(ctx, &on); e != nil {
			t.Fatal(e)
		}
		page, e := client.Output(ctx, selection, nil)
		if e != nil {
			t.Fatal(e)
		}
		if len(page.Rows) != 1 || page.Rows[0].Output.Availability != sample.state {
			t.Fatalf("wrong real RPC output state: %+v", page)
		}
		want := ""
		if sample.state == "available" {
			want = sample.output
		}
		if page.Rows[0].Text != want {
			t.Fatalf("wrong real RPC text: %+v", page)
		}
	}
}
