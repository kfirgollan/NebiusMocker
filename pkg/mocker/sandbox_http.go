package mocker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/store"
)

// SandboxesPath is where the sandbox admin API is served on the edge port.
const SandboxesPath = "/_mocker/sandboxes"

// maxSandboxRequest bounds a create request body.
const maxSandboxRequest = 64 << 10

// CreateSandboxRequest is the body of POST /_mocker/sandboxes.
type CreateSandboxRequest struct {
	Name string `json:"name"`
	// Projects default to one project named "default" in the first region.
	Projects []SandboxProject `json:"projects,omitempty"`
}

// SandboxProjectView is one project of a sandbox in API responses.
type SandboxProjectView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Region string `json:"region"`
}

// SandboxView is a sandbox in API responses.
type SandboxView struct {
	Name       string               `json:"name"`
	TenantID   string               `json:"tenant_id"`
	Projects   []SandboxProjectView `json:"projects"`
	ProjectIDs []string             `json:"project_ids"`
	// Token is the admin's token (Tokens["admin"]).
	Token string `json:"token"`
	// Tokens and Principals map a role (admin, editor, viewer) to its token
	// and tenant user account.
	Tokens     map[string]string `json:"tokens"`
	Principals map[string]string `json:"principals"`
}

// SandboxListView is the body of GET /_mocker/sandboxes.
type SandboxListView struct {
	Sandboxes []SandboxView `json:"sandboxes"`
}

// LeftoverView is a record a module purge missed (the delete swept it).
type LeftoverView struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	ParentID string `json:"parent_id,omitempty"`
}

// DeleteSandboxView is the body of DELETE /_mocker/sandboxes/{id}.
type DeleteSandboxView struct {
	Name     string `json:"name"`
	TenantID string `json:"tenant_id"`
	// Leftovers must be empty: each one is a module purge bug.
	Leftovers []LeftoverView `json:"leftovers"`
}

func toSandboxView(sb Sandbox) SandboxView {
	v := SandboxView{
		Name: sb.Name, TenantID: sb.TenantID, Projects: []SandboxProjectView{}, ProjectIDs: []string{},
		Tokens: map[string]string{}, Principals: map[string]string{},
	}
	for _, p := range sb.Projects {
		v.Projects = append(v.Projects, SandboxProjectView(p))
		v.ProjectIDs = append(v.ProjectIDs, p.ID)
	}
	for role, p := range sb.Principals {
		v.Tokens[role] = sb.Token(role)
		v.Principals[role] = p
	}
	v.Token = v.Tokens["admin"]
	return v
}

// registerSandboxAPI serves the sandbox admin API on h.
func (s *sandboxes) registerSandboxAPI(h HTTPRegistrar, log *slog.Logger) {
	api := sandboxAPI{s: s, log: log}
	h.HandleHTTP("POST "+SandboxesPath, http.HandlerFunc(api.create))
	h.HandleHTTP("GET "+SandboxesPath, http.HandlerFunc(api.list))
	h.HandleHTTP("GET "+SandboxesPath+"/{ref}", http.HandlerFunc(api.get))
	h.HandleHTTP("DELETE "+SandboxesPath+"/{ref}", http.HandlerFunc(api.delete))
}

type sandboxAPI struct {
	s   *sandboxes
	log *slog.Logger
}

func (a sandboxAPI) create(w http.ResponseWriter, r *http.Request) {
	var req CreateSandboxRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, maxSandboxRequest))
	dec.DisallowUnknownFields() // an unknown option is an error, not silently ignored
	if err := dec.Decode(&req); err != nil {
		a.fail(w, r, errs.BadRequest(errs.Violation{Field: "body", Message: "want JSON {\"name\": …, \"projects\": [{\"name\": …, \"region\": …}]}: " + err.Error()}))
		return
	}
	sb, created, err := a.s.Create(r.Context(), req.Name, req.Projects)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	a.reply(w, r, status, toSandboxView(sb))
}

func (a sandboxAPI) list(w http.ResponseWriter, r *http.Request) {
	all, err := a.s.List(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	out := SandboxListView{Sandboxes: []SandboxView{}}
	for _, sb := range all {
		out.Sandboxes = append(out.Sandboxes, toSandboxView(sb))
	}
	a.reply(w, r, http.StatusOK, out)
}

func (a sandboxAPI) get(w http.ResponseWriter, r *http.Request) {
	sb, err := a.s.Get(r.Context(), r.PathValue("ref"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.reply(w, r, http.StatusOK, toSandboxView(sb))
}

func (a sandboxAPI) delete(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	sb, err := a.s.Get(r.Context(), ref)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	left, err := a.s.Delete(r.Context(), ref)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.reply(w, r, http.StatusOK, DeleteSandboxView{Name: sb.Name, TenantID: sb.TenantID, Leftovers: leftoverViews(left)})
}

func leftoverViews(recs []store.Record) []LeftoverView {
	out := make([]LeftoverView, 0, len(recs))
	for _, r := range recs {
		out = append(out, LeftoverView{Kind: r.Kind, ID: r.ID, ParentID: r.ParentID})
	}
	return out
}

// sandboxStatus maps domain error kinds to the admin API's HTTP statuses.
var sandboxStatus = map[errs.Kind]int{
	errs.KindBadRequest:        http.StatusBadRequest,
	errs.KindNotFound:          http.StatusNotFound,
	errs.KindOperationConflict: http.StatusConflict,
	errs.KindAlreadyExists:     http.StatusConflict,
	errs.KindConflict:          http.StatusConflict,
	errs.KindBadState:          http.StatusPreconditionFailed,
}

func (a sandboxAPI) fail(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	if e, ok := errors.AsType[*errs.Error](err); ok {
		if st, known := sandboxStatus[e.Kind]; known {
			status = st
		}
	}
	if status == http.StatusInternalServerError {
		a.log.ErrorContext(r.Context(), "sandbox admin API", "method", r.Method, "path", r.URL.Path, "error", err)
	}
	a.reply(w, r, status, map[string]string{"error": err.Error()})
}

func (a sandboxAPI) reply(w http.ResponseWriter, r *http.Request, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		a.log.WarnContext(r.Context(), "sandbox admin API: write response", "error", fmt.Errorf("encode: %w", err))
	}
}
