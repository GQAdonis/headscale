package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
	"github.com/juanfont/headscale/controlplane/internal/naming"
)

// The tenant admin Secret's name and data key. They equal
// controller.AdminKeySecretName and controller.AdminKeySecretKey (checked
// by a test); the controller package is not imported to keep this binary
// small. The name is fixed rather than read from status.adminKeySecret, so
// whoever can write Tenant status cannot point this server at another key.
const (
	adminKeySecretName = "headscale-admin"
	adminKeyDataKey    = "api-key"
)

// Errors returned by target resolution.
var (
	ErrNoTarget          = errors.New("no headscale target")
	ErrNoKubernetes      = errors.New("kubernetes is not configured")
	ErrTenantNotFound    = errors.New("tenant not found")
	ErrTenantNotReady    = errors.New("tenant is not provisioned yet")
	ErrConfirmMismatch   = errors.New("confirm does not match")
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrInsecureURL       = errors.New("insecure headscale url")
	ErrHostnameMismatch  = errors.New("tenant status.hostname is not the tenant's hostname")
	ErrOutputFileExists  = errors.New("output_file already exists; refusing to overwrite")
	ErrUnsafeOutputDir   = errors.New("unsafe output_file directory")
	ErrMalformedResponse = headscaleapi.ErrMalformedResponse
	ErrNotFound          = headscaleapi.ErrNotFound
)

// TargetArg is embedded in every headscale tool's input: the optional
// tenant whose instance the call goes to.
type TargetArg struct {
	Tenant string `json:"tenant,omitempty" jsonschema:"Tenant name whose headscale instance to use (needs Kubernetes access). Omit to use the server's direct --headscale-url target."`
}

func (a TargetArg) tenantName() string { return a.Tenant }

// headscaleInput is any input carrying a TargetArg.
type headscaleInput interface{ tenantName() string }

// target is one resolved headscale instance. apiKey stays in memory and is
// scrubbed from every error the tool returns.
type target struct {
	api    *headscaleapi.Client
	apiKey string
}

// addHeadscaleTool registers a tool that talks to a headscale instance: it
// resolves the target from the input, runs h, and scrubs the admin key
// from any error.
func addHeadscaleTool[In headscaleInput](s *Server, spec toolSpec, h func(context.Context, *target, In) (any, error)) {
	label := func(in In) string { return s.targetLabel(in) }

	addTool(s, spec, label, func(ctx context.Context, in In) (any, error) {
		t, err := s.resolve(ctx, in.tenantName())
		if err != nil {
			return nil, err
		}

		out, err := h(ctx, t, in)
		if err != nil {
			return nil, scrub(err, t.apiKey)
		}

		return out, nil
	})
}

// addKubeTool registers a tool that needs the Kubernetes client.
func addKubeTool[In any](
	s *Server,
	spec toolSpec,
	label func(In) string,
	h func(context.Context, client.Client, In) (any, error),
) {
	addTool(s, spec, label, func(ctx context.Context, in In) (any, error) {
		c, err := s.kube()
		if err != nil {
			return nil, err
		}

		return h(ctx, c, in)
	})
}

func (s *Server) kube() (client.Client, error) {
	if s.cfg.Kube == nil {
		return nil, fmt.Errorf("%w: start headscale-mcp with a reachable kubeconfig (--kubeconfig, --context)", ErrNoKubernetes)
	}

	c, err := s.cfg.Kube()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoKubernetes, err)
	}

	return c, nil
}

// targetLabel names the call's target for the log: the tenant, or the
// direct target's host.
func (s *Server) targetLabel(in headscaleInput) string {
	if name := in.tenantName(); name != "" {
		return "tenant/" + name
	}

	if u, err := url.Parse(s.cfg.HeadscaleURL); err == nil && u.Host != "" {
		return u.Host
	}

	return "none"
}

// resolve picks the instance for a call: the tenant's when tenant is set,
// otherwise the direct target.
func (s *Server) resolve(ctx context.Context, tenant string) (*target, error) {
	if tenant != "" {
		return s.resolveTenant(ctx, tenant)
	}

	if s.cfg.HeadscaleURL == "" || s.cfg.APIKey == "" {
		return nil, fmt.Errorf("%w: pass the tenant argument (needs Kubernetes access), "+
			"or start headscale-mcp with --headscale-url and --api-key-file "+
			"(or HEADSCALE_URL and HEADSCALE_API_KEY_FILE)", ErrNoTarget)
	}

	return newTarget(s.cfg.HeadscaleURL, s.cfg.APIKey)
}

// newTarget builds the client: headscaleapi's bounded HTTP client (no
// proxy, no redirects, capped bodies) with RequestTimeout.
func newTarget(baseURL, apiKey string) (*target, error) {
	httpClient := headscaleapi.NewHTTPClient()
	httpClient.Timeout = RequestTimeout

	api, err := headscaleapi.New(baseURL, apiKey, httpClient)
	if err != nil {
		return nil, scrub(err, apiKey)
	}

	return &target{api: api, apiKey: apiKey}, nil
}

