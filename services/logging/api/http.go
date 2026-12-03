// Package api serves the Loki-compatible HTTP read API of Observability Logs.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/services/logging/domain"
)

// Prefix is where a project's Loki API lives on the edge port; users point
// logcli (LOKI_ADDR) and the Grafana Loki data source at
// http://<edge>/projects/<project_id>.
const Prefix = "/projects/{project_id}/loki/api/v1/"

// Registrar registers plain HTTP handlers on the edge port.
type Registrar interface {
	HandleHTTP(pattern string, h http.Handler)
}

// Reader is the domain the handlers call.
type Reader interface {
	Authorize(ctx context.Context, token, projectID string) error
	QueryRange(ctx context.Context, projectID string, req domain.RangeRequest) ([]domain.Stream, error)
	QueryAt(ctx context.Context, projectID, query string, at time.Time, limit int, dir domain.Direction) ([]domain.Stream, error)
	Labels(ctx context.Context, projectID string, w domain.Window) ([]string, error)
	LabelValues(ctx context.Context, projectID, name string, w domain.Window) ([]string, error)
	Series(ctx context.Context, projectID string, selectors []string, w domain.Window) ([]map[string]string, error)
}

type handler struct {
	svc Reader
	log *slog.Logger
}

// Register serves the read API: query_range, query, labels, label/{name}/values
// and series (GET and POST). Every other Loki path answers 501 naming it.
func Register(reg Registrar, svc Reader, log *slog.Logger) {
	h := &handler{svc: svc, log: log}
	routes := map[string]func(http.ResponseWriter, *http.Request, string) error{
		"query_range":         h.queryRange,
		"query":               h.query,
		"labels":              h.labels,
		"label/{name}/values": h.labelValues,
		"series":              h.series,
	}
	for path, fn := range routes {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			reg.HandleHTTP(method+" "+Prefix+path, h.wrap(fn))
		}
	}
	reg.HandleHTTP(Prefix, http.HandlerFunc(h.unsupported))
}

func (h *handler) unsupported(w http.ResponseWriter, r *http.Request) {
	h.text(w, http.StatusNotImplemented, fmt.Sprintf("not implemented: %s %s (supported: query_range, query, labels, label/<name>/values, series)", r.Method, r.URL.Path))
}

func (h *handler) wrap(fn func(http.ResponseWriter, *http.Request, string) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("project_id")
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if err := h.svc.Authorize(r.Context(), token, project); err != nil {
			h.fail(w, r, err)
			return
		}
		if err := r.ParseForm(); err != nil {
			h.text(w, http.StatusBadRequest, "invalid form: "+err.Error())
			return
		}
		if err := fn(w, r, project); err != nil {
			h.fail(w, r, err)
		}
	})
}

func (h *handler) queryRange(w http.ResponseWriter, r *http.Request, project string) error {
	req := domain.RangeRequest{Query: r.Form.Get("query")}
	var err error
	if req.Start, err = parseTime(r, "start"); err != nil {
		return err
	}
	if req.End, err = parseTime(r, "end"); err != nil {
		return err
	}
	if req.Limit, err = parseLimit(r); err != nil {
		return err
	}
	if req.Direction, err = parseDirection(r); err != nil {
		return err
	}
	streams, err := h.svc.QueryRange(r.Context(), project, req)
	if err != nil {
		return err //nolint:wrapcheck // domain errs kinds are mapped by fail
	}
	h.json(w, r, streamsView(streams))
	return nil
}

func (h *handler) query(w http.ResponseWriter, r *http.Request, project string) error {
	at, err := parseTime(r, "time")
	if err != nil {
		return err
	}
	limit, err := parseLimit(r)
	if err != nil {
		return err
	}
	dir, err := parseDirection(r)
	if err != nil {
		return err
	}
	streams, err := h.svc.QueryAt(r.Context(), project, r.Form.Get("query"), at, limit, dir)
	if err != nil {
		return err //nolint:wrapcheck // domain errs kinds are mapped by fail
	}
	h.json(w, r, streamsView(streams))
	return nil
}

func (h *handler) labels(w http.ResponseWriter, r *http.Request, project string) error {
	win, err := parseWindow(r)
	if err != nil {
		return err
	}
	names, err := h.svc.Labels(r.Context(), project, win)
	if err != nil {
		return err //nolint:wrapcheck // domain errs kinds are mapped by fail
	}
	h.json(w, r, listView(names))
	return nil
}

