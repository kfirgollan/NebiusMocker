package contract

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/services/iam"
	"github.com/kfirgollan/NebiusMocker/services/logging"
)

// logWriter is a module standing in for the areas that write logs (mk8s audit
// logs): it appends through the peer.Logs capability the logging module
// provides, exactly as they do.
type logWriter struct{ peers *peer.Directory }

func (*logWriter) Name() string { return "logwriter" }

func (w *logWriter) Register(_ context.Context, _ grpc.ServiceRegistrar, deps mocker.Deps) error {
	w.peers = deps.Peers
	return nil
}

func (w *logWriter) append(t *testing.T, entries ...peer.LogEntry) {
	t.Helper()
	sink, ok := peer.Lookup(w.peers, peer.LogsKey)
	if !ok {
		t.Fatal("no logging sink")
	}
	if err := sink.Append(t.Context(), entries); err != nil {
		t.Fatal(err)
	}
}

type logsEnv struct {
	inst    *testkit.Instance
	writer  *logWriter
	project string
	other   string
	base    time.Time
}

func startLogs(t *testing.T) *logsEnv {
	t.Helper()
	w := &logWriter{}
	inst := testkit.StartT(t, []mocker.Module{iam.New(), logging.New(), w},
		testkit.WithAuthz(authz.ModeEnforce), testkit.WithAuthnRequired(),
		testkit.WithTokens(map[string]string{"nmock-logs-nobody": "serviceaccount-e00nobody0000000000"}),
		testkit.WithProjects(config.ProjectSeed{Name: "second", Region: "eu-north1"}),
	)
	e := &logsEnv{
		inst: inst, writer: w, project: inst.ProjectID, other: inst.Projects[1].ID,
		base: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	line := func(project, bucket string, i int, labels map[string]string, msg string) peer.LogEntry {
		return peer.LogEntry{ProjectID: project, Bucket: bucket, Labels: labels, Time: e.base.Add(time.Duration(i) * time.Second), Line: msg}
	}
	w.append(t,
		line(e.project, "sp_mk8s_audit_logs", 1, map[string]string{"cluster": "a"}, "get pods"),
		line(e.project, "sp_mk8s_audit_logs", 2, map[string]string{"cluster": "b"}, "create ERROR deployment"),
		line(e.project, "sp_mk8s_audit_logs", 3, map[string]string{"cluster": "a"}, "delete pods"),
		line(e.project, "sp_postgres", 4, nil, "checkpoint ERROR"),
		line(e.other, "sp_mk8s_audit_logs", 5, map[string]string{"cluster": "z"}, "other project line"),
	)
	return e
}

type lokiResponse struct {
	Status string `json:"status"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Stream map[string]string `json:"stream"`
			Values [][2]string       `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

func (e *logsEnv) get(t *testing.T, token, project, path string, form url.Values) (status int, body []byte) {
	t.Helper()
	u := "http://" + e.inst.Addr + "/projects/" + project + "/loki/api/v1/" + path
	var req *http.Request
	var err error
	if strings.HasSuffix(path, "query_range") && len(form.Get("query")) > 200 { // exercise the POST form too
		req, err = http.NewRequestWithContext(t.Context(), http.MethodPost, u, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, u+"?"+form.Encode(), http.NoBody)
	}
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }() // best-effort: fully read below
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, data
}

func (e *logsEnv) rangeQuery(t *testing.T, token, project, query string, extra url.Values) (status int, out lokiResponse, text string) {
	t.Helper()
	form := url.Values{
		"query": {query},
		"start": {strconv.FormatInt(e.base.UnixNano(), 10)},
		"end":   {e.base.Add(time.Minute).Format(time.RFC3339Nano)},
	}
	for k, v := range extra {
		form[k] = v
	}
	status, raw := e.get(t, token, project, "query_range", form)
	if status == http.StatusOK {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
	}
	return status, out, string(raw)
}

// linesOldestFirst merges the streams' values by timestamp, the way logcli does.
func linesOldestFirst(r lokiResponse) []string {
	type tv struct {
		ts   int64
		line string
	}
	var all []tv
	for _, s := range r.Data.Result {
		for _, v := range s.Values {
			ts, _ := strconv.ParseInt(v[0], 10, 64) // a bad timestamp fails the order checks
			all = append(all, tv{ts, v[1]})
		}
	}
	slices.SortFunc(all, func(a, b tv) int { return cmp.Compare(a.ts, b.ts) })
	var out []string
	for _, v := range all {
		out = append(out, v.line)
	}
	return out
}

func linesNewestFirst(r lokiResponse) []string {
	out := linesOldestFirst(r)
	slices.Reverse(out)
	return out
}

func equalLines(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestLoggingReadAuth(t *testing.T) {
	t.Parallel()
	e := startLogs(t)
	q := `{__bucket__="sp_mk8s_audit_logs"}`
	for _, tc := range []struct {
		name, token, project string
		want                 int
	}{
		{"no token", "", e.project, http.StatusUnauthorized},
		{"invalid token", "not-a-token", e.project, http.StatusUnauthorized},
		{"viewer", config.DefaultViewerToken, e.project, http.StatusOK},
		{"editor", config.DefaultEditorToken, e.project, http.StatusOK},
		{"admin", config.DefaultDevToken, e.project, http.StatusOK},
		{"principal without a role", "nmock-logs-nobody", e.project, http.StatusForbidden},
		{"unknown project", config.DefaultDevToken, "project-e00nosuchproject0000", http.StatusNotFound},
		{"not a project id", config.DefaultDevToken, "bucket-1", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if code, _, body := e.rangeQuery(t, tc.token, tc.project, q, nil); code != tc.want {
				t.Fatalf("status %d, want %d: %s", code, tc.want, body)
			}
		})
	}
}

func TestLoggingQueryRange(t *testing.T) {
	t.Parallel()
	e := startLogs(t)
	admin := config.DefaultDevToken
	const audit = `{__bucket__="sp_mk8s_audit_logs"}`
	tests := []struct {
		name  string
		query string
		extra url.Values
		want  []string
	}{
		{"newest first by default", audit, nil, []string{"delete pods", "create ERROR deployment", "get pods"}},
		{"forward", audit, url.Values{"direction": {"FORWARD"}}, []string{"get pods", "create ERROR deployment", "delete pods"}},
		{"limit", audit, url.Values{"limit": {"2"}}, []string{"delete pods", "create ERROR deployment"}},
		{"line filter", audit + ` |= "ERROR"`, nil, []string{"create ERROR deployment"}},
		{"negative line filter", audit + ` != "pods"`, nil, []string{"create ERROR deployment"}},
		{"regexp line filter", audit + ` |~ "^(get|delete) pods$"`, nil, []string{"delete pods", "get pods"}},
		{"label matcher", `{__bucket__="sp_mk8s_audit_logs", cluster="b"}`, nil, []string{"create ERROR deployment"}},
		{"label regexp", `{__bucket__="sp_mk8s_audit_logs", cluster=~"a|c"}`, nil, []string{"delete pods", "get pods"}},
		{"other bucket", `{__bucket__="sp_postgres"} |= "ERROR"`, nil, []string{"checkpoint ERROR"}},
		{"bucket regexp", `{__bucket__=~"sp_.*"} |= "ERROR"`, nil, []string{"checkpoint ERROR", "create ERROR deployment"}},
		{"no bucket selects nothing", `{cluster="a"}`, nil, nil},
		{"empty bucket", `{__bucket__="default"}`, nil, nil},
		{"project scoping", `{__bucket__="sp_mk8s_audit_logs"} |= "other"`, nil, nil},
		{"end exclusive", audit, url.Values{"end": {strconv.FormatInt(e.base.Add(3*time.Second).UnixNano(), 10)}}, []string{"create ERROR deployment", "get pods"}},
		{"long query via POST", audit + ` |= "ERROR" ` + strings.Repeat(`!= "zzzz" `, 30), nil, []string{"create ERROR deployment"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, resp, body := e.rangeQuery(t, admin, e.project, tc.query, tc.extra)
			if code != http.StatusOK || resp.Status != "success" || resp.Data.ResultType != "streams" {
				t.Fatalf("status %d: %s", code, body)
			}
			got := linesNewestFirst(resp)
			if tc.extra.Get("direction") == "FORWARD" {
				got = linesOldestFirst(resp)
			}
			if !equalLines(got, tc.want) {
				t.Fatalf("lines = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoggingStreamShape(t *testing.T) {
	t.Parallel()
	e := startLogs(t)
	_, resp, body := e.rangeQuery(t, config.DefaultViewerToken, e.project, `{__bucket__="sp_mk8s_audit_logs"}`, nil)
	if len(resp.Data.Result) != 2 {
		t.Fatalf("want one stream per cluster label, got %s", body)
	}
	for _, s := range resp.Data.Result {
		if s.Stream["__bucket__"] != "sp_mk8s_audit_logs" || s.Stream["cluster"] == "" {
			t.Errorf("stream labels %v", s.Stream)
		}
	}
	// Cluster a's two entries are newest first, with epoch-nanosecond timestamps.
	for _, s := range resp.Data.Result {
		if s.Stream["cluster"] != "a" {
			continue
		}
		want := [][2]string{
			{strconv.FormatInt(e.base.Add(3*time.Second).UnixNano(), 10), "delete pods"},
			{strconv.FormatInt(e.base.Add(time.Second).UnixNano(), 10), "get pods"},
		}
		if !slices.Equal(s.Values, want) {
			t.Errorf("cluster a values = %v, want %v", s.Values, want)
		}
	}
	if !strings.Contains(body, `"stats"`) {
		t.Errorf("no stats object in %s", body)
	}
	// An empty result is [] not null.
	_, _, empty := e.rangeQuery(t, config.DefaultViewerToken, e.project, `{__bucket__="default"}`, nil)
	if !strings.Contains(empty, `"result":[]`) {
		t.Errorf("empty result = %s", empty)
	}
}

func TestLoggingRejectsUnsupportedQueries(t *testing.T) {
	t.Parallel()
	e := startLogs(t)
	for _, tc := range []struct{ name, query, want string }{
		{"json parser", `{__bucket__="sp_postgres"} | json`, "unsupported pipeline stage"},
		{"metric query", `count_over_time({__bucket__="sp_postgres"}[5m])`, "unsupported expression"},
		{"syntax", `{__bucket__=`, "parse error"},
		{"empty", ``, "empty query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, _, body := e.rangeQuery(t, config.DefaultDevToken, e.project, tc.query, nil)
			if code != http.StatusBadRequest || !strings.Contains(body, tc.want) {
				t.Fatalf("status %d body %q, want 400 containing %q", code, body, tc.want)
			}
		})
	}
	if code, _, body := e.rangeQuery(t, config.DefaultDevToken, e.project, `{__bucket__="x"}`, url.Values{"limit": {"5001"}}); code != http.StatusBadRequest || !strings.Contains(body, "max_entries_limit") {
		t.Errorf("limit 5001: %d %s", code, body)
	}
	if code, _, body := e.rangeQuery(t, config.DefaultDevToken, e.project, `{__bucket__="x"}`, url.Values{"direction": {"sideways"}}); code != http.StatusBadRequest {
		t.Errorf("direction: %d %s", code, body)
	}
	if code, _, body := e.rangeQuery(t, config.DefaultDevToken, e.project, `{__bucket__="x"}`, url.Values{"start": {"yesterday"}}); code != http.StatusBadRequest {
		t.Errorf("start: %d %s", code, body)
	}
	if code, body := e.get(t, config.DefaultDevToken, e.project, "index/stats", nil); code != http.StatusNotImplemented {
		t.Errorf("unsupported endpoint: %d %s", code, body)
	}
}

func TestLoggingLabelsAndSeries(t *testing.T) {
	t.Parallel()
	e := startLogs(t)
	admin := config.DefaultDevToken
	window := url.Values{"start": {strconv.FormatInt(e.base.UnixNano(), 10)}, "end": {strconv.FormatInt(e.base.Add(time.Minute).UnixNano(), 10)}}
	list := func(path string, form url.Values) []string {
		t.Helper()
		code, body := e.get(t, admin, e.project, path, form)
		var out struct {
			Data []string `json:"data"`
		}
		if code != http.StatusOK || json.Unmarshal(body, &out) != nil {
			t.Fatalf("%s: %d %s", path, code, body)
		}
		return out.Data
	}
	if got := list("labels", window); !equalLines(got, []string{"__bucket__", "cluster"}) {
		t.Errorf("labels = %v", got)
	}
	if got := list("label/__bucket__/values", window); !equalLines(got, []string{"sp_mk8s_audit_logs", "sp_postgres"}) {
		t.Errorf("bucket values = %v", got)
	}
	if got := list("label/cluster/values", window); !equalLines(got, []string{"a", "b"}) {
		t.Errorf("cluster values = %v", got)
	}
	if got := list("label/nothing/values", window); got == nil || len(got) != 0 {
		t.Errorf("unknown label values = %#v", got)
	}
	window["match[]"] = []string{`{__bucket__="sp_mk8s_audit_logs", cluster="a"}`}
	code, body := e.get(t, admin, e.project, "series", window)
	if code != http.StatusOK || !strings.Contains(string(body), `{"__bucket__":"sp_mk8s_audit_logs","cluster":"a"}`) || strings.Contains(string(body), `"cluster":"b"`) {
		t.Errorf("series = %d %s", code, body)
	}
	if code, _ := e.get(t, admin, e.project, "series", url.Values{}); code != http.StatusBadRequest {
		t.Errorf("series without match = %d", code)
	}
}

func TestLoggingInstantQuery(t *testing.T) {
	t.Parallel()
	e := startLogs(t)
	form := url.Values{"query": {`{__bucket__="sp_postgres"}`}, "time": {strconv.FormatInt(e.base.Add(4*time.Second).UnixNano(), 10)}}
	code, body := e.get(t, config.DefaultDevToken, e.project, "query", form)
	if code != http.StatusOK || !strings.Contains(string(body), "checkpoint ERROR") {
		t.Fatalf("instant query at the entry's time = %d %s", code, body)
	}
}
