package agents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
	"uuid"

	"golang.org/x/sys/windows"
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

func promotionDrainAck(pipe windows.Handle, ack <-chan error) error {
	_ = windows.CancelIoEx(pipe, nil)
	select {
	case err := <-ack:
		return err
	case <-time.After(promotionBarrierTimeout):
		return errors.New("promotion pipe acknowledgement cleanup barrier timed out")
	}
}

type promotionPipeBarrier struct {
	mu          sync.Mutex
	workers     sync.WaitGroup
	ctx         context.Context
	stop        windows.Handle
	path        *uint16
	next        windows.Handle
	closed      bool
	calls       chan promotionCheckCall
	states      map[int]string
	started     int
	replies     int
	closedPipes int
}

func (b *promotionPipeBarrier) snapshot() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return fmt.Sprintf("started=%d replies=%d closed=%d states=%v", b.started, b.replies, b.closedPipes, b.states)
}

func (b *promotionPipeBarrier) create() (windows.Handle, error) {
	return windows.CreateNamedPipe(b.path, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED, windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS, windows.PIPE_UNLIMITED_INSTANCES, 4096, 4096, 0, nil)
}

func (b *promotionPipeBarrier) report(t *testing.T, err error) {
	if err == nil || b.ctx.Err() != nil || errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_NO_DATA) {
		return
	}
	select {
	case b.calls <- promotionCheckCall{err: err}:
	default:
		t.Errorf("promotion pipe error queue full: %v", err)
	}
}

// An unconnected instance is available to the child immediately, but the
// deadline starts only when the test asks for this check's barrier.
func (b *promotionPipeBarrier) start(t *testing.T) {
	t.Helper()
	b.mu.Lock()
	if b.closed || b.next == 0 {
		b.mu.Unlock()
		t.Fatal("promotion pipe barrier has no available instance")
	}
	pipe := b.next
	b.next = 0
	b.started++
	id := b.started
	b.states[id] = "connecting"
	b.workers.Add(1)
	b.mu.Unlock()
	observe := func(phase string) {
		b.mu.Lock()
		b.states[id] = phase
		if phase == "released" {
			b.replies++
		}
		if phase == "closed" {
			b.closedPipes++
		}
		b.mu.Unlock()
	}
	go func() {
		defer b.workers.Done()
		defer windows.CloseHandle(pipe)
		defer observe("closed")
		_, err := promotionPipeOperation(pipe, b.stop, "connect", func(overlapped *windows.Overlapped, _ *uint32) error {
			err := windows.ConnectNamedPipe(pipe, overlapped)
			if errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
				return nil
			}
			return err
		})
		if err != nil {
			b.report(t, err)
			return
		}
		next, err := b.create()
		if err != nil {
			b.report(t, err)
			return
		}
		b.mu.Lock()
		if b.closed {
			windows.CloseHandle(next)
			b.mu.Unlock()
			return
		}
		b.next = next
		b.mu.Unlock()
		b.report(t, promotionServePipe(b.ctx, pipe, b.stop, b.calls, observe))
	}()
}

// The harness uses native overlapped I/O; the checked source needs only os,
// io and testing, all present in the existing pinned toolchain's closure.
func promotionCheckBarrier(t *testing.T) (string, *promotionPipeBarrier) {
	t.Helper()
	name := `\\.\pipe\dwarf-promotion-` + uuid.NewV7().String()
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	barrier := &promotionPipeBarrier{ctx: ctx, stop: stop, path: path, calls: make(chan promotionCheckCall, 16), states: map[int]string{}}
	barrier.next, err = barrier.create()
	if err != nil {
		cancel()
		windows.CloseHandle(stop)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		barrier.mu.Lock()
		barrier.closed = true
		cancel()
		if err := windows.SetEvent(stop); err != nil {
			t.Error(err)
		}
		if barrier.next != 0 {
			windows.CloseHandle(barrier.next)
			barrier.next = 0
		}
		barrier.mu.Unlock()
		done := make(chan struct{})
		go func() { barrier.workers.Wait(); close(done) }()
		select {
		case <-done:
			windows.CloseHandle(stop)
		case <-time.After(promotionBarrierTimeout):
			t.Error("promotion named-pipe cleanup barrier timed out")
		}
	})
	source := fmt.Sprintf("package check\nimport(\"io\";\"os\";\"testing\")\nfunc TestRequired(t *testing.T){raw,e:=os.ReadFile(\"subject.go\");if e!=nil{t.Fatal(e)};f,e:=os.OpenFile(%q,os.O_RDWR,0);if e!=nil{t.Fatal(e)};defer f.Close();if _,e=f.Write(append(raw,0));e!=nil{t.Fatal(e)};var size [1]byte;if _,e=io.ReadFull(f,size[:]);e!=nil{t.Fatal(e)};reply:=make([]byte,int(size[0]));if _,e=io.ReadFull(f,reply);e!=nil{t.Fatal(e)};if _,e=f.Write([]byte{1});e!=nil{t.Fatal(e)};if string(reply)!=\"ok\"{t.Fatal(string(reply))}}\n", name)
	return source, barrier
}

