package setup

import (
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledgerexport"
)

// ProjectInspectionRecord is F3-150's sole inspection decoder. It discloses
// typed identities and operation tokens, never setup arguments or source values.
func ProjectInspectionRecord(record ledger.Record) (ledgerexport.Fact, []ledgerexport.Body, error) {
	fact := ledgerexport.Fact{Kind: record.Type}
	switch record.Type {
	case ledger.TypeRuntimeSetupApplied:
		p, err := ledger.DecodeRuntimeSetupApplied(record.Payload)
		if err != nil {
			return ledgerexport.Fact{}, nil, err
		}
		fact.Operation = p.Submission.Operation
		fact.Status = "applied"
		target := p.Submission.Target
		switch target.Kind {
		case "context":
			fact.ContextID = target.ID
			fact.AgentID = target.AgentID
		case "workspace":
			fact.WorkspaceID = target.ID
		}
		if args, ok := p.Submission.Arguments.(ledger.SetupContextArguments); ok {
			fact.RouteID = args.RouteID
			if args.TaskBinding != nil {
				fact.TaskID = args.TaskBinding.TaskID
				fact.AssignmentID = args.TaskBinding.AssignmentID
			}
		}
		if args, ok := p.Submission.Arguments.(ledger.SetupStartupArguments); ok {
			// Host settings can contain credential-source details. Never read them.
			for index, digest := range record.BodyRefs {
				if digest == args.SettingsSHA256 {
					return fact, []ledgerexport.Body{{Kind: "body", SourceSequence: record.Seq, ReferenceIndex: uint64(index), Storage: "body", SourceSHA256: digest.String(), SourceBytes: uint64(args.SettingsBytes), Status: "unsupported_body"}}, nil
				}
			}
		}
		return fact, nil, nil
	case ledger.TypeRuntimeSetupReceipt:
		p, err := ledger.DecodeRuntimeSetupReceipt(record.Payload)
		if err != nil {
			return ledgerexport.Fact{}, nil, err
		}
		fact.Status = p.Outcome
		return fact, nil, nil
	}
	return ledgerexport.Fact{}, nil, nil
}
