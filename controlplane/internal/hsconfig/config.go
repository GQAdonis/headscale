// Package hsconfig renders the headscale configuration for one tenant.
//
// It is pure: no Kubernetes or network access. It mirrors the headscale
// configuration rules that matter for tenants (server_url vs
// dns.base_domain, prefix ranges) without importing hscontrol, which the
// control plane may not do (constraint controlplane-isolated-from-core).
//
// The rendered files hold no credentials. Database settings and the
// password reach headscale only through HEADSCALE_DATABASE_* environment
// variables sourced from the tenant's headscale-db Secret; config.yaml
// carries only database.type so a missing environment fails loudly instead
// of silently falling back to SQLite.
//
// Only keys that mean the same in headscale 0.29.x and 0.30 are emitted
// (no gRPC keys: gRPC is removed in 0.30; no tls block: TLS terminates at
// the Gateway), so the pinned release image and an image built from this
// tree both accept the file.
package hsconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Fixed paths and addresses inside the tenant pod. The workload builder
// mounts volumes at exactly these paths.
const (
	// ConfigDir is where the ConfigMap is mounted (read-only). headscale and
	// its CLI find config.yaml there without a --config flag.
	ConfigDir = "/etc/headscale"
	// ConfigFileName is the ConfigMap key and file name of the config.
	ConfigFileName = "config.yaml"
	// DERPMapFileName is the ConfigMap key and file name of the DERP map
	// referenced from derp.paths.
	DERPMapFileName = "derp.yaml"
	// DataDir is the PersistentVolumeClaim mount: the noise private key
	// lives here so clients keep their sessions across pod restarts (SC-9).
	DataDir = "/var/lib/headscale"
	// NoisePrivateKeyPath is noise.private_key_path, on the PVC.
	NoisePrivateKeyPath = DataDir + "/noise_private.key"
	// SocketDir holds the unix socket the CLI uses (emptyDir). The operator's
	// `headscale apikeys create` exec goes through it.
	SocketDir = "/var/run/headscale"
	// SocketPath is unix_socket.
	SocketPath = SocketDir + "/headscale.sock"

	// HTTPPort serves the Tailscale control protocol, /ts2021, /api/v1,
	// /verify and /health.
	HTTPPort = 8080
	// MetricsPort serves /metrics.
	MetricsPort = 9090
)

// Values fixed by this release.
const (
	listenAddr           = "0.0.0.0:8080"
	metricsListenAddr    = "0.0.0.0:9090"
	allocationSequential = "sequential"
	databaseTypePostgres = "postgres"
	socketPermission     = "0770"
	policyModeFile       = "file"
	policyModeDatabase   = "database"
	logFormatText        = "text"
	defaultLogLevel      = "info"
)

// SignInSecretDir is where the tenant pod mounts the sign-in client secret,
// and SignInSecretPath the file headscale reads it from.
//
//nolint:gosec // G101: paths, not credentials.
const (
	SignInSecretDir  = "/etc/headscale-signin"
	SignInSecretFile = "client_secret"
	SignInSecretPath = SignInSecretDir + "/" + SignInSecretFile
)

// DefaultNameservers are the global resolvers pushed to tenant clients when
// Params.Nameservers is empty (headscale requires at least one while
// dns.override_local_dns is true).
var DefaultNameservers = []string{"1.1.1.1", "1.0.0.1", "2606:4700:4700::1111", "2606:4700:4700::1001"}

// ErrInvalidParams is returned for inputs that cannot produce a valid
// configuration.
var ErrInvalidParams = errors.New("invalid tenant config parameters")

