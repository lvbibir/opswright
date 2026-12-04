package session

import (
	"context"
	"strings"
	"time"
)

// localPTY is a shell running on this computer in a pseudo-terminal: what
// it prints is read, what is typed written. Close ends it.
type localPTY interface {
	Stream
	// Wait waits for the shell to end.
	Wait() error
}

// termEnv names the terminal to a local shell, as a terminal app does.
func termEnv(term string) []string {
	return []string{"TERM=" + term, "COLORTERM=truecolor", "TERM_PROGRAM=Opswright"}
}

// mergeEnv keeps the last entry of each name, in the order the names
// first appear; names fold case when fold is set, as on Windows. A name
// may start with "=", as Windows' per-drive directories do.
func mergeEnv(env []string, fold bool) []string {
	at := map[string]int{}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name := kv
		if i := strings.IndexByte(kv[min(1, len(kv)):], '='); i >= 0 {
			name = kv[:i+1]
		}
		if fold {
			name = strings.ToUpper(name)
		}
		if i, ok := at[name]; ok {
			out[i] = kv
			continue
		}
		at[name] = len(out)
		out = append(out, kv)
	}
	return out
}

// startPTY starts the local shell; a variable so that tests can stand in.
var startPTY = startLocal

// connectLocal starts the shell of a local session.
func (s *Session) connectLocal() error {
	sh := s.opts.Shell
	if sh.Path == "" {
		sh = Shells()[0]
	}
	return s.connectStream(func(cols, rows int) (Stream, error) {
		return startPTY(sh, cols, rows, s.opts.Term)
	}, nil)
}

// serveLocal waits for the local shell to end, which is never a lost
// connection: it is not reconnected by itself. A shell with a command to
// be given (Options.Start, the shell in a container) is typed it once, as
// an SSH shell is (enterLocalShell).
func (s *Session) serveLocal(ctx context.Context, p localPTY) error {
	s.mu.Lock()
	out := s.streamOut
	s.mu.Unlock()
	if s.opts.Start != nil {
		go s.enterLocalShell(ctx, time.Now())
	}
	waited := make(chan struct{})
	go func() {
		p.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-ctx.Done():
	}
	s.endTakeover()
	s.Term.ResetInputModes(false)
	p.Close()
	<-out.done
	s.mu.Lock()
	s.stream, s.streamOut, s.stdin = nil, nil, nil
	s.mu.Unlock()
	return nil
}

// enterLocalShell types what a starting local shell is given
// (Options.Start) once it has printed and gone quiet for dirQuiet, or
// dirWait has passed: typed before the prompt, the terminal would echo it
// twice. A local session starts once and is not reconnected, so this is the
// only time a command is typed.
func (s *Session) enterLocalShell(ctx context.Context, start time.Time) {
	for {
		time.Sleep(dirQuiet / 5)
		if s.Status().State != Connected {
			return
		}
		now := time.Now()
		at := s.outAt.Load()
		if (at != 0 && now.Sub(time.Unix(0, at)) >= dirQuiet) || now.Sub(start) >= dirWait {
			break
		}
	}
	if cmd := s.opts.Start(ctx, nil); cmd != "" {
		_ = s.Send([]byte(cmd + "\r"))
	}
}
