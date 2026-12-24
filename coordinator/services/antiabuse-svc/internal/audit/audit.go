// Package audit emits the structured audit events docs/LEGAL.md
// requires us to retain for 90 days.
//
// Every Event is a structured log line. When NATS_URL is set it is also
// published to the AUDIT JetStream stream (natsconn.Audit); while NATS is
// away only the line is written.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

// Subject is the canonical subject prefix.
const Subject = "iogrid.audit.antiabuse"

// Event is the canonical audit-log payload.
type Event struct {
	Timestamp   time.Time         `json:"timestamp"`
	CustomerID  string            `json:"customer_id,omitempty"`
	ProviderID  string            `json:"provider_id,omitempty"`
	WorkspaceID string            `json:"workspace_id,omitempty"`
	WorkloadID  string            `json:"workload_id,omitempty"`
	CheckType   string            `json:"check_type"`
	Target      string            `json:"target"`
	Decision    string            `json:"decision"`
	Reason      string            `json:"reason"`
	Explanation string            `json:"explanation,omitempty"`
	TraceID     string            `json:"trace_id,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// Emitter publishes Events.
type Emitter struct {
	logger *slog.Logger
	nats   *natsconn.Client // nil without NATS_URL
}

// Options configure the Emitter.
type Options struct {
	NATSURL string
	Logger  *slog.Logger
	// RetentionDays is how long the AUDIT stream keeps its messages
	// (default 90 days per docs/LEGAL.md). An existing stream gets it too.
	RetentionDays int
}

// New constructs an Emitter. NATS may be away: it is used as soon as it is there.
func New(opts Options) (*Emitter, error) {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	e := &Emitter{logger: logger}
	if opts.NATSURL == "" {
		logger.Info("audit emitter using slog fallback (NATS_URL unset)")
		return e, nil
	}
	retention := opts.RetentionDays
	if retention <= 0 {
		retention = DefaultRetentionDays
	}
	client, err := natsconn.Open(opts.NATSURL, "iogrid-antiabuse-svc", logger,
		natsconn.Audit.KeptFor(time.Duration(retention)*24*time.Hour))
	if err != nil {
		return e, err
	}
	e.nats = client
	return e, nil
}

// Close releases the NATS connection.
func (e *Emitter) Close() {
	if e.nats != nil {
		e.nats.Close()
	}
}

// Emit publishes an Event. It logs at INFO level first (so even if
// JetStream is down the line is in stdout) and then attempts the
// NATS publish.
func (e *Emitter) Emit(ctx context.Context, ev Event) error {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	e.logger.Info("antiabuse_audit",
		slog.String("check_type", ev.CheckType),
		slog.String("target", ev.Target),
		slog.String("decision", ev.Decision),
		slog.String("reason", ev.Reason),
		slog.String("customer_id", ev.CustomerID),
		slog.String("provider_id", ev.ProviderID),
		slog.String("trace_id", ev.TraceID),
	)
	if e.nats == nil {
		return nil
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	subj := Subject + "." + sanitiseSubjectToken(ev.CheckType)
	err = e.nats.Publish(ctx, subj, body)
	if err != nil && !errors.Is(err, context.Canceled) {
		e.logger.Warn("audit emit failed",
			slog.String("error", err.Error()),
			slog.String("subject", subj),
		)
		return err
	}
	return nil
}

// sanitiseSubjectToken keeps NATS subject tokens lowercase and dot-free.
func sanitiseSubjectToken(s string) string {
	if s == "" {
		return "unknown"
	}
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z',
			r >= '0' && r <= '9',
			r == '_', r == '-':
			out = append(out, r)
		case r >= 'A' && r <= 'Z':
			out = append(out, r+('a'-'A'))
		default:
			out = append(out, '_')
		}
	}
	return string(out)
}
