package agents

import (
	"bytes"
	"errors"
	"unicode/utf8"
)

// TextObserver receives provisional decoded text, never provider metadata or
// arguments. An error closes presentation, not the independent billing stream.
type TextObserver func(string) error

var errTextCapture = errors.New("text capture refused")

// pinnedTextGate exists only inside Secret.WithBytes. Holding the possible
// prefix prevents a literal match split over any number of decoded callbacks
// from reaching a view before its last byte makes the match detectable.
type pinnedTextGate struct {
	services *Service
	value    []byte
	pending  []byte
	observe  TextObserver
	failed   bool
}

func (g *pinnedTextGate) text(text string) error {
	if g.failed {
		return errTextCapture
	}
	g.pending = append(g.pending, text...)
	keep := 0
	match := func(value []byte) bool {
		if len(value) != 0 && bytes.Contains(g.pending, value) {
			return true
		}
		n := min(len(g.pending), len(value)-1)
		for n > keep && !bytes.Equal(g.pending[len(g.pending)-n:], value[:n]) {
			n--
		}
		keep = max(n, keep)
		return false
	}
	if match(g.value) || g.services != nil && g.services.containsCredential(false, match) {
		g.failed = true
		clear(g.pending)
		g.pending = nil
		return errTextCapture
	}
	cut := len(g.pending) - keep
	for cut > 0 && cut < len(g.pending) && !utf8.RuneStart(g.pending[cut]) {
		cut--
	}
	return g.emit(cut)
}

func (g *pinnedTextGate) emit(n int) error {
	if n == 0 {
		return nil
	}
	if g.observe != nil {
		if err := g.observe(string(g.pending[:n])); err != nil {
			g.failed = true
			clear(g.pending)
			g.pending = nil
			return err
		}
	}
	remaining := copy(g.pending, g.pending[n:])
	clear(g.pending[remaining:])
	g.pending = g.pending[:remaining]
	return nil
}

func (g *pinnedTextGate) finish() error {
	if g.failed {
		return errTextCapture
	}
	return g.emit(len(g.pending))
}

func (g *pinnedTextGate) close() {
	clear(g.pending)
	g.pending = nil
	g.value = nil
}
