package terminal

import (
	"fmt"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

// Only the serial worker owns an unfinished lookup. The output runner gets
// a value snapshot of its target, never a pointer into the live message ring.
type inspectionCursor struct {
	id     uuid.UUID
	view   string
	origin message
	lookup *landingLookup
}

type inspectionReply struct {
	origin          message
	view            string
	data            any
	cache, keepLine bool
}

type lookupPending struct {
	id      uuid.UUID
	through int64
}

type landingLookup struct {
	request     uuid.UUID
	artifact    string
	localCauses uint64
	choices     []checkSource
	withheld    string
}

type checkSource struct {
	output              launcher.InspectOutput
	validation, attempt uuid.UUID
	name                string
}

// Cause returns the finish records themselves. Unlike a request ending or a
// sealed placeholder, each check finish identifies one validation attempt.
func (l *landingLookup) collect(page launcher.InspectionPage, origin message) {
	for _, row := range page.Rows {
		if row.RequestID != l.request || origin.failedRequest == (uuid.UUID{}) && origin.validation != (uuid.UUID{}) && row.ValidationID != origin.validation {
			continue
		}
		if row.Withheld != "" || row.Visibility == "sealed" && page.Mode == "ordinary" {
			l.withheld = row.Withheld
			if page.Mode == "ordinary" {
				l.withheld = "withheld_local_content"
			}
			continue
		}
		if row.AttemptID == (uuid.UUID{}) || row.ValidationID == (uuid.UUID{}) || row.Sequence <= 0 || row.Status == "passed" ||
			l.artifact == "diagnostic" && row.Execution != nil && row.Execution.DiagnosticSequence == 0 {
			continue
		}
		// Subrows of a record are consecutive, also across page boundaries.
		if len(l.choices) != 0 && l.choices[len(l.choices)-1].output.Sequence == row.Sequence {
			continue
		}
		l.choices = append(l.choices, checkSource{
			output:     launcher.InspectOutput{Sequence: row.Sequence, Artifact: l.artifact},
			validation: row.ValidationID, attempt: row.AttemptID, name: row.CheckName,
		})
	}
}

func (c checkSource) message(m message) message {
	m.output = c.output
	if m.validation != (uuid.UUID{}) && m.validation != c.validation {
		m.id("landing_validation", m.validation)
	}
	m.validation = c.validation
	m.id("attempt", c.attempt)
	return m
}

func (r *runner) outputChoices(m message, lookup landingLookup) {
	if lookup.withheld != "" {
		m.output.Artifact = lookup.artifact
		r.report(m, r.inspectionAdvice(lookup.withheld, r.messages.count+1, m))
	} else if len(lookup.choices) == 0 {
		r.report(m, fmt.Sprintf("No check output was found for this message. See /timeline @%d.", r.messages.count+1))
	}
	if len(lookup.choices) > 1 {
		r.report(m, "Several checks have output. Choose one:")
	}
	for _, choice := range lookup.choices {
		text := "Check " + quoteValue(choice.name) + ": " + r.outputFileCommand(r.messages.count+1, choice.output.Artifact)
		if r.cfg.Format == Log {
			text += fmt.Sprintf(" landing=%s source_sequence=%d artifact=%s", lookup.request, choice.output.Sequence, choice.output.Artifact)
		}
		r.report(choice.message(m), text)
	}
}
