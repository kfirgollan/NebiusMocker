package peer

import (
	"context"
	"time"
)

// LogsKey is the capability provided by the logging module: writing log
// entries into a project's Observability Logs buckets (e.g. the Managed
// Kubernetes audit logs, bucket sp_mk8s_audit_logs), which users read
// through the Loki-compatible read API.
var LogsKey = NewKey[Logs]("logging.logs")

// Logs appends log entries. Look it up per call: with the logging module
// disabled there is no sink.
type Logs interface {
	// Append stores entries. It does not block for long.
	Append(ctx context.Context, entries []LogEntry) error
}

// LogEntry is one log line in a project's bucket.
type LogEntry struct {
	ProjectID string
	// Bucket is the log bucket ("sp_mk8s_audit_logs", "default", …).
	Bucket string
	// Labels are the entry's stream labels (without __bucket__).
	Labels map[string]string
	Time   time.Time
	Line   string
}
