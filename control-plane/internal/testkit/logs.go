package testkit

import (
	"bytes"
	"log/slog"
	"sync"
)

// LogBuf is a goroutine-safe buffer for capturing structured logs in tests.
type LogBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

// Write implements io.Writer.
func (l *LogBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }

// String returns everything logged so far.
func (l *LogBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// NewLogger returns a debug-level JSON logger writing into a LogBuf.
func NewLogger() (*slog.Logger, *LogBuf) {
	b := &LogBuf{}
	return slog.New(slog.NewJSONHandler(b, &slog.HandlerOptions{Level: slog.LevelDebug})), b
}