// resolveTenant targets https://<status.hostname> with the admin key from
// Secret headscale-admin in tenant-<name>. Only the hostname comes from
// status, and it must be the tenant's own (see checkHostname); the
// namespace and Secret name are derived, never read from status.
func (s *Server) resolveTenant(ctx context.Context, name string) (*target, error) {
	if err := naming.Validate(name); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}

	c, err := s.kube()
	if err != nil {
		return nil, fmt.Errorf("tenant %q: %w", name, err)
	}

	tenant, err := getTenant(ctx, c, name)
	if err != nil {
		return nil, err
	}

	if err := checkHostname(name, tenant.Status.Hostname, s.cfg.BaseDomain); err != nil {
		return nil, err
	}

	key, err := readAdminKey(ctx, c, naming.Derive(name).Namespace, adminKeySecretName)
	if err != nil {
		return nil, fmt.Errorf("tenant %q: %w", name, err)
	}

	return newTarget(s.tenantURL(tenant.Status.Hostname), key)
}

func getTenant(ctx context.Context, c client.Client, name string) (*tenancyv1alpha1.Tenant, error) {
	var tenant tenancyv1alpha1.Tenant

	err := c.Get(ctx, types.NamespacedName{Name: name}, &tenant)
	if apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("%w: %q", ErrTenantNotFound, name)
	}

	if err != nil {
		return nil, fmt.Errorf("get tenant %q: %w", name, err)
	}

	return &tenant, nil
}

// checkHostname accepts host only if it is the tenant's hostname:
// exactly <name>.<baseDomain> when baseDomain is set, otherwise a valid DNS
// name starting with <name>.
func checkHostname(name, host, baseDomain string) error {
	if host == "" {
		return fmt.Errorf("%w: tenant %q has no status.hostname", ErrTenantNotReady, name)
	}

	if baseDomain != "" {
		if want := naming.DeriveFor(name, baseDomain).Hostname; host != want {
			return fmt.Errorf("%w: tenant %q reports %q, want %q", ErrHostnameMismatch, name, host, want)
		}

		return nil
	}

	if !strings.HasPrefix(host, name+".") || len(validation.IsDNS1123Subdomain(host)) > 0 {
		return fmt.Errorf("%w: tenant %q reports %q, want a DNS name %q (set --base-domain to pin it)",
			ErrHostnameMismatch, name, host, name+".<base-domain>")
	}

	return nil
}

func readAdminKey(ctx context.Context, c client.Client, namespace, name string) (string, error) {
	var secret corev1.Secret

	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret); err != nil {
		return "", fmt.Errorf("read admin secret %s/%s: %w", namespace, name, err)
	}

	key := strings.TrimSpace(string(secret.Data[adminKeyDataKey]))
	if key == "" {
		return "", fmt.Errorf("%w: admin secret %s/%s has no %q", ErrTenantNotReady, namespace, name, adminKeyDataKey)
	}

	return key, nil
}

// scrub replaces every occurrence of key in err's text. The error chain is
// kept so errors.Is still works.
func scrub(err error, key string) error {
	if err == nil || key == "" || !strings.Contains(err.Error(), key) {
		return err
	}

	return &scrubbedError{msg: strings.ReplaceAll(err.Error(), key, "[redacted]"), err: err}
}

type scrubbedError struct {
	msg string
	err error
}

func (e *scrubbedError) Error() string { return e.msg }
func (e *scrubbedError) Unwrap() error { return e.err }

// requireConfirm enforces safety rule 1: confirm must equal want exactly.
func requireConfirm(confirm, want, what string) error {
	if confirm != want {
		return fmt.Errorf("%w: set confirm to the %s %q exactly to proceed; nothing was changed", ErrConfirmMismatch, what, want)
	}

	return nil
}

// ValidateDirectURL checks a direct target: an http(s) URL with a host and
// no credentials. Plain http is accepted only for loopback hosts, or with
// insecureHTTP (the admin key would cross the network in clear).
func ValidateDirectURL(raw string, insecureHTTP bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: not a valid URL", ErrInsecureURL)
	}

	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: %q must be an http(s) URL with a host and no credentials", ErrInsecureURL, u.Redacted())
	}

	if u.Scheme == "http" && !insecureHTTP && !isLoopback(u.Hostname()) {
		return fmt.Errorf("%w: %q uses plain http to a non-loopback host; use https or pass --insecure-http", ErrInsecureURL, u.Redacted())
	}

	return nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}

var (
	numericIDPattern = regexp.MustCompile(`^[0-9]+$`)
	alnumIDPattern   = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

// numericID requires a node, user or pre-auth key id: digits only.
func numericID(name, value string) error {
	if !numericIDPattern.MatchString(value) {
		return fmt.Errorf("%w: %s must be a numeric id, got %q", ErrInvalidArgument, name, value)
	}

	return nil
}

// alnumID requires an OAuth client id or API key prefix: letters and
// digits only.
func alnumID(name, value string) error {
	if !alnumIDPattern.MatchString(value) {
		return fmt.Errorf("%w: %s must contain only letters and digits, got %q", ErrInvalidArgument, name, value)
	}

	return nil
}
