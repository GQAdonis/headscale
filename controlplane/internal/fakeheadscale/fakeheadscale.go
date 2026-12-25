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
	nodes       []node
	nextID      int

	// databaseDown makes /health answer 500 and every authenticated call
	// 401, as headscale does when it cannot reach its database.
	databaseDown bool
	// signInLoaded makes /oidc/callback exist, as it does when headscale
	// reached its sign-in service while starting.
	signInLoaded bool
	// policy is the stored policy; "" means none. failPolicy makes the
	// instance refuse to store one.
	policy     string
	failPolicy bool
	// failExpire makes POST /api/v1/apikey/expire answer 500.
	failExpire bool
	// hangExpire, when non-nil, makes POST /api/v1/apikey/expire block,
	// as a hung instance would, until the request is cancelled or the
	// channel is closed by SetHangExpire(false).
	hangExpire chan struct{}

	calls      Calls
	adminCalls AdminCalls
}

type user struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Email      string    `json:"email"`
	ProviderID string    `json:"providerId"`
	CreatedAt  time.Time `json:"createdAt"`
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
	// Ready counts unauthenticated GET /health calls.
	Ready int
	// ExpiredAPIKeys counts successful POST /api/v1/apikey/expire calls.
	ExpiredAPIKeys int
	// SetPolicy counts accepted PUT /api/v1/policy calls.
	SetPolicy int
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

// RevokeAPIKeys deletes every admin key of a tenant (the instance no longer
// knows them; expiring one answers 404).
func (s *Server) RevokeAPIKeys(namespace string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tenantLocked(namespace).apiKeys = map[string]bool{}
}

// SetDatabaseDown simulates the instance losing (down=true) or regaining
// its database.
func (s *Server) SetDatabaseDown(namespace string, down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tenantLocked(namespace).databaseDown = down
}

// SetSignInLoaded makes the instance run with or without its sign-in
// service.
func (s *Server) SetSignInLoaded(namespace string, loaded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tenantLocked(namespace).signInLoaded = loaded
}

// Policy returns a tenant's stored policy.
func (s *Server) Policy(namespace string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.tenantLocked(namespace).policy
}

// SetPolicy replaces a tenant's stored policy, as somebody with its admin
// key could.
func (s *Server) SetPolicy(namespace, policy string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tenantLocked(namespace).policy = policy
}

// SetFailPolicy makes the instance refuse policies (true) or accept them.
func (s *Server) SetFailPolicy(namespace string, fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tenantLocked(namespace).failPolicy = fail
}

// SignInUser adds a user as a first sign-in does.
func (s *Server) SignInUser(namespace, name, email, providerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)
	t.nextID++
	t.users = append(t.users, user{
		ID: strconv.Itoa(t.nextID), Name: name, Email: email, ProviderID: providerID, CreatedAt: s.now().UTC(),
	})
}

// SetFailExpire makes API key expiry fail (true) or succeed again.
func (s *Server) SetFailExpire(namespace string, fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tenantLocked(namespace).failExpire = fail
}

// SetHangExpire makes API key expiry block until the request is cancelled
// (true) or answer normally again.
func (s *Server) SetHangExpire(namespace string, hang bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)

	switch {
	case hang && t.hangExpire == nil:
		t.hangExpire = make(chan struct{})
	case !hang && t.hangExpire != nil:
		close(t.hangExpire)
		t.hangExpire = nil
	}
}

