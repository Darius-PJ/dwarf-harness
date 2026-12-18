package inspection

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
)

type BodyStore interface {
	Store
	ReadBody(context.Context, ledger.Digest) ([]byte, error)
}

type outputState struct {
	store     BodyStore
	selection launcher.InspectOutput
	finish    *ledger.ValidationAttemptFinished
	row       launcher.TimelineRow
	sealed    bool
	cursor    validation.DiagnosticCursor
	skip      int64
}

func NewOutput(store BodyStore, selection launcher.InspectOutput, diagnostic bool, veto Veto) (*Query, error) {
	if selection.Sequence <= 0 || selection.Offset < 0 || !slices.Contains([]string{"diagnostic", "events", "stderr", "stdout"}, selection.Artifact) {
		return nil, fail("inspection_output_unsupported")
	}
	q, err := NewTimeline(store, launcher.InspectTimeline{}, diagnostic, veto)
	if err != nil {
		return nil, err
	}
	q.output = &outputState{store: store, selection: selection, skip: selection.Offset}
	return q, nil
}

func (q *Query) observeOutput(record ledger.Record, rows []launcher.TimelineRow) error {
	o := q.output
	if int64(record.Seq) == o.selection.Sequence {
		row := envelope(record)
		row.Kind = "output"
		switch record.Type {
		case ledger.TypeValidationAttemptFinished:
			finish, err := ledger.DecodeValidationAttemptFinished(record.Payload)
			if err != nil {
				return err
			}
			o.finish = &finish
			row.ValidationID, row.AttemptID, row.Status, row.Reason = finish.ValidationID, finish.AttemptID, finish.Outcome, finish.Reason
			_, sealed, err := q.validationAttempt(&row, finish.ValidationID, finish.AttemptID)
			if err != nil {
				return err
			}
			o.sealed = sealed
		case ledger.TypeValidationMidTurnCheckFinished:
			finish, err := ledger.DecodeValidationMidTurnCheckFinished(record.Payload)
			if err != nil {
				return err
			}
			o.finish = finish.Attempt
			if len(rows) > 0 {
				row = rows[0]
			}
			row.Kind = "output"
		default:
			return fail("inspection_output_unsupported")
		}
		if err := q.state.origins.attribute(&row); err != nil {
			return err
		}
		o.row = row
	}
	if o.finish != nil && record.Type == ledger.TypeValidationVisibilityChanged {
		v, err := ledger.DecodeValidationVisibilityChanged(record.Payload)
		if err != nil {
			return err
		}
		if v.ValidationID == o.row.ValidationID && slices.Contains(v.AttemptIDs, o.finish.AttemptID) {
			o.sealed = v.State != "released"
		}
	}
	return nil
}

func bodyFailure(err error) string {
	var collected *ledgerstore.BodyUnavailableError
	switch {
	case errors.As(err, &collected):
		return "artifact_unavailable"
	case errors.Is(err, ledgerstore.ErrBodyMissing):
		return "artifact_missing"
	case errors.Is(err, ledgerstore.ErrBodyCorrupt):
		return "artifact_corrupt"
	case errors.Is(err, ledger.ErrInvalid):
		return "unsupported_body"
	}
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.Code
	}
	return "inspection_read_failed"
}

func (q *Query) outputPage(ctx context.Context, page launcher.InspectionPage) (launcher.InspectionPage, error) {
	o := q.output
	if o.finish == nil {
		return page, fail("inspection_output_not_recorded")
	}
	row := o.row
	row.Output = &launcher.InspectionOutput{SourceSequence: o.selection.Sequence, Artifact: o.selection.Artifact, Availability: "recorded"}
	found := false
	for _, a := range o.finish.Artifacts {
		if a.Kind == o.selection.Artifact || o.selection.Artifact == "diagnostic" && (a.Kind == "events" || a.Kind == "stderr") {
			found = true
			row.Output.Bytes += a.Bytes
			if o.selection.Artifact != "diagnostic" {
				row.Output.SHA256 = launcher.Digest(a.SHA256.String())
			}
		}
	}
	code := ""
	switch {
	case !found:
		code = "not_recorded"
	case o.sealed && !q.diagnostic:
		code = "sealed"
	case !q.diagnostic:
		code = "withheld_local_content"
	}
	if code == "" {
		artifact := ""
		read := func(kind string) ([]byte, error) {
			artifact = kind
			for _, a := range o.finish.Artifacts {
				if a.Kind != kind {
					continue
				}
				body, err := o.store.ReadBody(ctx, a.SHA256)
				if err != nil {
					return nil, err
				}
				if int64(len(body)) != a.Bytes || ledger.Digest(sha256.Sum256(body)) != a.SHA256 {
					return nil, ledgerstore.ErrBodyCorrupt
				}
				if len(body) > 64<<20 {
					return nil, ledger.ErrInvalid
				}
				class := Text
				if kind == "events" {
					class = JSONLines
					if !a.Complete {
						class = CutJSONLines
					}
				}
				if q.veto == nil {
					return nil, fail("credential_guard_unavailable")
				}
				switch q.veto(class, body) {
				case Match:
					return nil, fail("content_withheld")
				case Undecodable:
					return nil, fail("unsupported_body")
				case GuardUnavailable:
					return nil, fail("credential_guard_unavailable")
				}
				return body, nil
			}
			return nil, fail("inspection_output_not_recorded")
		}
		fragment, err := validation.DiagnosticPage(*o.finish, o.selection.Artifact, o.cursor, read)
		if err != nil {
			code = bodyFailure(err)
			if code == "inspection_read_failed" {
				return page, fail(code)
			}
			if artifact != "" {
				row.Output.Artifact = artifact
			}
		} else {
			o.cursor = fragment.Cursor
			row.Text = fragment.Text
			row.TailBytes = int64(fragment.TailBytes)
			row.Output.Availability = "available"
			// Offset counts decoded UTF-8 bytes and may not split a rune.
			if o.skip > 0 {
				if o.skip >= int64(len(row.Text)) {
					o.skip -= int64(len(row.Text))
					row.Text = ""
				} else {
					if row.Text[o.skip]&0xc0 == 0x80 {
						return page, fail("inspection_invalid_selection")
					}
					row.Text = row.Text[o.skip:]
					o.skip = 0
				}
			}
			page.Next = fragment.Next
		}
	}
	if code != "" {
		row.Output.Availability = code
		row.Withheld = code
		if code == "sealed" {
			row = q.visibility(row, true)
			row.Output = &launcher.InspectionOutput{SourceSequence: o.selection.Sequence, Artifact: o.selection.Artifact, Availability: "sealed"}
		}
		page.Next = false
	}
	page.Rows = []launcher.TimelineRow{row}
	if !page.Next {
		if err := q.close(); err != nil {
			return page, err
		}
	}
	return page, nil
}
