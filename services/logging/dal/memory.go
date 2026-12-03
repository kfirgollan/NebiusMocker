// Package dal keeps Observability Logs entries.
package dal

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// Memory is a bounded in-memory log store: a ring buffer in arrival order
// that drops the oldest entries first. It is safe for concurrent use.
type Memory struct {
	mu    sync.RWMutex
	buf   []peer.LogEntry
	start int // index of the oldest entry
	n     int // entries held
}

// NewMemory returns a store holding at most maxEntries entries.
func NewMemory(maxEntries int) (*Memory, error) {
	if maxEntries < 1 {
		return nil, errors.New("logging: store bound must be positive")
	}
	return &Memory{buf: make([]peer.LogEntry, maxEntries)}, nil
}

// Append stores entries, overwriting the oldest ones once full.
func (m *Memory) Append(_ context.Context, entries []peer.LogEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range entries {
		e.Labels = cloneLabels(e.Labels)
		if m.n < len(m.buf) {
			m.buf[(m.start+m.n)%len(m.buf)] = e
			m.n++
			continue
		}
		m.buf[m.start] = e
		m.start = (m.start + 1) % len(m.buf)
	}
	return nil
}

// Select returns the project's entries with from <= Time < to for which
// match is true, in arrival order.
func (m *Memory) Select(_ context.Context, projectID string, from, to time.Time, match func(peer.LogEntry) bool) ([]peer.LogEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []peer.LogEntry
	for i := range m.n {
		e := m.buf[(m.start+i)%len(m.buf)]
		if e.ProjectID != projectID || e.Time.Before(from) || !e.Time.Before(to) || !match(e) {
			continue
		}
		e.Labels = cloneLabels(e.Labels)
		out = append(out, e)
	}
	return out, nil
}

// DeleteProjects drops every entry of the projects.
func (m *Memory) DeleteProjects(_ context.Context, projectIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := make([]peer.LogEntry, 0, m.n)
	for i := range m.n {
		e := m.buf[(m.start+i)%len(m.buf)]
		if !slices.Contains(projectIDs, e.ProjectID) {
			kept = append(kept, e)
		}
	}
	clear(m.buf)
	copy(m.buf, kept)
	m.start, m.n = 0, len(kept)
	return nil
}

func cloneLabels(l map[string]string) map[string]string { return maps.Clone(l) }
