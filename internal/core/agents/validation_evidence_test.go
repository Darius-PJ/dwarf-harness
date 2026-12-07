package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func TestValidationDisclosure(t *testing.T) {
	t.Parallel()
	f, commits := validationGoldenFixture(t)
	var selected ledger.ValidationEvidence
	var through uint64
	var artifactSource ledger.Record
	for _, commit := range commits {
		for _, record := range commit.Records {
			if record.Type == ledger.TypeValidationEvidence {
				e, err := ledger.DecodeValidationEvidence(record.Payload)
				if err != nil {
					t.Fatal(err)
				}
				if e.Subject.Kind == "generation" {
					selected, through = e, commit.Last
					for _, candidate := range commit.Records {
						if candidate.Type == ledger.TypeValidationAttemptFinished {
							artifactSource = candidate
						}
					}
					break
				}
			}
		}
		if through != 0 {
			break
		}
	}
	if through == 0 {
		t.Fatal("frozen generation result missing")
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.root, "log", ledger.SegmentName(1))
	lines := bytes.SplitAfter(readTestFile(t, path), []byte{'\n'})
	writeTestFile(t, path, bytes.Join(lines[:through], nil))
	var err error
	f.store, _, err = ledgerstore.Open(f.root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	f.service, _, err = Open(t.Context(), f.store, f.root, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	origin := f.service.p.validation.requests[selected.ValidationID].request.Origin
	foreign := createPrivate(t, f.service, Binding{AgentID: origin.AgentID, ContextID: origin.ContextID}, 171000)
	ids, err := f.service.initialIDs(t.Context(), &historyReadSet{}, foreign, false)
	if err != nil {
		t.Fatal(err)
	}
	view, err := f.service.validationStatus(t.Context(), ids, selected.ValidationID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Visibility != "sealed" || view.Gate != "" || view.Reason != "" || len(view.Checks) != 0 {
		t.Fatalf("foreign context saw a speculative verdict: %+v", view)
	}
	if len(artifactSource.BodyRefs) == 0 {
		t.Fatal("frozen generation has no retained artifact")
	}
	body, err := f.store.ReadBody(t.Context(), artifactSource.BodyRefs[0])
	if err != nil {
		t.Fatal(err)
	}
	artifact := ledger.ArtifactRef{SourceSequence: int64(artifactSource.Seq), SHA256: artifactSource.BodyRefs[0], Bytes: int64(len(body))}
	for _, binding := range []Binding{foreign, {AgentID: origin.AgentID, ContextID: origin.ContextID}} {
		data, err := f.service.ReadArtifact(t.Context(), binding, ArtifactLookup{Artifact: artifact, MaxBytes: artifact.Bytes})
		if !errors.Is(err, ErrDenied) || len(data) != 0 {
			t.Fatalf("sealed validation artifact escaped: bytes=%d err=%v", len(data), err)
		}
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{selected.ComparisonSHA256.String(), selected.BindingSHA256.String(), selected.CheckSHA256.String(), selected.Subject.Tree} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("foreign serialization exposed speculative identity %q", secret)
		}
	}
}
