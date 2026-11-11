package verify

import (
	"errors"
	"io"
	"net/http"
)

// Path is the endpoint the derper's -verify-client-url points at.
const Path = "/verify"

// ServeHTTP answers POST /verify. Every answer carries an admit-response
// body; anything other than a validated request decided by the fan-out is
// a deny (spec "Verify endpoint / Malformed request").
func (f *Fanout) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		f.reject(w, http.StatusMethodNotAllowed)

		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		status := http.StatusBadRequest

		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}

		f.reject(w, status)

		return
	}

	req, err := ParseRequest(body)
	if err != nil {
		f.log.V(1).Info("malformed /verify request", "error", err.Error())
		f.reject(w, http.StatusBadRequest)

		return
	}

	d := f.Decide(r.Context(), req)
	writeResponse(w, http.StatusOK, d.Allow)
}

// reject answers a request that never reached the fan-out.
func (f *Fanout) reject(w http.ResponseWriter, status int) {
	f.metrics.Decisions.WithLabelValues(DecisionDeny, ReasonMalformed).Inc()
	writeResponse(w, status, false)
}

func writeResponse(w http.ResponseWriter, status int, allow bool) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(encodeResponse(allow))
}
