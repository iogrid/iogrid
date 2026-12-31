package builds

import (
	"context"
	"strings"
	"time"
)

// LogLine is one line of a build's output.
type LogLine struct {
	// Seq counts the lines of the build from 1. It is the id of the SSE event.
	Seq uint64 `json:"seq"`
	// Stream is "stdout" or "stderr".
	Stream string `json:"stream"`
	// Text is the line, without its newline.
	Text string `json:"text"`
	// At is when the gateway got it.
	At time.Time `json:"at"`
}

const (
	// MaxLogBytes is how much room a build's log may take in the database. An empty
	// line costs logLineCost too: the row, its key and the index.
	MaxLogBytes = 64 << 20
	logLineCost = 200
	// LogPage and LogPageBytes are the most that Logs returns at once, but always one
	// line. The bytes are those of LogLine.Cost.
	LogPage      = 500
	LogPageBytes = 256 << 10
	// MaxLogTail and LogTailBytes are the same for LogTail; the bytes without the first line.
	MaxLogTail   = 2000
	LogTailBytes = 4 << 20

	maxLogLine = 64 << 10
	// logGrace is how long after the end of a build its last lines are taken. A
	// Mac with an old program sends each line on its own, so that some come late.
	logGrace = time.Minute
)

// Cost is the room that l takes in the database.
func (l *LogLine) Cost() int64 { return int64(len(l.Text)) + logLineCost }

// Fit counts l into a log that takes *total bytes so far. It returns false if that is
// full already. The line that fills it says so, instead of its own text.
func (l *LogLine) Fit(total *int64) bool {
	if *total > MaxLogBytes {
		return false
	}
	if *total += l.Cost(); *total > MaxLogBytes {
		l.Stream, l.Text = "stderr", "iogrid: the log is too long, the rest of it is not kept"
	}
	return true
}

// AppendLog stores lines of the build's output, with its secrets replaced. It
// returns the number of the last one.
func (s *Service) AppendLog(ctx context.Context, id, stream string, texts []string) (uint64, error) {
	b, err := s.store.GetByIDInternal(ctx, id)
	if err != nil {
		return 0, err
	}
	if b.Status.Terminal() {
		// The secrets went with the end of the build, so nothing can be masked.
		if b.HasSecrets || b.FinishedAt == nil || s.now().Sub(*b.FinishedAt) > logGrace {
			return 0, ErrInvalidTransition
		}
	}
	values, err := s.secrets(ctx, b)
	if err != nil {
		return 0, err
	}
	hide := newMasker(values)
	if stream != "stderr" {
		stream = "stdout"
	}
	lines := make([]LogLine, len(texts))
	for i, text := range texts {
		// Cleaned before it is searched: with a zero byte after each letter a secret would
		// pass, and be readable once those are gone.
		if text = hide.mask(storable(text)); len(text) > maxLogLine {
			text = strings.ToValidUTF8(text[:maxLogLine], "") + " (cut)"
		}
		lines[i] = LogLine{Stream: stream, Text: text, At: s.now()}
	}
	// Before the lines: if these are lost and come again, the errors are there already.
	if b.takesErrors() && b.addErrors(errorsIn(lines, hide)) {
		if _, err := s.store.Update(ctx, id, func(curr *Build) error {
			curr.addErrors(errorsIn(lines, hide))
			return nil
		}); err != nil {
			return 0, err
		}
	}
	return s.store.AppendLogs(ctx, id, lines)
}

// storable takes out what PostgreSQL refuses in a text.
func storable(text string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\x00", "")
}

const (
	maxReason = 200
	maxNote   = 4 << 10
)

// shortened is storable, and at most limit bytes.
func shortened(text string, limit int) string {
	if text = storable(text); len(text) > limit {
		text = strings.ToValidUTF8(text[:limit], "") + " (cut)"
	}
	return text
}

// remark adds a line of our own to the log. That it is there is a courtesy, so
// an error only goes to our log.
func (s *Service) remark(ctx context.Context, id, text string) {
	if _, err := s.store.AppendLogs(ctx, id, []LogLine{{Stream: "stderr", Text: "iogrid: " + text, At: s.now()}}); err != nil {
		s.logger.Warn("remark not written to the build's log", "build_id", id, "error", err.Error())
	}
}

// Logs returns the next page of the log, see Store.Logs.
func (s *Service) Logs(ctx context.Context, id string, after uint64) ([]LogLine, error) {
	return s.store.Logs(ctx, id, after)
}

// LogTail returns the last lines of the log, at most n and at most MaxLogTail. See Store.LogTail.
func (s *Service) LogTail(ctx context.Context, id string, n int) ([]LogLine, error) {
	return s.store.LogTail(ctx, id, min(n, MaxLogTail))
}
