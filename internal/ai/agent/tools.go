package agent

import (
	"context"
	"encoding/json"
)

// Tools is the remote tool layer. Call's output is the tool result the model sees.
type Tools interface {
	Call(ctx context.Context, name string, args json.RawMessage) (output string, exit int, err error)
}

// Files is the tool layer's optional file access, which a terminal target
// does not have: it only types into the linked terminal. write_file reads
// the old file to build a diff, and a path is resolved before it is
// authorized.
type Files interface {
	// ReadFile reads a remote file so write_file can build a diff.
	// ok is false when the file does not exist.
	ReadFile(ctx context.Context, path string) (text string, ok bool, err error)
	// ResolvePath verifies the actual remote target before the agent authorizes it.
	ResolvePath(ctx context.Context, path string) (string, error)
}

// files is the tool layer's file access, or nil when it has none.
func (s *Session) files() Files {
	f, _ := s.tools.(Files)
	return f
}

// Unavailable is the tool layer before it is connected.
type Unavailable struct{}

// Call reports that remote tools are not connected yet.
func (Unavailable) Call(context.Context, string, json.RawMessage) (string, int, error) {
	return "remote tools are not connected yet", 1, nil
}
