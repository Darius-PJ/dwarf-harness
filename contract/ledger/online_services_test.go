package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"uuid"
)

func TestOnlineServiceRecordsRoundTrip(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	const root = "testdata/f3/165"
	origin, turn := Origin{fid("a1"), fid("b1"), fid("d1")}, fid("68")
	service, binding := fid("71"), fid("72")
	object := func(data []byte) ObjectRef {
		t.Helper()
		ref := ObjectRef{sha256.Sum256(data), int64(len(data))}
		path := filepath.Join(root, "objects", ref.SHA256.String())
		if *update {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) || bytes.ContainsRune(got, '\r') {
			t.Fatalf("object %s differs or cannot be read: %v", path, err)
		}
		return ref
	}
	entry := func(revision int64, raw string) OnlineCatalogueEntry {
		t.Helper()
		_, digest, name, err := CanonicalOnlineDescriptor([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return OnlineCatalogueEntry{name, revision, digest, json.RawMessage(raw)}
	}
	// An observed change and restoration advance List only. Send's earlier
	// pin remains current, even after a fresh credential binding.
	list := entry(1, `{"name":"List","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true},"extra":[1.00,2e+3,{"z":2,"a":1}]}`)
	send := entry(1, `{"name":"Send","inputSchema":{"type":"object"}}`)
	catalogue := func(first OnlineCatalogueEntry) ObjectRef {
		t.Helper()
		p := OnlineCatalogue{1, service, []OnlineCatalogueEntry{first, send}}
		raw := mustEncode(p)
		decoded, err := DecodeOnlineCatalogue(raw)
		if err != nil || !bytes.Equal(mustEncode(decoded), raw) {
			t.Fatalf("catalogue did not round-trip: %v", err)
		}
		ref := object(raw)
		if digest, err := decoded.Digest(); err != nil || digest != ref.SHA256 {
			t.Fatalf("catalogue digest: %v", err)
		}
		return ref
	}
	initial := catalogue(list)
	changed := catalogue(entry(2, `{"name":"List","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}}`))
	list.Revision = 3
	restored := catalogue(list)
	if restored.SHA256 == initial.SHA256 {
		t.Fatal("restoration revived the old pin")
	}

	var groups []goldenCommit
	var seq int64
	add := func(group goldenCommit) int64 {
		group.header.EventTimeNS = 1793000800000000000 + seq
		groups = append(groups, group)
		seq += int64(len(group.drafts))
		return seq
	}
	draft := func(command uuid.UUID, actor string, o Origin, turnID uuid.UUID, typ string, p payload) Draft {
		return Draft{Type: typ, TypeVersion: 1, Actor: Actor(actor), AgentID: o.AgentID, ExecutionSessionID: o.SessionID,
			ContextID: o.ContextID, TurnID: turnID, OperationID: command, Payload: mustEncode(p)}
	}
	online := func(commit, command uuid.UUID, actor, operation string, args any) int64 {
		s := OnlineSubmission{Schema: 19, Actor: actor, Operation: operation, Arguments: args}
		if operation == "online.call" || operation == "online.end" {
			s.Origin, s.TurnID = origin, turn
		}
		digest := Digest(sha256.Sum256(mustEncode(s)))
		p := RuntimeOnlineServiceChanged{command, digest, s}
		var effect payload = p
		typ := TypeRuntimeOnlineServiceChanged
		switch operation {
		case "online.call":
			typ, effect = TypeRuntimeOnlineActionRequested, RuntimeOnlineActionRequested(p)
		case "online.end":
			typ, effect = TypeRuntimeOnlineActionEnded, RuntimeOnlineActionEnded(p)
		}
		return add(goldenCommit{header: CommitHeader{ColonyID: fid("60"), CommitID: commit}, drafts: []Draft{
			draft(command, actor, s.Origin, s.TurnID, TypeCommand, Command{command, digest}),
			draft(command, actor, s.Origin, s.TurnID, typ, effect),
		}})
	}
	journal := func(commit, command uuid.UUID, sub LoopSubmission, effect payload) int64 {
		digest := Digest(sha256.Sum256(mustEncode(sub)))
		receipt := RuntimeLoopReceipt{command, digest, sub, "applied", seq + 2}
		add(goldenCommit{header: CommitHeader{ColonyID: fid("60"), CommitID: commit}, drafts: []Draft{
			draft(command, sub.Actor, origin, turn, TypeCommand, Command{command, digest}),
			draft(command, "core", origin, turn, loopPayloadType(effect), effect),
			draft(command, sub.Actor, origin, turn, TypeRuntimeLoopReceipt, receipt),
		}})
		return receipt.EffectSequence
	}
	online(fid("c1"), fid("f1"), "owner", "online.connect", OnlineConnectArguments{
		ServiceID: service, Version: 1, Name: "Mail", Endpoint: "https://mail.example/mcp",
		Source: OnlineCredentialSource{"windows_credential_manager", "Example/Mail"}, BindingID: fid("70"), Catalogue: initial,
	})
	read := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: origin.AgentID, Action: "give", Right: "service_read",
		Service: ToolRightsService{service, initial.SHA256, "*"}}
	change := read
	change.Right, change.Service.Action = "service_change", send.Name
	give := func(commit, command, grant uuid.UUID, version int64, sub ToolRightsSubmission) {
		kind, ops, _ := ToolRightsBundle(sub.Right)
		issue := RuntimeGrantIssuedV2{grant, version - 1, version, ToolRightsGrantee{"agent", origin.AgentID}, ops, ToolRightsRegion{Kind: kind, Service: sub.Service}}
		add(toolRightsGroup(commit, command, version, sub, TypeRuntimeGrantIssued, issue))
	}
	give(fid("c2"), fid("f2"), fid("61"), 1, read)
	give(fid("c3"), fid("f3"), fid("62"), 2, change)
	online(fid("c4"), fid("f4"), "core", "online.catalogue", OnlineCatalogueArguments{service, 1, 2, "observe", changed})
	online(fid("c5"), fid("f5"), "owner", "online.catalogue", OnlineCatalogueArguments{service, 2, 3, "look", restored})
	online(fid("c6"), fid("f6"), "core", "online.bind", OnlineBindArguments{service, 3, 4, binding})

	args := `{"message":"hello"}`
	request := object(fmt.Appendf(nil, `{"schema":1,"tool_name":"service_call_v1","operation_schema":1,"operation":"service.change","arguments":{"schema":1,"service_id":%q,"action":"Send","kind":"change","revision":1,"descriptor_sha256":%q,"target":"Draft","arguments_json":%q}}`, service, send.DescriptorSHA256.String(), args))
	start := RuntimeToolStarted{ToolID: fid("69"), ParentTurnID: turn, AttemptID: fid("6a"), ProviderCallID: "sample-call",
		ToolName: "service_call_v1", ToolSchema: 1, RequestObject: request, RequestSHA256: request.SHA256, Operation: "service.change", EffectCommandID: fid("f8")}
	started := journal(fid("c7"), fid("f7"), LoopSubmission{6, "agent", origin, turn, "tool.begin", 0, LoopToolBeginArguments(start)}, start)
	call := OnlineCallArguments{ServiceID: service, ServiceVersion: 4, BindingID: binding, Action: send.Name, Kind: "change", Revision: send.Revision,
		CatalogueSHA256: initial.SHA256, DescriptorSHA256: send.DescriptorSHA256, GrantID: fid("62"), ToolID: start.ToolID,
		StartedSequence: started, RequestSHA256: request.SHA256, ArgumentsSHA256: sha256.Sum256([]byte(args)), Target: "Draft"}
	requested := online(fid("c8"), start.EffectCommandID, "agent", "online.call", call)
	response := object([]byte(`{"content":[{"type":"text","text":"sent"}]}`))
	ended := online(fid("c9"), fid("f9"), "core", "online.end", OnlineEndArguments{RequestSequence: requested, Outcome: "returned", ResponseKind: "tool_result", ResponseObject: &response, ElapsedMS: 23})
	result := object(fmt.Appendf(nil, `{"schema":1,"tool_id":%q,"status":"ok","data":{"trust":"untrusted_service","service_id":%q,"action":"Send","kind":"change","revision":1,"descriptor_sha256":%q,"outcome":"returned","retry":false,"truncated":false,"data":"sent"}}`, start.ToolID, service, send.DescriptorSHA256.String()))
	finish := RuntimeToolResult{ToolID: start.ToolID, StartedSequence: started, Outcome: "ok", ResultObject: result, EffectReceiptSequence: ended}
	journal(fid("ca"), fid("fa"), LoopSubmission{6, "core", origin, turn, "tool.result", 1, LoopToolResultArguments(finish)}, finish)
	take := read
	take.Action, take.Service = "take", ToolRightsService{ServiceID: service, Action: "List"}
	revoke := RuntimeGrantRevokedV2{2, 3, origin.AgentID, []ToolRightsMask{{fid("61"), []string{"service.read"}}}}
	add(toolRightsGroup(fid("cb"), fid("fb"), 3, take, TypeRuntimeGrantRevoked, revoke))
	online(fid("cc"), fid("fc"), "owner", "online.disconnect", OnlineDisconnectArguments{service, 4, 5})

	commits := roundTripToolRights(t, root+"/log", nil, groups...)
	for _, c := range commits {
		if len(c.Records) == 3 { // F3-160 grant or F3-15 journal
			continue
		}
		if len(c.Records) != 2 || c.Records[0].Type != TypeCommand {
			t.Fatalf("bad online group at %d", c.First)
		}
		cmd, err := DecodeCommand(c.Records[0].Payload)
		if err != nil {
			t.Fatal(err)
		}
		effect := c.Records[1]
		var record RuntimeOnlineServiceChanged
		var decoded payload
		switch effect.Type {
		case TypeRuntimeOnlineServiceChanged:
			record, err = DecodeRuntimeOnlineServiceChanged(effect.Payload)
			decoded = record
		case TypeRuntimeOnlineActionRequested:
			var p RuntimeOnlineActionRequested
			p, err = DecodeRuntimeOnlineActionRequested(effect.Payload)
			record, decoded = RuntimeOnlineServiceChanged(p), p
		case TypeRuntimeOnlineActionEnded:
			var p RuntimeOnlineActionEnded
			p, err = DecodeRuntimeOnlineActionEnded(effect.Payload)
			record, decoded = RuntimeOnlineServiceChanged(p), p
		default:
			t.Fatalf("unexpected type at %d: %s", c.Last, effect.Type)
		}
		if err != nil || !bytes.Equal(mustEncode(decoded), effect.Payload) || record.CommandID != cmd.CommandID || record.SubmissionSHA256 != cmd.SubmissionSHA256 {
			t.Fatalf("record at %d did not round-trip or bind its command: %v", c.Last, err)
		}
		again, err := DecodeOnlineSubmission(mustEncode(record.Submission))
		if err != nil || Digest(sha256.Sum256(mustEncode(again))) != cmd.SubmissionSHA256 {
			t.Fatalf("schema-19 preimage at %d: %v", c.Last, err)
		}
	}

	// Unsupported vocabulary stops a reader before digest comparison, but
	// a malformed member still wins. No new descriptor key may shadow one.
	future := bytes.Replace(commits[7].Records[1].Payload, []byte(`"change"`), []byte(`"future"`), 1)
	if _, err := DecodeRuntimeOnlineActionRequested(future); !errors.Is(err, ErrUnsupportedOnlineService) || errors.Is(err, ErrInvalid) {
		t.Errorf("future action kind: %v", err)
	}
	bad := bytes.Replace(future, []byte(`"revision":1`), []byte(`"revision":null`), 1)
	if _, err := DecodeRuntimeOnlineActionRequested(bad); !errors.Is(err, ErrInvalid) || errors.Is(err, ErrUnsupportedOnlineService) {
		t.Errorf("null revision: %v", err)
	}
	future = bytes.Replace(commits[0].Records[1].Payload, []byte(`"kind":"windows_credential_manager"`), []byte(`"kind":"future","method":3`), 1)
	if _, err := DecodeRuntimeOnlineServiceChanged(future); !errors.Is(err, ErrUnsupportedOnlineService) || errors.Is(err, ErrInvalid) {
		t.Errorf("future credential source: %v", err)
	}
	duplicate := bytes.Replace(list.Descriptor, []byte(`"readOnlyHint":true`), []byte(`"readOnlyHint":true,"readOnly\u0048int":false`), 1)
	if _, _, _, err := CanonicalOnlineDescriptor(duplicate); !errors.Is(err, ErrInvalid) {
		t.Errorf("ambiguous descriptor: %v", err)
	}
	change.Service.Action = "*"
	if _, err := change.Encode(); !errors.Is(err, ErrInvalid) {
		t.Errorf("bulk changing grant: %v", err)
	}
}
