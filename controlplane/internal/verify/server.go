package verify

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// Server timeouts. The derper's whole call is bounded at 5 s, so slow
// clients are cut off well before they can hold connections open.
const (
	readHeaderTimeout = 2 * time.Second
	readTimeout       = 5 * time.Second
	writeTimeout      = 10 * time.Second
	idleTimeout       = 60 * time.Second
	maxHeaderBytes    = 8 << 10
	shutdownTimeout   = 5 * time.Second
)

// Server is the /verify listener, a separate port from the metrics and
// health servers so a NetworkPolicy can admit only derper pods to it
// (design decision 5). It is added to the manager as a Runnable.
type Server struct {
	addr    string
	handler http.Handler
	log     logr.Logger
}

var (
	_ manager.Runnable               = (*Server)(nil)
	_ manager.LeaderElectionRunnable = (*Server)(nil)
)

// NewServer serves handler at Path on addr; every other path is 404.
func NewServer(addr string, handler http.Handler, log logr.Logger) *Server {
	mux := http.NewServeMux()
	mux.Handle(Path, handler)

	return &Server{addr: addr, handler: mux, log: log}
}

// NeedLeaderElection is false: every replica answers /verify from its own
// informer cache, so the Service can load-balance across replicas.
func (s *Server) NeedLeaderElection() bool {
	return false
}

// Start serves until ctx is cancelled, then shuts down gracefully.
func (s *Server) Start(ctx context.Context) error {
	var lc net.ListenConfig

	// Listening is immediate; a cancelled ctx is handled below by a
	// graceful shutdown rather than a listen error.
	ln, err := lc.Listen(context.WithoutCancel(ctx), "tcp", s.addr)
	if err != nil {
		return fmt.Errorf("verify server: listen on %s: %w", s.addr, err)
	}

	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	served := make(chan error, 1)

	go func() { served <- srv.Serve(ln) }()

	s.log.Info("serving DERP client verification", "addr", ln.Addr().String(), "path", Path)

	select {
	case err := <-served:
		return fmt.Errorf("verify server stopped: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("verify server shutdown: %w", err)
	}

	if err := <-served; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("verify server: %w", err)
	}

	return nil
}
