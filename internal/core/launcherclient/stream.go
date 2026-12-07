package launcherclient

import (
	"context"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

type textStream struct {
	client *Client
	owner  *view
	id     uuid.UUID
	high   uint64
	deltas chan session.TextDelta
	ended  bool
	err    error
}

func (s *textStream) endLocked(err error) {
	if !s.ended {
		s.ended, s.err = true, err
		close(s.deltas)
	}
}
func (s *textStream) deltaLocked(delta launcher.TextDelta) {
	if s.ended {
		return
	}
	if uint64(delta.Index) != s.high+1 {
		s.endLocked(session.ErrReattachRequired)
		return
	}
	select {
	case s.deltas <- session.TextDelta{Index: uint64(delta.Index), Text: delta.Text}:
		s.high++
	default:
		s.endLocked(session.ErrReattachRequired)
	}
}
func (v *view) LiveText(ctx context.Context, turn uuid.UUID) (session.TextSnapshot, *session.TextSubscription, error) {
	call, err := v.request(ctx, launcher.Request{Operation: "text.attach", Binding: &v.first, Arguments: launcher.TextAttach{TurnID: turn}})
	if err != nil {
		return session.TextSnapshot{}, nil, err
	}
	first := call.parts[0].Result.(launcher.TextSnapshotPart)
	var text strings.Builder
	text.WriteString(first.Text)
	for _, part := range call.parts[1:] {
		text.WriteString(part.Result.(launcher.TextPart).Text)
	}
	out := session.TextSnapshot{Text: text.String(), DeltaHighWater: uint64(first.DeltaHighWater), State: first.State}
	if first.FinalMessageObject != nil {
		digest, err := ledger.ParseDigest(string(first.FinalMessageObject.SHA256))
		if err != nil {
			return out, nil, launcher.ErrProtocol
		}
		out.FinalMessageObject = &ledger.ObjectRef{SHA256: digest, Bytes: first.FinalMessageObject.Bytes}
	}
	stream := call.stream
	if stream == nil {
		return out, nil, nil
	}
	subscription := session.NewTextSubscription(stream.deltas, func() {
		v.client.mu.Lock()
		stream.endLocked(session.ErrClosed)
		v.client.mu.Unlock()
		if v.ctx.Err() == nil {
			go func() {
				_, _ = v.request(context.Background(), launcher.Request{Operation: "text.close", Binding: &v.first, Arguments: launcher.TextClose{SubscriptionID: stream.id}})
			}()
		}
	}, func() error {
		v.client.mu.Lock()
		defer v.client.mu.Unlock()
		return stream.err
	})
	return out, subscription, nil
}
func (v *view) FinalText(ctx context.Context, turn uuid.UUID) (string, error) {
	call, err := v.request(ctx, launcher.Request{Operation: "text.final", Binding: &v.first, Arguments: launcher.TextFinal{TurnID: turn}})
	if err != nil {
		return "", err
	}
	var text strings.Builder
	for _, part := range call.parts {
		text.WriteString(part.Result.(launcher.TextPart).Text)
	}
	return text.String(), nil
}