// Params are the per-tenant inputs to Render.
type Params struct {
	// Tenant is the tenant name; it only appears in the file header.
	Tenant string
	// ServerURL is https://<tenant>.<base domain>.
	ServerURL string
	// MagicDNSBaseDomain is dns.base_domain, <tenant>.ts.<base domain>.
	MagicDNSBaseDomain string
	// IPv4Prefix and IPv6Prefix are the tenant's allocated prefixes.
	IPv4Prefix netip.Prefix
	IPv6Prefix netip.Prefix
	// Nameservers are dns.nameservers.global; empty means DefaultNameservers.
	Nameservers []string
	// LogLevel is log.level; empty means info.
	LogLevel string
	// DERP is the shared DERP region every tenant uses.
	DERP DERPRegion
	// DBConnectionLimit is the tenant Postgres role's CONNECTION LIMIT
	// (security review 6.4, H3). headscale's pool is rendered as
	// max_open_conns = limit-1 and max_idle_conns = min(2, limit-1), so the
	// instance always leaves one connection for an operator or migration
	// session. 0 means DefaultDBConnectionLimit.
	DBConnectionLimit int
	// SignIn lets people join with an account; nil renders no oidc section.
	SignIn *SignIn
	// AccessRules makes headscale take its policy from the operator through
	// the API, so changing a rule restarts nothing. False means no policy:
	// every device reaches every other.
	AccessRules bool
}

// SignIn is the OpenID Connect service of a tenant and who may join. The
// client secret is not a parameter: headscale reads it from SignInSecretPath.
type SignIn struct {
	Issuer   string
	ClientID string
	// Exactly one of AllowedEmails and AllowedDomains must be filled:
	// headscale admits everyone when both are empty and requires a match in
	// both when both are set.
	AllowedEmails  []string
	AllowedDomains []string
}

// validate repeats the CRD's rules, because an empty list here would open
// the tenant to every account of the service.
func (s *SignIn) validate() error {
	if s == nil {
		return nil
	}

	if s.Issuer == "" || s.ClientID == "" {
		return fmt.Errorf("%w: sign-in needs an issuer and a client ID", ErrInvalidParams)
	}

	if (len(s.AllowedEmails) == 0) == (len(s.AllowedDomains) == 0) {
		return fmt.Errorf("%w: sign-in needs either allowed emails or allowed domains", ErrInvalidParams)
	}

	return nil
}

// Database pool bounds derived from Params.DBConnectionLimit.
const (
	// DefaultDBConnectionLimit equals pgprovision.DefaultConnectionLimit
	// (the operator passes the same flag value to both).
	DefaultDBConnectionLimit = 8
	// minDBConnectionLimit equals pgprovision.MinConnectionLimit.
	minDBConnectionLimit = 2
	maxIdleConns         = 2
)

// dbPool returns max_open_conns and max_idle_conns for a role limit.
func dbPool(limit int) (maxOpen, maxIdle int) {
	maxOpen = limit - 1

	return maxOpen, min(maxIdleConns, maxOpen)
}

// Rendered holds the files of the tenant ConfigMap.
type Rendered struct {
	// Config is config.yaml.
	Config []byte
	// DERPMap is derp.yaml, referenced from derp.paths.
	DERPMap []byte
}

// Files returns the ConfigMap data.
func (r Rendered) Files() map[string]string {
	return map[string]string{
		ConfigFileName:  string(r.Config),
		DERPMapFileName: string(r.DERPMap),
	}
}

// Hash is a stable digest of every rendered file. The Deployment carries it
// as a pod-template annotation so a config change rolls the pod (headscale
// reads its config only at start).
func (r Rendered) Hash() string {
	h := sha256.New()
	for _, part := range [][]byte{[]byte(ConfigFileName), r.Config, []byte(DERPMapFileName), r.DERPMap} {
		_, _ = fmt.Fprintf(h, "%d:", len(part))
		_, _ = h.Write(part)
	}

	return hex.EncodeToString(h.Sum(nil))
}

