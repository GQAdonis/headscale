package fakeheadscale

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// node is the part of headscale's v1 Node the fake serves.
type node struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	GivenName   string    `json:"givenName"`
	User        user      `json:"user"`
	IPAddresses []string  `json:"ipAddresses"`
	Tags        []string  `json:"tags"`
	CreatedAt   time.Time `json:"createdAt"`
}

// apiKeyEntry is a v1 ApiKey listing row.
type apiKeyEntry struct {
	ID         string     `json:"id"`
	Prefix     string     `json:"prefix"`
	Expiration *time.Time `json:"expiration"`
	CreatedAt  *time.Time `json:"createdAt"`
	LastSeen   *time.Time `json:"lastSeen"`
}

// Admin call counters, read with AdminCalls.
type AdminCalls struct {
	DeleteUser   int
	DeleteNode   int
	CreateAPIKey int
}

// SeedUser adds a user to a tenant and returns its id.
func (s *Server) SeedUser(namespace, name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)
	t.nextID++
	u := user{ID: strconv.Itoa(t.nextID), Name: name, CreatedAt: s.now().UTC()}
	t.users = append(t.users, u)

	return u.ID
}

// SeedNode adds a node with the given given-name, owned by the user called
// userName (created if absent), and returns the node id.
func (s *Server) SeedNode(namespace, givenName, userName string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)

	var owner user

	for _, u := range t.users {
		if u.Name == userName {
			owner = u
		}
	}

	if owner.ID == "" {
		t.nextID++
		owner = user{ID: strconv.Itoa(t.nextID), Name: userName, CreatedAt: s.now().UTC()}
		t.users = append(t.users, owner)
	}

	t.nextID++
	n := node{
		ID:          strconv.Itoa(t.nextID),
		Name:        givenName,
		GivenName:   givenName,
		User:        owner,
		IPAddresses: []string{"100.64.0." + strconv.Itoa(t.nextID)},
		Tags:        []string{},
		CreatedAt:   s.now().UTC(),
	}
	t.nodes = append(t.nodes, n)

	return n.ID
}

// NodeIDs returns the node ids of a tenant.
func (s *Server) NodeIDs(namespace string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	t := s.tenantLocked(namespace)
	ids := make([]string, 0, len(t.nodes))

	for _, n := range t.nodes {
		ids = append(ids, n.ID)
	}

	return ids
}

// AdminCalls returns the admin operation counters of a tenant.
func (s *Server) AdminCalls(namespace string) AdminCalls {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.tenantLocked(namespace).adminCalls
}

// serveAdmin handles the admin endpoints beyond what the operator uses
// (for cmd/headscale-mcp tests). It reports whether it handled the path.
// The caller holds s.mu.
func (s *Server) serveAdmin(w http.ResponseWriter, r *http.Request, t *tenant, path string) bool {
	switch {
	case r.Method == http.MethodGet && path == "api/v1/apikey":
		s.listAPIKeys(w, t)
	case r.Method == http.MethodPost && path == "api/v1/apikey":
		t.adminCalls.CreateAPIKey++
		key := "hskey-api-" + randomHex(12) + "-" + randomHex(64) //nolint:mnd // headscale's lengths.
		t.apiKeys[key] = true
		writeJSON(w, http.StatusOK, "application/json", map[string]string{"apiKey": key})
	case r.Method == http.MethodGet && path == "api/v1/node":
		writeJSON(w, http.StatusOK, "application/json", map[string]any{"nodes": t.nodesFor(r.URL.Query().Get("user"))})
	case r.Method == http.MethodPost && strings.HasPrefix(path, "api/v1/node/") && strings.HasSuffix(path, "/tags"):
		s.setTags(w, r, t, strings.TrimSuffix(strings.TrimPrefix(path, "api/v1/node/"), "/tags"))
	case strings.HasPrefix(path, "api/v1/node/"):
		return s.serveNode(w, r, t, strings.TrimPrefix(path, "api/v1/node/"))
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "api/v1/user/"):
		s.deleteUser(w, t, strings.TrimPrefix(path, "api/v1/user/"))
	default:
		return false
	}

	return true
}

func (s *Server) listAPIKeys(w http.ResponseWriter, t *tenant) {
	out := []apiKeyEntry{}

	for key, live := range t.apiKeys {
		id, _, _ := strings.Cut(strings.TrimPrefix(key, "hskey-api-"), "-")
		// headscale lists the masked display prefix, never the bare id.
		entry := apiKeyEntry{ID: id, Prefix: "hskey-api-" + id + "-***"}

		if !live {
			past := s.now().Add(-time.Minute)
			entry.Expiration = &past
		}

		out = append(out, entry)
	}

	writeJSON(w, http.StatusOK, "application/json", map[string]any{"apiKeys": out})
}

func (t *tenant) nodesFor(userName string) []node {
	out := []node{}

	for _, n := range t.nodes {
		if userName == "" || n.User.Name == userName {
			out = append(out, n)
		}
	}

	return out
}

func (s *Server) serveNode(w http.ResponseWriter, r *http.Request, t *tenant, id string) bool {
	if strings.Contains(id, "/") {
		return false
	}

	for i, n := range t.nodes {
		if n.ID != id {
			continue
		}

		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, "application/json", map[string]any{"node": n})
		case http.MethodDelete:
			t.adminCalls.DeleteNode++
			t.nodes = append(t.nodes[:i], t.nodes[i+1:]...)
			writeJSON(w, http.StatusOK, "application/json", map[string]any{})
		default:
			return false
		}

		return true
	}

	problem(w, http.StatusNotFound)

	return true
}

func (s *Server) deleteUser(w http.ResponseWriter, t *tenant, id string) {
	for i, u := range t.users {
		if u.ID == id {
			t.adminCalls.DeleteUser++
			t.users = append(t.users[:i], t.users[i+1:]...)
			writeJSON(w, http.StatusOK, "application/json", map[string]any{})

			return
		}
	}

	problem(w, http.StatusNotFound)
}

// setTags replaces a node's tags. Like headscale (hscontrol/api/v1/nodes.go,
// setTags), an empty list is refused: a tagged node cannot become untagged.
func (s *Server) setTags(w http.ResponseWriter, r *http.Request, t *tenant, id string) {
	var body struct {
		Tags []string `json:"tags"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Tags) == 0 {
		problem(w, http.StatusBadRequest)

		return
	}

	for i := range t.nodes {
		if t.nodes[i].ID == id {
			t.nodes[i].Tags = body.Tags
			writeJSON(w, http.StatusOK, "application/json", map[string]any{"node": t.nodes[i]})

			return
		}
	}

	problem(w, http.StatusNotFound)
}
