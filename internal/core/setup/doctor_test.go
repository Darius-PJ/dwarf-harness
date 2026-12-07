package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func setupAuthority(t *testing.T, f *setupFixture, origin ledger.Binding, settings ledger.SetupContextArguments) {
	t.Helper()
	limits := ledger.Capacity{TurnSlots: 2, LocalSlots: 2, BufferBytes: 1 << 30, LocalUnits: 1000, MaxOperationBytes: 1 << 20}
	for _, scope := range []ledger.ScopeKey{{Kind: "colony"}, {Kind: "agent", ID: origin.AgentID}} {
		applyFor(t, f, reviewFor(t, f, "capacity configure", CapacityInput{Origin: origin, Scope: scope, Limits: limits}))
	}
	paid := []ledger.PaidScope{{Kind: "colony"}, {Kind: "agent", ID: origin.AgentID}, {Kind: "credential", ID: settings.CredentialScopeID}}
	for _, operation := range []string{"turn.start", "private.read", "private.write", "model.call"} {
		target := ledger.Resource{Kind: "context", Binding: origin, Scope: "context", Slots: []string{}}
		if operation == "private.read" || operation == "private.write" {
			target.Slots = []string{"continuation", "handoff", "memory", "transcript"}
		}
		class := "private"
		if operation == "model.call" {
			target = ledger.Resource{Kind: "external", ResourceKey: "paid-route/" + settings.RouteID.String()}
			class = "external"
		}
		id := uuid.NewV7()
		applyFor(t, f, reviewFor(t, f, "grant issue", GrantInput{Origin: origin, Spec: ledger.GrantIssueArguments{GrantID: id, Grantee: origin, Operations: []string{operation}, Resources: []ledger.Resource{target}, DataClass: class, Recipients: []ledger.Binding{origin}, Limits: limits, Lifetime: "until_revoked"}}))
		if operation == "model.call" {
			paid = append(paid, ledger.PaidScope{Kind: "grant", ID: id})
		}
	}
	target := ledger.Resource{Kind: "context", Binding: origin, Scope: "agent", Slots: []string{"instructions", "memory"}}
	applyFor(t, f, reviewFor(t, f, "grant issue", GrantInput{Origin: origin, Spec: ledger.GrantIssueArguments{GrantID: uuid.NewV7(), Grantee: origin, Operations: []string{"private.read"}, Resources: []ledger.Resource{target}, DataClass: "private", Recipients: []ledger.Binding{origin}, Limits: limits, Lifetime: "until_revoked"}}))
	for _, scope := range paid {
		applyFor(t, f, reviewFor(t, f, "spend set", SpendInput{Origin: origin, Scope: scope, Enabled: true, Mode: "finite", USD: "1.000000", PeriodKind: "lifetime"}))
	}
}

