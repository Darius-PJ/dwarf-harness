package agents

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const (
	promotionBarrierTimeout = 8 * time.Minute
	promotionStateTimeout   = 10 * time.Minute
)

func promotionWaitSignal(t *testing.T, signal <-chan struct{}, label string, timeout time.Duration) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(timeout):
		t.Fatalf("promotion %s barrier timed out after %s", label, timeout)
	case <-t.Context().Done():
		t.Fatalf("promotion %s barrier: %v", label, t.Context().Err())
	}
}

// The check can only communicate inside its own disposable working copy.
// Its test fixture is the only writer of the arrival marker. A trailing NUL
// distinguishes a whole message from a file still being written.
const promotionHeld = `package check
import("os";"testing";"time")
func TestRequired(t *testing.T){
 raw,e:=os.ReadFile("subject.go");if e!=nil{t.Fatal(e)}
 if e=os.WriteFile("check.arrived",append(raw,0),0600);e!=nil{t.Fatal(e)}
 for {
  msg,err:=os.ReadFile("check.reply")
  if err==nil && len(msg)>0 && msg[len(msg)-1]==0 {
   if len(msg)>1 { t.Fatal(string(msg[:len(msg)-1])) }
   return
  }
  time.Sleep(20*time.Millisecond)
 }
}
`

type promotionWorkBarrier struct {
	calls   chan promotionCheckCall
	workers sync.WaitGroup
	seen    map[string]bool
}

func promotionCheckBarrier(t *testing.T) (string, *promotionWorkBarrier) {
	t.Helper()
	b := &promotionWorkBarrier{calls: make(chan promotionCheckCall, 1), seen: make(map[string]bool)}
	t.Cleanup(b.workers.Wait)
	return promotionHeld, b
}

// These fixtures have one lane, and ask for exactly one arrival at a time.
// A cancelled check may never receive a reply. Its worker exits with the test.
func (b *promotionWorkBarrier) start(t *testing.T, root string) {
	t.Helper()
	b.workers.Add(1)
	go func() {
		defer b.workers.Done()
		ctx, cancel := context.WithTimeout(t.Context(), promotionBarrierTimeout)
		defer cancel()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			paths, err := filepath.Glob(filepath.Join(root, "validation", "runs", "v*", "n", "runs", "*", "work", "s", "check.arrived"))
			if err != nil {
				b.calls <- promotionCheckCall{err: err}
				return
			}
			for _, path := range paths {
				if b.seen[path] {
					continue
				}
				raw, err := os.ReadFile(path)
				if err != nil || len(raw) == 0 || raw[len(raw)-1] != 0 {
					continue
				}
				b.seen[path] = true
				call := promotionCheckCall{source: string(raw[:len(raw)-1]), reply: make(chan string, 1)}
				b.calls <- call
				select {
				case <-ctx.Done():
				case reply := <-call.reply:
					err := os.WriteFile(filepath.Join(filepath.Dir(path), "check.reply"), append([]byte(reply), 0), 0600)
					if err != nil && !os.IsNotExist(err) {
						t.Errorf("promotion reply: %v", err)
					}
				}
				return
			}
		}
	}()
}

func (b *promotionWorkBarrier) respond(t *testing.T, root, reply string) {
	t.Helper()
	b.start(t, root)
	select {
	case call := <-b.calls:
		if call.err != nil {
			t.Fatal(call.err)
		}
		call.reply <- reply
	case <-time.After(promotionBarrierTimeout):
		t.Fatal("reproduction did not reach the work-copy barrier")
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
}
