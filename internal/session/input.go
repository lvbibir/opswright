package session

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// ErrInputBusy means another whole input write is still in progress. Input is
// refused rather than queued, so the UI never waits for a blocked writer's lock.
var ErrInputBusy = errors.New("session: input write in progress")

// CaptureInput binds input to the current connection. A later reconnect never
// redirects these writes to a different shell. Writes may block on remote flow
// control, so callers on the UI thread must write in a background goroutine.
func (s *Session) CaptureInput() (io.Writer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.State != Connected || s.stdin == nil {
		return nil, errors.New("session: not connected")
	}
	return s.stdin, nil
}

type serializedInput struct {
	io.WriteCloser
	// reply, when set, takes what the terminal and the login answer
	// instead of WriteCloser, which treats input as typed.
	reply io.Writer
	// mu is held for the whole of each write to the shell.
	mu sync.Mutex
	// queued is the input Send has taken that a goroutine, holding mu
	// while draining, has yet to write.
	qmu      sync.Mutex
	queued   []byte
	draining bool
	// enters, when set, counts the input that holds an Enter (Enters).
	enters *atomic.Uint64
	// inAt, when set, is when user-initiated input last went to the
	// shell, in Unix nanoseconds (LastInput). userSeq counts user input
	// queued; drain updates inAt once that input is written.
	inAt    *atomic.Int64
	userSeq uint64
	// onUser, when set, hears that the user sent or wrote input: a manual
	// elevation stops waiting for su's prompt when the user takes over.
	onUser func()
}

// entered counts p when it holds an Enter: a command run, maybe a cd.
func (w *serializedInput) entered(p []byte) {
	if w.enters != nil && bytes.IndexByte(p, '\r') >= 0 {
		w.enters.Add(1)
	}
}

// Enters is how many times input holding an Enter went to the shell, on
// any connect: a following Files pane reads the directory again soon
// after it changes.
func (s *Session) Enters() uint64 { return s.enters.Load() }

// LastInput is when user-initiated input last went to the shell, on any
// connect, or the zero Time before any. Terminal replies, automatic
// shell entry commands and anti-idle input do not count.
func (s *Session) LastInput() time.Time {
	ns := s.inAt.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// send queues p behind the input still being written, in order, and
// returns at once, so a stalled connection never holds up the UI thread.
// It refuses input while a whole write (Write) is in progress.
func (w *serializedInput) send(p []byte) error {
	if len(p) > 0 && w.onUser != nil {
		w.onUser()
	}
	return w.enqueue(p, inputUser)
}

// sendInternal queues automatic session input (such as enterShell)
// without counting it as the user's input.
func (w *serializedInput) sendInternal(p []byte) error { return w.enqueue(p, inputInternal) }

// sendIdle queues anti-idle input, which counts as nothing at all: not
// an Enter (Enters), nor the user's input (LastInput).
func (w *serializedInput) sendIdle(p []byte) error { return w.enqueue(p, inputIdle) }

// inputKind is who queued input, which decides what it counts as.
type inputKind int

const (
	inputUser inputKind = iota
	inputInternal
	inputIdle
)

func (w *serializedInput) enqueue(p []byte, kind inputKind) error {
	w.qmu.Lock()
	defer w.qmu.Unlock()
	if kind == inputIdle && (w.draining || len(w.queued) > 0) {
		return ErrInputBusy
	}
	if !w.draining {
		if !w.mu.TryLock() {
			return ErrInputBusy
		}
		w.draining = true
		go w.drain()
	}
	if kind != inputIdle {
		w.entered(p)
	}
	if kind == inputUser && len(p) > 0 {
		w.userSeq++
	}
	w.queued = append(w.queued, p...)
	return nil
}

// drain writes what send queued until there is no more, then lets go of
// mu, which it holds from send's TryLock.
func (w *serializedInput) drain() {
	var p []byte
	var written uint64
	for {
		w.qmu.Lock()
		if len(w.queued) == 0 {
			w.draining = false
			w.mu.Unlock()
			w.qmu.Unlock()
			return
		}
		// The two buffers swap, so a steady stream of keys allocates none;
		// a paste's is let go.
		if cap(p) > 64<<10 {
			p = nil
		}
		p, w.queued = w.queued, p[:0]
		seq := w.userSeq
		w.qmu.Unlock()
		_, err := w.WriteCloser.Write(p)
		if seq != written {
			written = seq
			if err == nil && w.inAt != nil {
				w.inAt.Store(time.Now().UnixNano())
			}
		}
	}
}

func (w *serializedInput) Write(p []byte) (int, error) {
	if len(p) > 0 && w.onUser != nil {
		w.onUser()
	}
	if !w.mu.TryLock() {
		return 0, ErrInputBusy
	}
	defer w.mu.Unlock()
	w.entered(p)
	n, err := w.WriteCloser.Write(p)
	if err == nil && n > 0 && w.inAt != nil {
		w.inAt.Store(time.Now().UnixNano())
	}
	return n, err
}

// raw is where bytes go to the shell as they are, never as typed: a
// transfer that took the stream over writes there.
func (w *serializedInput) raw() io.Writer {
	if w.reply != nil {
		return w.reply
	}
	return w.WriteCloser
}

// Terminal protocol replies already run off the UI thread and must wait for a
// whole paste to finish. Capture before launching so reconnect cannot redirect
// a reply intended for the old shell into the new one.
func (s *Session) replyInput(p []byte) {
	s.mu.Lock()
	w := s.stdin
	s.mu.Unlock()
	if w == nil {
		return
	}
	w.answer(p)
}

// answer writes p, not as typed, after the input being written, in a
// goroutine of its own.
func (w *serializedInput) answer(p []byte) {
	p = append([]byte(nil), p...)
	go func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.reply != nil {
			w.reply.Write(p)
			return
		}
		w.WriteCloser.Write(p)
	}()
}
