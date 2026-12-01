package mcpserver

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/fakeheadscale"
	"github.com/juanfont/headscale/controlplane/internal/testenv"
)

const (
	tenantName      = "alpha"
	tenantNamespace = "tenant-alpha"
	tenantHost      = "alpha.example.test"
	directNamespace = "direct"
)

// fixture is one test world: a fake headscale holding a direct instance and
// tenant alpha's instance, and a fake cluster holding Tenant alpha.
type fixture struct {
	hs        *fakeheadscale.Server
	kube      client.Client
	directKey string
	tenantKey string
	logs      *syncBuffer
}

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func newFixture(t *testing.T, objs ...client.Object) *fixture {
	t.Helper()

	hs := fakeheadscale.New()
	t.Cleanup(hs.Close)

	f := &fixture{
		hs:        hs,
		directKey: hs.MintAPIKey(directNamespace),
		tenantKey: hs.MintAPIKey(tenantNamespace),
		logs:      &syncBuffer{},
	}

	scheme, err := testenv.Scheme()
	require.NoError(t, err)

	base := []client.Object{readyTenant(tenantName), adminSecret(f.tenantKey)}
	f.kube = fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&tenancyv1alpha1.Tenant{}).
		WithObjects(append(base, objs...)...).
		Build()

	return f
}

func readyTenant(name string) *tenancyv1alpha1.Tenant {
	return &tenancyv1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: tenancyv1alpha1.TenantStatus{
			Namespace:      "tenant-" + name,
			Hostname:       name + ".example.test",
			AdminKeySecret: adminKeySecretName,
			Conditions: []metav1.Condition{{
				Type: tenancyv1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: tenancyv1alpha1.ReasonSucceeded,
				Message: "all stages ready", LastTransitionTime: metav1.Now(),
			}},
		},
	}
}

func adminSecret(key string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: tenantNamespace, Name: adminKeySecretName},
		Data:       map[string][]byte{adminKeyDataKey: []byte(key)},
	}
}

// server builds a Server for the fixture. direct adds the direct target;
// withKube adds the fake cluster.
func (f *fixture) server(readOnly, direct, withKube bool, opts ...func(*Config)) *Server {
	cfg := Config{
		ReadOnly: readOnly,
		Logger:   slog.New(slog.NewTextHandler(f.logs, nil)),
	}

	if direct {
		cfg.HeadscaleURL = f.hs.BaseURL(directNamespace)
		cfg.APIKey = f.directKey
	}

	if withKube {
		cfg.Kube = func() (client.Client, error) { return f.kube, nil }
	}

	for _, opt := range opts {
		opt(&cfg)
	}

	s := New(cfg)
	s.tenantURL = func(hostname string) string {
		label, _, _ := strings.Cut(hostname, ".")

		return f.hs.BaseURL("tenant-" + label)
	}

	return s
}

// privileged enables the privileged tools.
func privileged(cfg *Config) { cfg.AllowPrivilegedWrites = true }

// connect returns a client session to s over in-memory transports.
func connect(t *testing.T, s *Server) *mcp.ClientSession {
	t.Helper()

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()

	ss, err := s.MCP().Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })

	c := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.0.1"}, nil)
	cs, err := c.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	return cs
}

// call invokes a tool and returns the result and its text content.
func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)

	var text strings.Builder

	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}

	return res, text.String()
}

// toolNames lists the tools a session sees.
func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()

	res, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)

	names := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}

	return names
}
