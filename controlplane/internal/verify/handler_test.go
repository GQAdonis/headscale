package verify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
)

func serve(t *testing.T, f *Fanout, method, body string) (*httptest.ResponseRecorder, bool) {
	t.Helper()

	req := httptest.NewRequestWithContext(context.Background(), method, Path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	f.ServeHTTP(rec, req)

	var resp struct {
		Allow *bool `json:"Allow"`
	}

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp), "every answer carries an admit response")
	require.NotNil(t, resp.Allow)
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"))

	return rec, *resp.Allow
}

// Spec "Verify endpoint / Malformed request": never admits, never fans out.
func TestHandlerRejectsMalformed(t *testing.T) {
	valid := `{"NodePublic":"` + testKey(30) + `","Source":"10.0.0.1"}`

	tests := []struct {
		name   string
		method string
		body   string
		status int
	}{
		{name: "GET", method: http.MethodGet, body: "", status: http.StatusMethodNotAllowed},
		{name: "oversized", method: http.MethodPost, body: valid + strings.Repeat(" ", MaxBodyBytes), status: http.StatusRequestEntityTooLarge},
		{name: "empty", method: http.MethodPost, body: "", status: http.StatusBadRequest},
		{name: "not JSON", method: http.MethodPost, body: "{", status: http.StatusBadRequest},
		{name: "missing key", method: http.MethodPost, body: `{"Source":"10.0.0.1"}`, status: http.StatusBadRequest},
		{name: "raw hex key", method: http.MethodPost, body: `{"NodePublic":"` + strings.Repeat("a", 64) + `"}`, status: http.StatusBadRequest},
		{name: "short key", method: http.MethodPost, body: `{"NodePublic":"nodekey:abcd"}`, status: http.StatusBadRequest},
		{name: "uppercase key", method: http.MethodPost, body: `{"NodePublic":"nodekey:` + strings.Repeat("A", 64) + `"}`, status: http.StatusBadRequest},
		{name: "bad source", method: http.MethodPost, body: `{"NodePublic":"` + testKey(30) + `","Source":"not-an-ip"}`, status: http.StatusBadRequest},
		{name: "trailing garbage", method: http.MethodPost, body: valid + "x", status: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lister := &staticLister{targets: []Target{admitting(t).target("alpha")}}
			f, m := newTestFanout(t, lister, fastConfig())

			rec, allow := serve(t, f, tt.method, tt.body)

			require.Equal(t, tt.status, rec.Code)
			require.False(t, allow)
			require.Zero(t, lister.calls.Load(), "a malformed request must not reach the fan-out")
			require.InDelta(t, 1, counter(m.Decisions, DecisionDeny, ReasonMalformed), 0)
		})
	}
}

func TestHandlerAnswersDecision(t *testing.T) {
	seen := make(chan admitRequest, 1)

	tn := newTenant(t, func(w http.ResponseWriter, _ *http.Request, req admitRequest) {
		seen <- req
		allowJSON(w, true)
	})
	f, _ := newTestFanout(t, &staticLister{targets: []Target{tn.target("alpha")}}, fastConfig())

	rec, allow := serve(t, f, http.MethodPost, `{"NodePublic":"`+testKey(31)+`","Source":"10.0.0.1","Future":1}`)

	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, allow)
	require.Equal(t, admitRequest{NodePublic: testKey(31), Source: "10.0.0.1"}, <-seen,
		"tenants receive only the validated, re-encoded fields")
}

// The answer to a denied request is still 200 with Allow=false; the derper
// refuses the client either way.
func TestHandlerDenyIs200(t *testing.T) {
	f, _ := newTestFanout(t, &staticLister{}, fastConfig())

	rec, allow := serve(t, f, http.MethodPost, `{"NodePublic":"`+testKey(32)+`"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.False(t, allow)
}

func TestServerRoutesOnlyVerify(t *testing.T) {
	f, _ := newTestFanout(t, &staticLister{}, fastConfig())
	s := NewServer("127.0.0.1:0", f, logr.Discard())

	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/metrics", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)

	require.False(t, s.NeedLeaderElection(), "every replica answers /verify")
}

func TestServerStopsOnCancel(t *testing.T) {
	f, _ := newTestFanout(t, &staticLister{}, fastConfig())
	s := NewServer("127.0.0.1:0", f, logr.Discard())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- s.Start(ctx) }()

	cancel()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("verify server did not stop")
	}
}