func promotionPipeOperation(pipe, stop windows.Handle, label string, start func(*windows.Overlapped, *uint32) error) (uint32, error) {
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(event)
	overlapped := windows.Overlapped{HEvent: event}
	var count uint32
	err = start(&overlapped, &count)
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return count, err
	}
	which, waitErr := windows.WaitForMultipleObjects([]windows.Handle{event, stop}, false, uint32(promotionBarrierTimeout.Milliseconds()))
	if waitErr != nil || which != windows.WAIT_OBJECT_0 {
		_ = windows.CancelIoEx(pipe, &overlapped)
		// Drain the cancelled operation before releasing its OVERLAPPED or
		// buffer. Its event is still bounded even during fixture cleanup.
		closed, closeErr := windows.WaitForSingleObject(event, uint32(promotionBarrierTimeout.Milliseconds()))
		if closeErr != nil || closed != windows.WAIT_OBJECT_0 {
			return 0, fmt.Errorf("promotion pipe %s cancellation barrier: event=%d error=%v", label, closed, closeErr)
		}
		if which == windows.WAIT_OBJECT_0+1 {
			return 0, context.Canceled
		}
		return 0, fmt.Errorf("promotion pipe %s barrier timed out: event=%d error=%v", label, which, waitErr)
	}
	err = windows.GetOverlappedResult(pipe, &overlapped, &count, false)
	return count, err
}

func promotionServePipe(parent context.Context, pipe, stop windows.Handle, calls chan<- promotionCheckCall, observe func(string)) error {
	ctx, cancel := context.WithTimeout(parent, promotionBarrierTimeout)
	defer cancel()
	observe("reading")
	var source []byte
	for {
		buffer := make([]byte, 4096)
		count, err := promotionPipeOperation(pipe, stop, "subject read", func(o *windows.Overlapped, n *uint32) error { return windows.ReadFile(pipe, buffer, n, o) })
		if err != nil {
			return err
		}
		source = append(source, buffer[:count]...)
		if len(source) > 4096 {
			return errors.New("promotion pipe subject exceeded its barrier bound")
		}
		if end := bytes.IndexByte(source, 0); end >= 0 {
			source = source[:end]
			break
		}
	}
	observe("held")
	call := promotionCheckCall{source: string(source), reply: make(chan string, 1)}
	select {
	case calls <- call:
	case <-ctx.Done():
		return fmt.Errorf("promotion pipe arrival barrier: %w", ctx.Err())
	}
	// A pending read detects the killed check as well as its normal ack, so a
	// cancellation never strands a server waiting for an owner's reply.
	ack := make(chan error, 1)
	go func() {
		var data [1]byte
		_, err := promotionPipeOperation(pipe, stop, "check acknowledgement", func(o *windows.Overlapped, n *uint32) error { return windows.ReadFile(pipe, data[:], n, o) })
		ack <- err
	}()
	var reply string
	select {
	case reply = <-call.reply:
	case err := <-ack:
		return err
	case <-ctx.Done():
		return errors.Join(promotionDrainAck(pipe, ack), fmt.Errorf("promotion pipe reply barrier: %w", ctx.Err()))
	}
	observe("released")
	if reply == "" {
		reply = "ok"
	}
	if len(reply) > 255 {
		return errors.Join(promotionDrainAck(pipe, ack), errors.New("promotion pipe reply exceeded its barrier bound"))
	}
	message := append([]byte{byte(len(reply))}, reply...)
	_, err := promotionPipeOperation(pipe, stop, "check reply", func(o *windows.Overlapped, n *uint32) error { return windows.WriteFile(pipe, message, n, o) })
	if err != nil {
		_ = windows.CancelIoEx(pipe, nil)
	}
	select {
	case ackErr := <-ack:
		return errors.Join(err, ackErr)
	case <-ctx.Done():
		return errors.Join(promotionDrainAck(pipe, ack), fmt.Errorf("promotion pipe acknowledgement barrier: %w", ctx.Err()))
	}
}
