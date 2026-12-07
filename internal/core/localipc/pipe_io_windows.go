package localipc

import (
	"errors"
	"io"
	"os"
	"runtime"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// Connected pipes do not use os.File: Go's Windows poll.FD updates one offset
// under separate read and write locks, even though pipes never use that offset.
// Each direction here owns one event and retires its pinned OVERLAPPED before
// returning or releasing its buffer. The handle is never attached to an IOCP.
type pipeStream struct {
	mu       sync.Mutex
	handle   windows.Handle
	closed   bool
	reader   pipeDirection
	writer   pipeDirection
	listener *pipeListener
	once     sync.Once
	err      error
}

type pipeDirection struct {
	mu    sync.Mutex
	event windows.Handle
	// The stream mutex protects the following operation and deadline state.
	pending  *windows.Overlapped
	deadline time.Time
	timer    *time.Timer
	expired  bool
}

func newPipeStream(h windows.Handle) (*pipeStream, error) {
	kind, err := windows.GetFileType(h)
	if err != nil || kind != windows.FILE_TYPE_PIPE {
		return nil, errors.Join(ErrUnsupported, windows.CloseHandle(h))
	}
	readEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, errors.Join(err, windows.CloseHandle(h))
	}
	writeEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, errors.Join(err, windows.CloseHandle(readEvent), windows.CloseHandle(h))
	}
	return &pipeStream{handle: h, reader: pipeDirection{event: readEvent}, writer: pipeDirection{event: writeEvent}}, nil
}

func (s *pipeStream) Read(p []byte) (int, error)  { return s.transfer(&s.reader, p, true) }
func (s *pipeStream) Write(p []byte) (int, error) { return s.transfer(&s.writer, p, false) }

func (s *pipeStream) transfer(d *pipeDirection, p []byte, read bool) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, os.ErrClosed
	}
	if !d.deadline.IsZero() && !time.Now().Before(d.deadline) {
		s.mu.Unlock()
		return 0, os.ErrDeadlineExceeded
	}
	if len(p) == 0 {
		s.mu.Unlock()
		return 0, nil
	}
	if err := windows.ResetEvent(d.event); err != nil {
		s.mu.Unlock()
		return 0, err
	}
	ov := &windows.Overlapped{HEvent: d.event}
	var pin runtime.Pinner
	pin.Pin(ov)
	pin.Pin(&p[0])
	defer pin.Unpin()
	var n uint32
	d.pending, d.expired = ov, false
	var err error
	if read {
		err = windows.ReadFile(s.handle, p, &n, ov)
	} else {
		err = windows.WriteFile(s.handle, p, &n, ov)
	}
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		s.armDeadlineLocked(d)
		s.mu.Unlock()
		for {
			err = windows.GetOverlappedResult(s.handle, ov, &n, true)
			if !errors.Is(err, windows.ERROR_IO_INCOMPLETE) {
				break
			}
		}
		s.mu.Lock()
	}
	d.pending = nil
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	closed, expired := s.closed, d.expired
	s.mu.Unlock()
	if errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
		if closed {
			err = os.ErrClosed
		} else if expired {
			err = os.ErrDeadlineExceeded
		}
	}
	if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_NO_DATA) {
		err = io.EOF
	}
	return int(n), err
}

func (s *pipeStream) armDeadlineLocked(d *pipeDirection) {
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	if d.pending == nil || d.deadline.IsZero() {
		return
	}
	ov, deadline := d.pending, d.deadline
	d.timer = time.AfterFunc(time.Until(deadline), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// A stopped timer may already be waiting for the mutex. It may not
		// cancel a later operation, or an operation whose deadline moved.
		if d.pending == ov && d.deadline.Equal(deadline) && !time.Now().Before(deadline) {
			d.expired = true
			_ = windows.CancelIoEx(s.handle, ov)
		}
	})
}

func (s *pipeStream) setDeadline(d *pipeDirection, deadline time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return os.ErrClosed
	}
	d.deadline = deadline
	s.armDeadlineLocked(d)
	return nil
}
func (s *pipeStream) SetReadDeadline(t time.Time) error  { return s.setDeadline(&s.reader, t) }
func (s *pipeStream) SetWriteDeadline(t time.Time) error { return s.setDeadline(&s.writer, t) }

func (s *pipeStream) control(fn func(uintptr)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return os.ErrClosed
	}
	fn(uintptr(s.handle))
	return nil
}

func (s *pipeStream) Close() error {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		for _, d := range []*pipeDirection{&s.reader, &s.writer} {
			if d.pending != nil {
				if err := windows.CancelIoEx(s.handle, d.pending); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
					s.err = errors.Join(s.err, err)
				}
			}
		}
		s.mu.Unlock()
		// Each active transfer retires its operation before releasing this
		// direction lock. New transfers see closed and submit nothing.
		s.reader.mu.Lock()
		s.writer.mu.Lock()
		s.err = errors.Join(s.err, windows.CloseHandle(s.handle), windows.CloseHandle(s.reader.event), windows.CloseHandle(s.writer.event))
		s.writer.mu.Unlock()
		s.reader.mu.Unlock()
		if s.listener != nil {
			s.listener.mu.Lock()
			delete(s.listener.connections, s)
			s.listener.mu.Unlock()
		}
	})
	return s.err
}
