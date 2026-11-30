// Package podexec runs a command in a pod container through the
// Kubernetes pods/exec subresource and returns its stdout.
//
// It follows client-go's current guidance (as kubectl does): the WebSocket
// executor first, falling back to SPDY when the API server or a proxy
// cannot upgrade the connection.
//
// Output is treated as secret: it is returned to the caller and never
// logged, and errors never include it. Callers that need to explain a
// failure get byte counts, not content.
package podexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/streaming/pkg/httpstream"
)

// MaxOutput bounds captured stdout and stderr each. The command the
// operator runs prints well under 1 KiB.
const MaxOutput = 64 << 10

// ErrOutputTooLarge means the command wrote more than MaxOutput bytes.
var ErrOutputTooLarge = errors.New("exec output exceeds limit")

// Request names the command to run.
type Request struct {
	Namespace string
	Pod       string
	Container string
	Command   []string
}

// Result is the captured output.
type Result struct {
	Stdout []byte
	// StderrBytes is the number of bytes written to stderr; the content is
	// discarded so it can never reach a log.
	StderrBytes int
}

// Executor runs commands in pods.
type Executor struct {
	config    *rest.Config
	clientset kubernetes.Interface
}

// New returns an Executor using the operator's REST config.
func New(config *rest.Config) (*Executor, error) {
	cs, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create clientset: %w", err)
	}

	return &Executor{config: config, clientset: cs}, nil
}

// Exec runs req and returns its output. A non-zero exit is an error.
func (e *Executor) Exec(ctx context.Context, req Request) (Result, error) {
	execReq := e.clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Namespace(req.Namespace).
		Name(req.Pod).
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: req.Container,
			Command:   req.Command,
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec)

	spdy, err := remotecommand.NewSPDYExecutor(e.config, "POST", execReq.URL())
	if err != nil {
		return Result{}, fmt.Errorf("create SPDY executor: %w", err)
	}

	ws, err := remotecommand.NewWebSocketExecutor(e.config, "GET", execReq.URL().String())
	if err != nil {
		return Result{}, fmt.Errorf("create WebSocket executor: %w", err)
	}

	exec, err := remotecommand.NewFallbackExecutor(ws, spdy, shouldFallback)
	if err != nil {
		return Result{}, fmt.Errorf("create exec fallback: %w", err)
	}

	stdout := &LimitedBuffer{Limit: MaxOutput}
	stderr := &LimitedBuffer{Limit: MaxOutput}

	streamErr := exec.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: stdout, Stderr: stderr})
	if streamErr != nil {
		// The stream error names the exit code or transport failure; it never
		// carries the command's output.
		return Result{}, fmt.Errorf("exec in %s/%s (stderr %d bytes, not shown): %w",
			req.Namespace, req.Pod, stderr.Len(), streamErr)
	}

	if stdout.Overflowed() || stderr.Overflowed() {
		return Result{}, ErrOutputTooLarge
	}

	return Result{Stdout: stdout.Bytes(), StderrBytes: stderr.Len()}, nil
}

// shouldFallback reports whether a WebSocket exec failure should be retried
// over SPDY: the upgrade was refused or an HTTPS proxy broke it.
//
// The error types live in k8s.io/streaming/pkg/httpstream, which client-go
// (v0.37+) returns. The same-named predicates in
// k8s.io/apimachinery/pkg/util/httpstream check a different type and never
// match, which silently disabled the fallback (boundary run 2026-11-12:
// Kubernetes 1.35 authorizes the WebSocket GET upgrade as verb get on
// pods/exec, the operator holds only create, and SPDY's POST was never
// tried). TestShouldFallback_WebSocketUpgradeRefused pins this.
func shouldFallback(err error) bool {
	return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
}

// LimitedBuffer keeps at most Limit bytes and records overflow instead of
// failing the stream.
type LimitedBuffer struct {
	Limit    int
	buf      bytes.Buffer
	overflow bool
}

// Write implements io.Writer.
func (b *LimitedBuffer) Write(p []byte) (int, error) {
	room := b.Limit - b.buf.Len()
	if len(p) > room {
		b.overflow = true
		if room > 0 {
			b.buf.Write(p[:room])
		}

		return len(p), nil
	}

	return b.buf.Write(p)
}

// Bytes returns the kept bytes.
func (b *LimitedBuffer) Bytes() []byte { return b.buf.Bytes() }

// Len returns the number of kept bytes.
func (b *LimitedBuffer) Len() int { return b.buf.Len() }

// Overflowed reports whether writes exceeded Limit.
func (b *LimitedBuffer) Overflowed() bool { return b.overflow }