// Lock files are identity-preserving byte-range locks on Windows, not readable
// snapshot inputs while held. Every other file, including Git refs, is hashed.
func setupTree(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || entry.Name() == "lock" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out[rel] = sha256.Sum256(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSetupDoctorReadOnly(t *testing.T) {
	ctx := context.Background()
	f := newSetupFixture(t)
	checks, repo := checksFiles(t, f)
	applyFor(t, f, reviewFor(t, f, "checks set", checks))
	origin, doc := addAgent(t, f)
	var settings ledger.SetupContextArguments
	if err := decode(doc.Steps[1].Arguments, &settings); err != nil {
		t.Fatal(err)
	}
	source := "DWARF_DOCTOR_" + strings.ReplaceAll(uuid.NewV7().String(), "-", "_")
	const sentinel = "synthetic-doctor-secret-never-print"
	t.Setenv(source, sentinel)
	profile := syntheticProfile(t, time.Now().Add(24*time.Hour))
	applyFor(t, f, reviewFor(t, f, "route set", RouteInput{ContextID: origin.ContextID, Enabled: true, Profile: profile}))
	applyFor(t, f, reviewFor(t, f, "credential bind", CredentialInput{ContextID: origin.ContextID, Provider: "anthropic", SourceKind: "environment", SourceLocator: source}))
	setupAuthority(t, f, origin, settings)
	unusedRoute, unusedScope := uuid.NewV7(), uuid.NewV7()
	applyFor(t, f, reviewFor(t, f, "route set", RouteInput{Origin: origin, RouteID: unusedRoute, CredentialScopeID: unusedScope, Enabled: true, Profile: profile}))
	applyFor(t, f, reviewFor(t, f, "credential bind", CredentialInput{Origin: origin, ScopeID: unusedScope, Provider: "anthropic", SourceKind: "environment", SourceLocator: source}))
	applyFor(t, f, reviewFor(t, f, "spend set", SpendInput{Origin: origin, Scope: ledger.PaidScope{Kind: "credential", ID: unusedScope}, Enabled: true, Mode: "unlimited", PeriodKind: "lifetime"}))
	through := f.services.Store.Durable()
	f.close(t)
	beforeColony, beforeRepo := setupTree(t, f.dir), setupTree(t, repo)
	report := Doctor(ctx, f.dir, time.Now())
	if report.Status != "sound" || report.ThroughSequence != through {
		t.Fatalf("doctor: %+v", report)
	}
	for _, target := range []uuid.UUID{origin.AgentID, origin.ContextID, settings.RouteID, settings.CredentialScopeID, unusedRoute, unusedScope, checks.Workspaces[0].WorkspaceID} {
		found := false
		for _, finding := range report.Findings {
			if finding.TargetID == target {
				found = true
			}
		}
		if !found {
			t.Fatalf("doctor omitted %s", target)
		}
	}
	if bytes.Contains(inputBytes(t, report), []byte(sentinel)) || bytes.Contains(inputBytes(t, report), []byte(source)) {
		t.Fatal("doctor exposed credential information")
	}
	if !reflect.DeepEqual(beforeColony, setupTree(t, f.dir)) || !reflect.DeepEqual(beforeRepo, setupTree(t, repo)) {
		t.Fatal("doctor changed colony or repository")
	}
	inspection, _, err := ledgerstore.InspectColony(f.dir, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	reader, err := ledger.OpenReader(inspection.LogDir(), ledger.ReadOptions{Colony: inspection.Colony(), Through: inspection.Durable(), AllTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	for {
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, record := range commit.Records {
			if record.Type == ledger.TypeRuntimePaidReserved || record.Type == ledger.TypeRuntimePaidDispatchIntent {
				t.Fatal("doctor admitted a paid call")
			}
		}
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	held := Doctor(ctx, f.dir, time.Now())
	if held.Status == "sound" {
		t.Fatal("held colony reported sound")
	}
	found, blocked := false, 0
	for _, finding := range held.Findings {
		if finding.Code == "colony_in_use" {
			found = true
		}
		if finding.Severity == "not_run" {
			blocked++
		}
	}
	if !found || blocked != 6 {
		t.Fatalf("held report: %+v", held)
	}
	if _, _, err := ledgerstore.InspectColony(f.dir, ledger.Defined()); !errors.Is(err, ledgerstore.ErrLocked) {
		t.Fatalf("doctor released someone else's lock: %v", err)
	}
	if err := inspection.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv(source); err != nil {
		t.Fatal(err)
	}
	missing := Doctor(ctx, f.dir, time.Now())
	found = false
	for _, finding := range missing.Findings {
		if finding.TargetID == unusedScope && finding.Code == "credential_missing" && finding.FixCommand == "credential bind" {
			found = true
		}
	}
	if missing.Status == "sound" || !found {
		t.Fatalf("missing unused source: %+v", missing)
	}
	if !reflect.DeepEqual(beforeColony, setupTree(t, f.dir)) {
		t.Fatal("missing-source doctor repaired colony")
	}
	if err := os.Setenv(source, sentinel); err != nil {
		t.Fatal(err)
	}
	// Remove one exact retained defining body without altering log bytes.
	digest := ledger.Digest(sha256.Sum256([]byte("module example.test/unit\n\ngo 1.27\n")))
	bodyPath := ""
	if err := filepath.WalkDir(filepath.Join(f.dir, "bodies"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if ledger.Digest(sha256.Sum256(raw)) == digest {
			bodyPath = path
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if bodyPath == "" {
		t.Fatal("retained defining body not found")
	}
	if err := os.Remove(bodyPath); err != nil {
		t.Fatal(err)
	}
	damaged := setupTree(t, f.dir)
	missing = Doctor(ctx, f.dir, time.Now())
	found = false
	for _, finding := range missing.Findings {
		if finding.TargetID == checks.Workspaces[0].WorkspaceID && finding.Code == "check_artifact_invalid" && finding.FixCommand == "checks set" {
			found = true
		}
	}
	if missing.Status == "sound" || !found || !reflect.DeepEqual(damaged, setupTree(t, f.dir)) {
		t.Fatalf("missing check body: %+v", missing)
	}
}
