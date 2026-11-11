// Package fakeheadscale is test support: an in-memory stand-in for the
// parts of headscale's /api/v1 the control plane uses, served by
// net/http/httptest, plus a fake of the `headscale apikeys create` CLI.
//
// One Server holds many tenants. Each tenant's API lives under the path
// prefix /<namespace>, so a test points the reconciler's instance URL at
// Server.URL + "/" + namespace. The JSON shapes follow the OpenAPI document
// gen/client/v1 is generated from, so the real generated client is
// exercised.
//
// It is not used by the operator binary.
package fakeheadscale

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Server is a multi-tenant fake headscale API.
type Server struct {
	*httptest.Server

	mu      sync.Mutex
	tenants map[string]*tenant
	now     func() time.Time
}

type tenant struct {
	apiKeys     map[string]bool
	users       []user
	preAuthKeys []preAuthKey
	nextID      int

	calls Calls
}

type user struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

type preAuthKey struct {
	ID         string     `json:"id"`
	Key        string     `json:"key"`
	User       user       `json:"user"`
	Reusable   bool       `json:"reusable"`
	Ephemeral  bool       `json:"ephemeral"`
	Used       bool       `json:"used"`
	Expiration *time.Time `json:"expiration"`
	CreatedAt  time.Time  `json:"createdAt"`
	AclTags    []string   `json:"aclTags"`
}

// Calls counts API operations per tenant.
type Calls struct {
	Health           int
	Unauthorized     int
	ListUsers        int
	CreateUser       int
	CreatePreAuthKey int
	ListPreAuthKeys  int
	MintedAPIKeys    int
}

// New starts a Server; it is closed by the caller (t.Cleanup(s.Close)).
func New() *Server {
	s := &Server{tenants: map[string]*tenant{}, now: time.Now}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))

	return s
}

// BaseURL is the instance URL for a tenant namespace.
func (s *Server) BaseURL(namespace string) string {
	return s.URL + "/" + namespace
}

func (s *Server) tenantLocked(namespace string) *tenant {
	t, ok := s.tenants[namespace]
	if !ok {
		t = &tenant{apiKeys: map[string]bool{}}
		s.tenants[namespace] = t
	}

	return t
}

func randomHex(n int) string {
	b := make([]byte, n/2) //nolint:mnd // two hex digits per byte.
	_, _ = rand.Read(b)

	return hex.EncodeToString(b)
}

// MintAPIKey creates a valid admin key for a tenant, as
// `headscale apikeys create` would, and returns it.
func (s *Server) MintAPIKey(namespace string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)
	key := "hskey-api-" + randomHex(12) + "-" + randomHex(64) //nolint:mnd // headscale's identifier and secret lengths.
	t.apiKeys[key] = true
	t.calls.MintedAPIKeys++

	return key
}

// RevokeAPIKeys invalidates every admin key of a tenant.
func (s *Server) RevokeAPIKeys(namespace string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tenantLocked(namespace).apiKeys = map[string]bool{}
}

// MarkPreAuthKeysUsed marks every pre-auth key of a tenant as used, as a
// node registration would.
func (s *Server) MarkPreAuthKeysUsed(namespace string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)
	for i := range t.preAuthKeys {
		t.preAuthKeys[i].Used = true
	}
}

// ExpirePreAuthKeys sets every pre-auth key's expiration to the past.
func (s *Server) ExpirePreAuthKeys(namespace string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	past := s.now().Add(-time.Minute)

	t := s.tenantLocked(namespace)
	for i := range t.preAuthKeys {
		t.preAuthKeys[i].Expiration = &past
	}
}

// DeletePreAuthKeys forgets every pre-auth key of a tenant.
func (s *Server) DeletePreAuthKeys(namespace string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tenantLocked(namespace).preAuthKeys = nil
}

// Calls returns the operation counters of a tenant.
func (s *Server) Calls(namespace string) Calls {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.tenantLocked(namespace).calls
}