// Render validates p and renders config.yaml and derp.yaml.
func Render(p Params) (Rendered, error) {
	if err := CheckServerURL(p.ServerURL, p.MagicDNSBaseDomain); err != nil {
		return Rendered{}, err
	}

	if err := CheckPrefixes(p.IPv4Prefix, p.IPv6Prefix); err != nil {
		return Rendered{}, err
	}

	if err := p.SignIn.validate(); err != nil {
		return Rendered{}, err
	}

	nameservers := p.Nameservers
	if len(nameservers) == 0 {
		nameservers = DefaultNameservers
	}

	for _, ns := range nameservers {
		if _, err := netip.ParseAddr(ns); err != nil {
			return Rendered{}, fmt.Errorf("%w: nameserver %q is not an IP address", ErrInvalidParams, ns)
		}
	}

	logLevel := p.LogLevel
	if logLevel == "" {
		logLevel = defaultLogLevel
	}

	if !validLogLevels[logLevel] {
		return Rendered{}, fmt.Errorf("%w: log level %q", ErrInvalidParams, logLevel)
	}

	if p.DBConnectionLimit == 0 {
		p.DBConnectionLimit = DefaultDBConnectionLimit
	}

	if p.DBConnectionLimit < minDBConnectionLimit {
		return Rendered{}, fmt.Errorf("%w: database connection limit %d is below %d",
			ErrInvalidParams, p.DBConnectionLimit, minDBConnectionLimit)
	}

	derpMap, err := RenderDERPMap(p.DERP)
	if err != nil {
		return Rendered{}, err
	}

	cfg := newServerConfig(p, nameservers, logLevel)

	body, err := marshal(cfg)
	if err != nil {
		return Rendered{}, fmt.Errorf("marshal config: %w", err)
	}

	header := fmt.Sprintf("# headscale configuration for tenant %q, rendered by the headscale control plane.\n"+
		"# Do not edit: the operator overwrites it. Database settings and credentials come from\n"+
		"# HEADSCALE_DATABASE_* environment variables (Secret headscale-db), never from this file.\n",
		p.Tenant)

	return Rendered{Config: append([]byte(header), body...), DERPMap: derpMap}, nil
}

var validLogLevels = map[string]bool{
	"trace": true, "debug": true, "info": true, "warn": true, "error": true,
}

// serverConfig is the subset of headscale's config.yaml the control plane
// sets. Field order is output order.
type serverConfig struct {
	ServerURL            string         `yaml:"server_url"`
	ListenAddr           string         `yaml:"listen_addr"`
	MetricsListenAddr    string         `yaml:"metrics_listen_addr"`
	Noise                noiseConfig    `yaml:"noise"`
	Prefixes             prefixConfig   `yaml:"prefixes"`
	DERP                 derpConfig     `yaml:"derp"`
	DisableCheckUpdates  bool           `yaml:"disable_check_updates"`
	Database             databaseConfig `yaml:"database"`
	Log                  logConfig      `yaml:"log"`
	Policy               policyConfig   `yaml:"policy"`
	DNS                  dnsConfig      `yaml:"dns"`
	UnixSocket           string         `yaml:"unix_socket"`
	UnixSocketPermission string         `yaml:"unix_socket_permission"`
	Logtail              enabledConfig  `yaml:"logtail"`
	OIDC                 *oidcConfig    `yaml:"oidc,omitempty"`
}

type oidcConfig struct {
	// OnlyStartIfAvailable stays false: an outage of the sign-in service
	// must not keep the tenant from starting. The operator restarts an
	// instance that started without it.
	OnlyStartIfAvailable  bool       `yaml:"only_start_if_oidc_is_available"`
	Issuer                string     `yaml:"issuer"`
	ClientID              string     `yaml:"client_id"`
	ClientSecret          string     `yaml:"client_secret"`
	Scope                 []string   `yaml:"scope"`
	EmailVerifiedRequired bool       `yaml:"email_verified_required"`
	AllowedUsers          []string   `yaml:"allowed_users,omitempty"`
	AllowedDomains        []string   `yaml:"allowed_domains,omitempty"`
	PKCE                  pkceConfig `yaml:"pkce"`
}

type pkceConfig struct {
	Enabled bool   `yaml:"enabled"`
	Method  string `yaml:"method"`
}

func newOIDCConfig(s *SignIn) *oidcConfig {
	if s == nil {
		return nil
	}

	return &oidcConfig{
		Issuer:                s.Issuer,
		ClientID:              s.ClientID,
		ClientSecret:          "file:" + SignInSecretPath,
		Scope:                 []string{"openid", "profile", "email"},
		EmailVerifiedRequired: true,
		AllowedUsers:          append([]string(nil), s.AllowedEmails...),
		AllowedDomains:        append([]string(nil), s.AllowedDomains...),
		PKCE:                  pkceConfig{Enabled: true, Method: "S256"},
	}
}

