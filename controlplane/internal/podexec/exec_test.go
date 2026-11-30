package podexec

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

func TestLimitedBuffer(t *testing.T) {
	b := &LimitedBuffer{Limit: 4}

	n, err := b.Write([]byte("ab"))
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.False(t, b.Overflowed())

	n, err = b.Write([]byte("cdef"))
	require.NoError(t, err)
	require.Equal(t, 4, n, "overflow must not fail the stream")
	require.True(t, b.Overflowed())
	require.Equal(t, "abcd", string(b.Bytes()))
	require.Equal(t, 4, b.Len())

	_, err = b.Write([]byte("g"))
	require.NoError(t, err)
	require.Equal(t, "abcd", string(b.Bytes()))
}

// A WebSocket exec the API server refuses (403, as Kubernetes 1.35 does for
// a ServiceAccount with create but not get on pods/exec) must fall back to
// SPDY. The error comes from client-go's real WebSocket executor, so this
// fails if the predicate checks a type client-go no longer returns.
func TestShouldFallback_WebSocketUpgradeRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure",` +
			`"message":"pods \"p\" is forbidden: cannot get resource \"pods/exec\"","reason":"Forbidden","code":403}`))
	}))
	t.Cleanup(srv.Close)

	ws, err := remotecommand.NewWebSocketExecutor(&rest.Config{Host: srv.URL}, "GET",
		srv.URL+"/api/v1/namespaces/n/pods/p/exec?command=true&stdout=true")
	require.NoError(t, err)

	streamErr := ws.StreamWithContext(t.Context(), remotecommand.StreamOptions{Stdout: &LimitedBuffer{Limit: 16}})
	require.Error(t, streamErr)
	require.True(t, shouldFallback(fmt.Errorf("wrapped: %w", streamErr)), "403 on the WebSocket upgrade must fall back to SPDY: %v", streamErr)
}

func TestShouldFallback_OtherErrors(t *testing.T) {
	require.False(t, shouldFallback(nil))
	require.False(t, shouldFallback(errors.New("command terminated with exit code 1")))
}
