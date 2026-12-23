// Package logtest records what code under test logs through slog's default
// logger.
package logtest

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"slices"
	"sync"
	"testing"
)

// Record is one logged line.
type Record struct {
	Level   slog.Level
	Message string
	Attrs   map[string]any
}

// String holds the message and every attribute, for a test that looks for text
// which must not be logged.
func (r Record) String() string {
	return fmt.Sprintf("%v %s %v", r.Level, r.Message, r.Attrs)
}

// Recorder holds what has been logged since Capture.
type Recorder struct {
	mu      sync.Mutex
	records []Record
}

// Records returns every record in the order it was logged.
func (r *Recorder) Records() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.records)
}

// At returns the records of exactly level.
func (r *Recorder) At(level slog.Level) []Record {
	return slices.DeleteFunc(r.Records(), func(record Record) bool { return record.Level != level })
}

// Messages returns the messages of the records of exactly level.
func (r *Recorder) Messages(level slog.Level) []string {
	var messages []string
	for _, record := range r.At(level) {
		messages = append(messages, record.Message)
	}
	return messages
}

// Capture makes slog's default logger record what is logged at level and worse,
// and puts back what that changes when the test ends. The logger is global, so
// a test that calls Capture cannot run in parallel.
func Capture(tb testing.TB, level slog.Level) *Recorder {
	tb.Helper()
	// SetDefault also points the log package at the handler and clears its
	// flags, and setting the old default again undoes neither.
	logger, out, flags := slog.Default(), log.Writer(), log.Flags()
	tb.Cleanup(func() {
		slog.SetDefault(logger)
		log.SetOutput(out)
		log.SetFlags(flags)
	})

	recorder := &Recorder{}
	slog.SetDefault(slog.New(handler{recorder: recorder, level: level}))
	return recorder
}

type handler struct {
	recorder *Recorder
	level    slog.Level
	attrs    []slog.Attr
}

func (h handler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.level }

func (h handler) Handle(_ context.Context, logged slog.Record) error {
	record := Record{Level: logged.Level, Message: logged.Message, Attrs: map[string]any{}}
	add := func(a slog.Attr) bool {
		record.Attrs[a.Key] = a.Value.Resolve().Any()
		return true
	}
	for _, a := range h.attrs {
		add(a)
	}
	logged.Attrs(add)

	h.recorder.mu.Lock()
	defer h.recorder.mu.Unlock()
	h.recorder.records = append(h.recorder.records, record)
	return nil
}

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.attrs = append(slices.Clip(h.attrs), attrs...)
	return h
}

// WithGroup drops the name: Cartographer groups no attributes.
func (h handler) WithGroup(string) slog.Handler { return h }