type noiseConfig struct {
	PrivateKeyPath string `yaml:"private_key_path"`
}

type prefixConfig struct {
	V4         string `yaml:"v4"`
	V6         string `yaml:"v6"`
	Allocation string `yaml:"allocation"`
}

type derpConfig struct {
	Server            enabledConfig `yaml:"server"`
	URLs              []string      `yaml:"urls"`
	Paths             []string      `yaml:"paths"`
	AutoUpdateEnabled bool          `yaml:"auto_update_enabled"`
}

type enabledConfig struct {
	Enabled bool `yaml:"enabled"`
}

type databaseConfig struct {
	Type     string         `yaml:"type"`
	Postgres postgresConfig `yaml:"postgres"`
}

// postgresConfig holds only pool bounds; connection settings and the
// password come from HEADSCALE_DATABASE_POSTGRES_* environment variables.
type postgresConfig struct {
	MaxOpenConns int `yaml:"max_open_conns"`
	MaxIdleConns int `yaml:"max_idle_conns"`
}

type logConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

type policyConfig struct {
	Mode string `yaml:"mode"`
	Path string `yaml:"path"`
}

type dnsConfig struct {
	MagicDNS         bool              `yaml:"magic_dns"`
	BaseDomain       string            `yaml:"base_domain"`
	OverrideLocalDNS bool              `yaml:"override_local_dns"`
	Nameservers      nameserversConfig `yaml:"nameservers"`
}

type nameserversConfig struct {
	Global []string `yaml:"global"`
}

func newServerConfig(p Params, nameservers []string, logLevel string) serverConfig {
	return serverConfig{
		ServerURL:         strings.TrimRight(p.ServerURL, "/"),
		ListenAddr:        listenAddr,
		MetricsListenAddr: metricsListenAddr,
		Noise:             noiseConfig{PrivateKeyPath: NoisePrivateKeyPath},
		Prefixes: prefixConfig{
			V4:         p.IPv4Prefix.String(),
			V6:         p.IPv6Prefix.String(),
			Allocation: allocationSequential,
		},
		DERP: derpConfig{
			// The embedded DERP server is disabled; every tenant relays
			// through the shared derper (decision 7a). Public Tailscale DERP
			// maps are not fetched: derp.urls stays empty.
			Server:            enabledConfig{Enabled: false},
			URLs:              []string{},
			Paths:             []string{ConfigDir + "/" + DERPMapFileName},
			AutoUpdateEnabled: false,
		},
		DisableCheckUpdates: true,
		Database:            newDatabaseConfig(p.DBConnectionLimit),
		Log:                 logConfig{Level: logLevel, Format: logFormatText},
		Policy:              newPolicyConfig(p.AccessRules),
		DNS: dnsConfig{
			MagicDNS:         true,
			BaseDomain:       p.MagicDNSBaseDomain,
			OverrideLocalDNS: true,
			Nameservers:      nameserversConfig{Global: append([]string(nil), nameservers...)},
		},
		UnixSocket:           SocketPath,
		UnixSocketPermission: socketPermission,
		Logtail:              enabledConfig{Enabled: false},
		OIDC:                 newOIDCConfig(p.SignIn),
	}
}

// newPolicyConfig: an empty file policy allows all traffic inside the
// tenant's own tailnet, and so does an empty database until the operator has
// stored the first rules. Tenants are isolated by instance, not by policy.
func newPolicyConfig(accessRules bool) policyConfig {
	if accessRules {
		return policyConfig{Mode: policyModeDatabase, Path: ""}
	}

	return policyConfig{Mode: policyModeFile, Path: ""}
}

func marshal(v any) ([]byte, error) {
	var b strings.Builder

	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2) //nolint:mnd // conventional YAML indent.

	if err := enc.Encode(v); err != nil {
		return nil, err
	}

	if err := enc.Close(); err != nil {
		return nil, err
	}

	return []byte(b.String()), nil
}

func newDatabaseConfig(limit int) databaseConfig {
	maxOpen, maxIdle := dbPool(limit)

	return databaseConfig{
		Type:     databaseTypePostgres,
		Postgres: postgresConfig{MaxOpenConns: maxOpen, MaxIdleConns: maxIdle},
	}
}
