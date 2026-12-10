package ui

import (
	"context"
	"log/slog"
	"testing"
)

type fvLogHandler struct{ l *fvLog }

func (h fvLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h fvLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.l.add(r.Message)
	return nil
}
func (h fvLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h fvLogHandler) WithGroup(string) slog.Handler      { return h }

// fvCaptureLog sends slog's records to l for the rest of the test.
func fvCaptureLog(t *testing.T, l *fvLog) {
	old := slog.Default()
	slog.SetDefault(slog.New(fvLogHandler{l}))
	t.Cleanup(func() { slog.SetDefault(old) })
}