// Users returns the user names of a tenant.
func (s *Server) Users(namespace string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)
	names := make([]string, 0, len(t.users))

	for _, u := range t.users {
		names = append(names, u.Name)
	}

	return names
}

// PreAuthKeyValues returns every pre-auth key value of a tenant, so tests
// can check the values never leak.
func (s *Server) PreAuthKeyValues(namespace string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)
	keys := make([]string, 0, len(t.preAuthKeys))

	for _, k := range t.preAuthKeys {
		keys = append(keys, k.Key)
	}

	return keys
}

func writeJSON(w http.ResponseWriter, code int, contentType string, v any) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func problem(w http.ResponseWriter, code int) {
	writeJSON(w, code, "application/problem+json", map[string]any{"title": http.StatusText(code), "status": code})
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	namespace, path, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !ok {
		problem(w, http.StatusNotFound)

		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)

	token, hasBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !hasBearer || !t.apiKeys[token] {
		t.calls.Unauthorized++
		problem(w, http.StatusUnauthorized)

		return
	}

	switch r.Method + " /" + path {
	case "GET /api/v1/health":
		t.calls.Health++
		writeJSON(w, http.StatusOK, "application/json", map[string]bool{"databaseConnectivity": true})
	case "GET /api/v1/user":
		t.calls.ListUsers++
		s.listUsers(w, r, t)
	case "POST /api/v1/user":
		t.calls.CreateUser++
		s.createUser(w, r, t)
	case "GET /api/v1/preauthkey":
		t.calls.ListPreAuthKeys++
		masked := make([]preAuthKey, 0, len(t.preAuthKeys))

		for _, k := range t.preAuthKeys {
			k.Key = k.Key[:len("hskey-auth-")+12] + "-***" //nolint:mnd // identifier length.
			masked = append(masked, k)
		}

		writeJSON(w, http.StatusOK, "application/json", map[string]any{"preAuthKeys": masked})
	case "POST /api/v1/preauthkey":
		t.calls.CreatePreAuthKey++
		s.createPreAuthKey(w, r, t)
	default:
		problem(w, http.StatusNotFound)
	}
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, t *tenant) {
	name := r.URL.Query().Get("name")
	out := []user{}

	for _, u := range t.users {
		if name == "" || u.Name == name {
			out = append(out, u)
		}
	}

	writeJSON(w, http.StatusOK, "application/json", map[string]any{"users": out})
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request, t *tenant) {
	var body struct {
		Name string `json:"name"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
		problem(w, http.StatusBadRequest)

		return
	}

	for _, u := range t.users {
		if u.Name == body.Name {
			problem(w, http.StatusConflict)

			return
		}
	}

	t.nextID++
	u := user{ID: strconv.Itoa(t.nextID), Name: body.Name, CreatedAt: s.now().UTC()}
	t.users = append(t.users, u)

	writeJSON(w, http.StatusOK, "application/json", map[string]any{"user": u})
}

func (s *Server) createPreAuthKey(w http.ResponseWriter, r *http.Request, t *tenant) {
	var body struct {
		User       string     `json:"user"`
		Reusable   bool       `json:"reusable"`
		Ephemeral  bool       `json:"ephemeral"`
		Expiration *time.Time `json:"expiration"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		problem(w, http.StatusBadRequest)

		return
	}

	var owner *user

	for i := range t.users {
		if t.users[i].ID == body.User {
			owner = &t.users[i]
		}
	}

	if owner == nil {
		problem(w, http.StatusNotFound)

		return
	}

	t.nextID++
	k := preAuthKey{
		ID:         strconv.Itoa(t.nextID),
		Key:        "hskey-auth-" + randomHex(12) + "-" + randomHex(64), //nolint:mnd // headscale's lengths.
		User:       *owner,
		Reusable:   body.Reusable,
		Ephemeral:  body.Ephemeral,
		Expiration: body.Expiration,
		CreatedAt:  s.now().UTC(),
		AclTags:    []string{},
	}
	t.preAuthKeys = append(t.preAuthKeys, k)

	writeJSON(w, http.StatusOK, "application/json", map[string]any{"preAuthKey": k})
}
