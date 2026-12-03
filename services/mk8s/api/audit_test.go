package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

type fakeAuditClusters struct{ enabled bool }

func (f fakeAuditClusters) AuditTarget(_ context.Context, id string) (string, bool) {
	return "project-e00p", f.enabled && id == "mk8scluster-e00a"
}

func (fakeAuditClusters) VerifyAuditToken(id, token string) bool {
	return id == "mk8scluster-e00a" && token == "secret"
}

type memLogs struct {
	mu      sync.Mutex
	entries []peer.LogEntry
}

func (m *memLogs) Append(_ context.Context, e []peer.LogEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, e...)
	return nil
}

const auditBody = `{"kind":"EventList","apiVersion":"audit.k8s.io/v1","items":[
 {"level":"Metadata","verb":"create","objectRef":{"resource":"deployments","namespace":"default","name":"web"},
  "user":{"username":"serviceaccount-e00x"},"stageTimestamp":"2026-12-03T10:00:00.5Z"}]}`

func TestAuditWebhook(t *testing.T) {
	t.Parallel()
	discard := slog.New(slog.DiscardHandler)
	tests := []struct {
		name    string
		enabled bool
		token   string
		want    int
		entries int
	}{
		{"stored", true, "secret", http.StatusOK, 1},
		{"bad token", true, "nope", http.StatusUnauthorized, 0},
		{"audit logs off", false, "secret", http.StatusOK, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			logs := &memLogs{}
			h := NewAuditWebhook(fakeAuditClusters{enabled: tt.enabled}, func() (peer.Logs, bool) { return logs, true }, clock.Real{}, discard)
			mux := http.NewServeMux()
			mux.Handle("POST "+AuditWebhookPath, h)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mk8s/v1/clusters/mk8scluster-e00a/audit", strings.NewReader(auditBody))
			req.Header.Set("Authorization", "Bearer "+tt.token)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tt.want || len(logs.entries) != tt.entries {
				t.Fatalf("status %d, entries %d; want %d, %d", rec.Code, len(logs.entries), tt.want, tt.entries)
			}
			if tt.entries == 0 {
				return
			}
			e := logs.entries[0]
			if e.ProjectID != "project-e00p" || e.Bucket != AuditBucket || e.Labels["cluster_id"] != "mk8scluster-e00a" ||
				!e.Time.Equal(time.Date(2026, 12, 3, 10, 0, 0, 5e8, time.UTC)) || strings.Contains(e.Line, "\n") ||
				!strings.Contains(e.Line, `"verb":"create"`) {
				t.Errorf("entry = %+v", e)
			}
		})
	}
}
