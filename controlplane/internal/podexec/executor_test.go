package podexec

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/remotecommand"
	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream/wsstream"
)

// Executor-level regression tests (final review W-01): the fallback from
// WebSocket to SPDY as Exec wires it, and Exec's handling of the command's
// output, against an in-process API server stand-in.

// secretOutput stands for command output that must never reach an error.
const secretOutput = "hskey-api-abcdef123456-SECRETSECRETSECRETSECRET"

func testRequest() Request {
	return Request{Namespace: "tenant-alpha", Pod: "headscale-0", Container: "headscale", Command: []string{"headscale", "apikeys", "create"}}
}

// execResponse is what the fake exec endpoint does once the WebSocket is
// open: the bytes it writes to stdout and stderr and its exit code.
type execResponse struct {
	stdout   []byte
	stderr   []byte
	exitCode int
}

// serveWebSocketExec answers an exec request over the v5 WebSocket protocol
// as the kubelet would, with resp.
func serveWebSocketExec(t *testing.T, w http.ResponseWriter, req *http.Request, resp execResponse) {
	t.Helper()

	conn := wsstream.NewConn(map[string]wsstream.ChannelProtocolConfig{
		remotecommand.StreamProtocolV5Name: {
			Binary: true,
			Channels: []wsstream.ChannelType{
				wsstream.IgnoreChannel, // stdin (not requested)
				wsstream.WriteChannel,  // stdout
				wsstream.WriteChannel,  // stderr
				wsstream.WriteChannel,  // error
				wsstream.ReadChannel,   // resize
			},
		},
	})

	_, streams, err := conn.Open(w, req)
	if err != nil {
		t.Errorf("open WebSocket exec: %v", err)

		return
	}
	defer func() { _ = conn.Close() }()

	// An empty message tells the client the connection is established.
	_, _ = streams[remotecommand.StreamStdOut].Write([]byte{})
	_, _ = streams[remotecommand.StreamStdOut].Write(resp.stdout)
	_, _ = streams[remotecommand.StreamStdErr].Write(resp.stderr)

	if resp.exitCode == 0 {
		return
	}

	status, err := json.Marshal(metav1.Status{
		Status: metav1.StatusFailure,
		Reason: remotecommand.NonZeroExitCodeReason,
		Details: &metav1.StatusDetails{Causes: []metav1.StatusCause{{
			Type:    remotecommand.ExitCodeCauseType,
			Message: strconv.Itoa(resp.exitCode),
		}}},
	})
	if err != nil {
		t.Errorf("marshal status: %v", err)

		return
	}

	_, _ = streams[remotecommand.StreamErr].Write(status)
}

func newTestExecutor(t *testing.T, handler http.HandlerFunc) *Executor {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	e, err := New(&rest.Config{Host: srv.URL})
	require.NoError(t, err)

	return e
}

func TestExec_ReturnsStdoutAndCountsStderr(t *testing.T) {
	e := newTestExecutor(t, func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, http.MethodGet, req.Method, "the WebSocket executor is tried first")
		assert.True(t, strings.HasSuffix(req.URL.Path, "/namespaces/tenant-alpha/pods/headscale-0/exec"), req.URL.Path)
		serveWebSocketExec(t, w, req, execResponse{stdout: []byte(`"` + secretOutput + `"` + "\n"), stderr: []byte("warning\n")})
	})

	res, err := e.Exec(t.Context(), testRequest())
	require.NoError(t, err)
	require.Equal(t, `"`+secretOutput+`"`+"\n", string(res.Stdout))
	require.Equal(t, len("warning\n"), res.StderrBytes)
}

// Output beyond MaxOutput is an error that carries no output.
func TestExec_OutputTooLarge(t *testing.T) {
	e := newTestExecutor(t, func(w http.ResponseWriter, req *http.Request) {
		big := strings.Repeat(secretOutput, MaxOutput/len(secretOutput)+2)
		serveWebSocketExec(t, w, req, execResponse{stdout: []byte(big)})
	})

	res, err := e.Exec(t.Context(), testRequest())
	require.ErrorIs(t, err, ErrOutputTooLarge)
	require.Empty(t, res.Stdout)
	require.NotContains(t, err.Error(), secretOutput)
}

// A non-zero exit is an error naming the exit code and the stderr size,
// never stdout or stderr content.
func TestExec_NonZeroExitHidesOutput(t *testing.T) {
	e := newTestExecutor(t, func(w http.ResponseWriter, req *http.Request) {
		serveWebSocketExec(t, w, req, execResponse{
			stdout:   []byte(secretOutput),
			stderr:   []byte("error: " + secretOutput),
			exitCode: 2,
		})
	})

	res, err := e.Exec(t.Context(), testRequest())
	require.Error(t, err)
	require.Empty(t, res.Stdout)
	require.Contains(t, err.Error(), "exit code 2")
	require.Contains(t, err.Error(), "stderr "+strconv.Itoa(len("error: "+secretOutput))+" bytes, not shown")
	require.NotContains(t, err.Error(), secretOutput)
}

// A WebSocket upgrade the API server refuses (403: Kubernetes 1.35
// authorizes the GET upgrade as verb get on pods/exec, and the operator
// holds only create) must be retried over SPDY's POST. This exercises the
// executor exactly as Exec builds it; the predicate alone is pinned by
// TestShouldFallback_WebSocketUpgradeRefused.
func TestExec_WebSocketForbiddenFallsBackToSPDY(t *testing.T) {
	var (
		mu      sync.Mutex
		methods []string
	)

	e := newTestExecutor(t, func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		methods = append(methods, req.Method)
		mu.Unlock()

		// Refuse both: the GET as Kubernetes does for a missing get verb,
		// and the POST so the test does not need an SPDY server.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure",` +
			`"message":"forbidden","reason":"Forbidden","code":403}`))
	})

	_, err := e.Exec(t.Context(), testRequest())
	require.Error(t, err)

	mu.Lock()
	defer mu.Unlock()

	require.NotEmpty(t, methods)
	require.Equal(t, http.MethodGet, methods[0], "the WebSocket executor is tried first")
	require.Contains(t, methods[1:], http.MethodPost, "a refused WebSocket upgrade must be retried over SPDY (POST)")
}