func (h *handler) labelValues(w http.ResponseWriter, r *http.Request, project string) error {
	win, err := parseWindow(r)
	if err != nil {
		return err
	}
	values, err := h.svc.LabelValues(r.Context(), project, r.PathValue("name"), win)
	if err != nil {
		return err //nolint:wrapcheck // domain errs kinds are mapped by fail
	}
	h.json(w, r, listView(values))
	return nil
}

func (h *handler) series(w http.ResponseWriter, r *http.Request, project string) error {
	win, err := parseWindow(r)
	if err != nil {
		return err
	}
	selectors := slices.Concat(r.Form["match[]"], r.Form["match"])
	if len(selectors) == 0 {
		return errs.BadRequest(errs.Violation{Field: "match[]", Message: "at least one match[] stream selector is required"})
	}
	series, err := h.svc.Series(r.Context(), project, selectors, win)
	if err != nil {
		return err //nolint:wrapcheck // domain errs kinds are mapped by fail
	}
	h.json(w, r, envelope{Status: "success", Data: series})
	return nil
}

// parseWindow reads start, end and the optional query of a listing request.
func parseWindow(r *http.Request) (domain.Window, error) {
	var win domain.Window
	var err error
	if win.Start, err = parseTime(r, "start"); err != nil {
		return win, err
	}
	if win.End, err = parseTime(r, "end"); err != nil {
		return win, err
	}
	win.Query = r.Form.Get("query")
	return win, nil
}

// parseTime reads a Loki timestamp: integer nanoseconds since the epoch,
// fractional seconds, or RFC 3339. A missing value is the zero time.
func parseTime(r *http.Request, name string) (time.Time, error) {
	v := r.Form.Get(name)
	if v == "" {
		return time.Time{}, nil
	}
	if ns, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Unix(0, ns).UTC(), nil
	}
	if sec, err := strconv.ParseFloat(v, 64); err == nil {
		return time.Unix(0, int64(sec*float64(time.Second))).UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, errs.BadRequest(errs.Violation{Field: name, Message: fmt.Sprintf("invalid %s %q: want a unix epoch in nanoseconds or seconds, or an RFC 3339 timestamp", name, v)})
}

func parseLimit(r *http.Request) (int, error) {
	v := r.Form.Get("limit")
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, errs.BadRequest(errs.Violation{Field: "limit", Message: fmt.Sprintf("invalid limit %q: want a positive integer", v)})
	}
	return n, nil
}

func parseDirection(r *http.Request) (domain.Direction, error) {
	switch v := strings.ToLower(r.Form.Get("direction")); v {
	case "":
		return domain.DirectionUnspecified, nil
	case "backward":
		return domain.DirectionBackward, nil
	case "forward":
		return domain.DirectionForward, nil
	default:
		return domain.DirectionUnspecified, errs.BadRequest(errs.Violation{Field: "direction", Message: fmt.Sprintf("invalid direction %q: want forward or backward", v)})
	}
}

// statuses maps domain error kinds to HTTP statuses.
var statuses = map[errs.Kind]int{
	errs.KindBadRequest:       http.StatusBadRequest,
	errs.KindNotFound:         http.StatusNotFound,
	errs.KindUnauthenticated:  http.StatusUnauthorized,
	errs.KindPermissionDenied: http.StatusForbidden,
}

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	e, ok := errors.AsType[*errs.Error](err)
	if !ok {
		h.log.ErrorContext(r.Context(), "logs read API", "method", r.Method, "path", r.URL.Path, "error", err)
		h.text(w, http.StatusInternalServerError, "internal error")
		return
	}
	status, known := statuses[e.Kind]
	if !known {
		h.log.ErrorContext(r.Context(), "logs read API", "method", r.Method, "path", r.URL.Path, "error", err)
		h.text(w, http.StatusInternalServerError, "internal error")
		return
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	h.text(w, status, message(e))
}

// message is the Loki-style plain text error body.
func message(e *errs.Error) string {
	if e.Kind != errs.KindBadRequest || len(e.Violations) == 0 {
		if e.Kind == errs.KindNotFound {
			return "project " + e.ResourceID + " not found"
		}
		return e.Message
	}
	msgs := make([]string, len(e.Violations))
	for i, v := range e.Violations {
		msgs[i] = v.Message
	}
	return strings.Join(msgs, "; ")
}

func (h *handler) text(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintln(w, msg) //nolint:gosec // G705: a text/plain error body, never rendered as HTML; best-effort write
}

func (h *handler) json(w http.ResponseWriter, r *http.Request, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		h.log.WarnContext(r.Context(), "logs read API: write response", "error", fmt.Errorf("encode: %w", err))
	}
}
