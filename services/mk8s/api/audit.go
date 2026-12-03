package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// AuditWebhookPath is where a cluster's Kubernetes API server posts its
// audit events (the audit webhook backend, audit.k8s.io/v1 EventList).
const AuditWebhookPath = "/mk8s/v1/clusters/{cluster_id}/audit"

// AuditBucket is the Logging bucket Nebius documents for Managed Kubernetes
// audit logs ("Managed Kubernetes audit logs" in the console).
const AuditBucket = "sp_mk8s_audit_logs"

// AuditClusters is what the audit webhook asks of the domain.
type AuditClusters interface {
	// AuditTarget returns the cluster's project when the cluster exists and
	// has spec.control_plane.audit_logs set; ok is false otherwise.
	AuditTarget(ctx context.Context, clusterID string) (projectID string, ok bool)
	// VerifyAuditToken reports whether token is the cluster's audit webhook
	// credential.
	VerifyAuditToken(clusterID, token string) bool
}

// AuditWebhook turns API server audit events into Logging entries.
type AuditWebhook struct {
	clusters AuditClusters
	logs     func() (peer.Logs, bool)
	clk      clock.Clock
	log      *slog.Logger
}

// NewAuditWebhook returns the handler; logs looks the Logging sink up per
// request (the logging module may be disabled).
func NewAuditWebhook(clusters AuditClusters, logs func() (peer.Logs, bool), clk clock.Clock, log *slog.Logger) *AuditWebhook {
	return &AuditWebhook{clusters: clusters, logs: logs, clk: clk, log: log}
}

// maxAuditBody bounds one EventList.
const maxAuditBody = 32 << 20

// ServeHTTP handles POST AuditWebhookPath.
func (h *AuditWebhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("cluster_id")
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !h.clusters.VerifyAuditToken(id, strings.TrimSpace(token)) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxAuditBody))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	var list struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		http.Error(w, "want an audit.k8s.io/v1 EventList", http.StatusBadRequest)
		return
	}
	projectID, ok := h.clusters.AuditTarget(r.Context(), id)
	sink, hasSink := h.logs()
	if !ok || !hasSink {
		// Audit logs were turned off (the server restarts without the
		// webhook) or the logging module is disabled: drop the batch, so the
		// API server does not retry it.
		w.WriteHeader(http.StatusOK)
		return
	}
	entries := make([]peer.LogEntry, 0, len(list.Items))
	for _, raw := range list.Items {
		var ev struct {
			StageTimestamp string `json:"stageTimestamp"`
		}
		_ = json.Unmarshal(raw, &ev) // best-effort: a missing timestamp falls back to now
		ts, err := time.Parse(time.RFC3339Nano, ev.StageTimestamp)
		if err != nil {
			ts = h.clk.Now()
		}
		entries = append(entries, peer.LogEntry{
			ProjectID: projectID, Bucket: AuditBucket, Labels: map[string]string{"cluster_id": id},
			Time: ts, Line: compactJSON(raw),
		})
	}
	if err := sink.Append(r.Context(), entries); err != nil {
		h.log.WarnContext(r.Context(), "mk8s audit webhook: append", "cluster", id, "error", err)
		http.Error(w, "store audit events", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// compactJSON is one audit event on one log line.
func compactJSON(raw json.RawMessage) string {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return string(raw)
	}
	return b.String()
}