// APIKeyValid reports whether key is a live (unexpired) admin key.
func (s *Server) APIKeyValid(namespace, key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.tenantLocked(namespace).apiKeys[key]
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

// problem answers an error the way headscale's v1 API does: 0.29's body
// {"code", "message", "details"} with the matching gRPC code, and a plain-text
// "Unauthorized" for a missing or bad API key.
func problem(w http.ResponseWriter, code int) {
	if code == http.StatusUnauthorized {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(code)
		_, _ = w.Write([]byte("Unauthorized"))

		return
	}

	writeJSON(w, code, "application/json", map[string]any{
		"code":    grpcCode(code),
		"message": http.StatusText(code),
		"details": []any{},
	})
}

// grpcCode maps an HTTP status to the gRPC code headscale reports with it.
func grpcCode(status int) int {
	switch status {
	case http.StatusBadRequest:
		return 3 // InvalidArgument
	case http.StatusNotFound:
		return 5 // NotFound
	case http.StatusConflict:
		return 6 // AlreadyExists
	case http.StatusForbidden:
		return 7 // PermissionDenied
	case http.StatusServiceUnavailable:
		return 14 // Unavailable
	default:
		return 13 // Internal
	}
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	namespace, path, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !ok {
		problem(w, http.StatusNotFound)

		return
	}

	// A hung expiry blocks without holding the lock, so the rest of the
	// fake keeps answering.
	if r.Method == http.MethodPost && path == "api/v1/apikey/expire" {
		if release := s.expireHang(namespace); release != nil {
			select {
			case <-r.Context().Done():
			case <-release:
			}

			problem(w, http.StatusServiceUnavailable)

			return
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)

	// Unauthenticated, like headscale's /health: 200 only with a database.
	if r.Method == http.MethodGet && path == "health" {
		t.calls.Ready++

		if t.databaseDown {
			writeJSON(w, http.StatusInternalServerError, "application/health+json", map[string]string{"status": "fail"})

			return
		}

		writeJSON(w, http.StatusOK, "application/health+json", map[string]string{"status": "pass"})

		return
	}

	// Unauthenticated: 400 without a sign-in in progress, 404 when headscale
	// runs without a sign-in service.
	if r.Method == http.MethodGet && path == "oidc/callback" {
		if t.signInLoaded {
			problem(w, http.StatusBadRequest)
		} else {
			problem(w, http.StatusNotFound)
		}

		return
	}

	token, hasBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !hasBearer || !t.apiKeys[token] || t.databaseDown {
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
	case "POST /api/v1/apikey/expire":
		s.expireAPIKey(w, r, t)
	case "GET /api/v1/policy":
		if t.policy == "" {
			problem(w, http.StatusInternalServerError)

			return
		}

		writeJSON(w, http.StatusOK, "application/json", map[string]string{"policy": t.policy})
	case "PUT /api/v1/policy":
		s.setPolicy(w, r, t)
	default:
		if !s.serveAdmin(w, r, t, path) {
			problem(w, http.StatusNotFound)
		}
	}
}

func (s *Server) setPolicy(w http.ResponseWriter, r *http.Request, t *tenant) {
	var body struct {
		Policy string `json:"policy"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Policy == "" || t.failPolicy {
		problem(w, http.StatusBadRequest)

		return
	}

	t.policy = body.Policy
	t.calls.SetPolicy++

	writeJSON(w, http.StatusOK, "application/json", map[string]string{"policy": t.policy})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, t *tenant) {
	name := r.URL.Query().Get("name")
	id := r.URL.Query().Get("id")
	out := []user{}

	for _, u := range t.users {
		if (name == "" || u.Name == name) && (id == "" || u.ID == id) {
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
		if u.Name == body.Name && u.ProviderID == "" {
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

// expireAPIKey expires the key whose identifier (or legacy prefix) is the
// request's prefix, as headscale's lookup by display prefix does. Like
// headscale (hscontrol/db/api_key.go, ExpireAPIKey), expiring a key that is
// already expired succeeds again (the row still exists); only a key the
// instance does not know at all is 404.
func (s *Server) expireAPIKey(w http.ResponseWriter, r *http.Request, t *tenant) {
	var body struct {
		Prefix string `json:"prefix"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Prefix == "" {
		problem(w, http.StatusBadRequest)

		return
	}

	if t.failExpire {
		problem(w, http.StatusInternalServerError)

		return
	}

	prefix := strings.TrimPrefix(body.Prefix, "hskey-api-")

	for key := range t.apiKeys {
		if strings.HasPrefix(key, "hskey-api-"+prefix+"-") || strings.HasPrefix(key, prefix+".") {
			t.apiKeys[key] = false
			t.calls.ExpiredAPIKeys++
			writeJSON(w, http.StatusOK, "application/json", map[string]any{})

			return
		}
	}

	problem(w, http.StatusNotFound)
}

// ExpireAPIKey expires key directly (as `headscale apikeys expire` would);
// the key stays known to the instance, so a later expiry call succeeds.
func (s *Server) ExpireAPIKey(namespace, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)
	if _, ok := t.apiKeys[key]; ok {
		t.apiKeys[key] = false
	}
}

func (s *Server) expireHang(namespace string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.tenantLocked(namespace).hangExpire
}
