package terminal

import (
	"bytes"
	"strings"
	"testing"
	"uuid"
)

func TestTerminalNameSelection(t *testing.T) {
	t.Parallel()
	first := uuid.MustParse("01000000-0000-7000-8000-000000000001")
	second := uuid.MustParse("01000000-0000-7000-8000-000000000002")
	spaced := uuid.NewV7()
	a := Agent{AgentID: uuid.NewV7(), Name: "Scout", Contexts: []Context{
		{ContextID: second, Title: "Work"},
		{ContextID: spaced, Title: "Read  sources/notes "},
		{ContextID: first, Title: "Work"},
	}}
	var output bytes.Buffer
	r := runner{
		cfg:        Config{Format: Log, Output: &output},
		connection: &connectionState{Connection: Connection{Agents: []Agent{a}}},
		agents:     map[uuid.UUID]*Agent{a.AgentID: &a},
		owners:     map[uuid.UUID]uuid.UUID{},
		titles:     map[uuid.UUID]string{},
	}
	for _, c := range a.Contexts {
		r.owners[c.ContextID], r.titles[c.ContextID] = a.AgentID, c.Title
	}
	r.indexTitles(&a)
	r.line("/context   scout/Read  sources/notes ")
	if r.selected.context != spaced {
		t.Fatalf("spaced title: %s", output.String())
	}
	r.line("/context Scout/Work (2)")
	if r.selected.context != second {
		t.Fatalf("second context in ID order: %s", output.String())
	}
	output.Reset()
	r.line("/status Scout/Work")
	if len(r.pending) != 0 || !strings.Contains(output.String(), "Scout/Work (1)") || !strings.Contains(output.String(), "Scout/Work (2)") {
		t.Fatalf("ambiguous selector sent work or omitted its choices: %s", output.String())
	}
}
