package logtest_test

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
)

func TestCapture_RecordsAtItsLevelAndWorse(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelInfo)

	slog.Debug("detail")
	slog.Info("progress", "n", 2)
	slog.With("a", "b").WithGroup("ignored").Warn("trouble", "error", errors.New("the cause"))

	assert.Equal(t, []logtest.Record{
		{Level: slog.LevelInfo, Message: "progress", Attrs: map[string]any{"n": int64(2)}},
		{Level: slog.LevelWarn, Message: "trouble", Attrs: map[string]any{"a": "b", "error": errors.New("the cause")}},
	}, logs.Records())
	assert.Equal(t, []string{"trouble"}, logs.Messages(slog.LevelWarn))
	assert.Empty(t, logs.At(slog.LevelError))
	assert.Empty(t, logs.Messages(slog.LevelDebug))
}

func TestRecord_String(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelDebug)

	slog.Debug("the message", "path", "the attribute", "error", errors.New("the cause"))

	require.Len(t, logs.Records(), 1)
	text := logs.Records()[0].String()
	for _, want := range []string{"the message", "path", "the attribute", "the cause"} {
		assert.Contains(t, text, want)
	}
}

// Loggers made with With must not share the backing array of their attributes.
func TestCapture_DerivedLoggersKeepTheirOwnAttributes(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelInfo)
	base := slog.With("a", 1).With("b", 2).With("c", 3)
	first, second := base.With("d", "first"), base.With("d", "second")

	first.Info("x")
	second.Info("y")

	records := logs.Records()
	require.Len(t, records, 2)
	assert.Equal(t, "first", records[0].Attrs["d"])
	assert.Equal(t, "second", records[1].Attrs["d"])
}

// Code under test may log from several goroutines, and a test may read what is
// recorded while they do. -race, which `make test` sets, sees a missing lock.
func TestCapture_SeveralGoroutines(t *testing.T) {
	const (
		writers = 8
		lines   = 100
	)
	logs := logtest.Capture(t, slog.LevelInfo)

	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(2)
		go func() {
			defer wg.Done()
			logger := slog.With("writer", i)
			for n := range lines {
				logger.Info("line", "n", n)
			}
		}()
		go func() {
			defer wg.Done()
			for range lines {
				_ = logs.Messages(slog.LevelInfo)
			}
		}()
	}
	wg.Wait()

	seen := map[string]bool{}
	for _, r := range logs.Records() {
		seen[fmt.Sprint(r.Attrs["writer"], " ", r.Attrs["n"])] = true
	}
	assert.Len(t, logs.Records(), writers*lines)
	assert.Len(t, seen, writers*lines, "a line is lost and another recorded twice")
}

func TestCapture_RestoresGlobals(t *testing.T) {
	previous := log.Flags()
	t.Cleanup(func() { log.SetFlags(previous) })
	// Not the zero that SetDefault leaves behind.
	log.SetFlags(log.LstdFlags | log.LUTC)
	logger, out, flags := slog.Default(), log.Writer(), log.Flags()

	var logs *logtest.Recorder
	t.Run("capturing", func(t *testing.T) {
		logs = logtest.Capture(t, slog.LevelDebug)
		require.NotSame(t, logger, slog.Default())
		require.NotEqual(t, out, log.Writer())
	})

	assert.Same(t, logger, slog.Default())
	assert.Same(t, out, log.Writer())
	assert.Equal(t, flags, log.Flags())

	var after bytes.Buffer
	log.SetOutput(&after)
	t.Cleanup(func() { log.SetOutput(out) })
	log.Print("after the test")
	assert.Contains(t, after.String(), "after the test")
	assert.Empty(t, logs.Records())
}
