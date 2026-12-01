// Command headscale-mcp is a stdio MCP server that lets an AI agent
// administer headscale instances and the multi-tenant control plane's
// Tenant resources.
//
// stdout carries the MCP protocol and nothing else; one log line per tool
// call goes to stderr. Kubernetes is optional and resolved on first use, so
// the server also works against a plain headscale with no cluster.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/mcpserver"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

type options struct {
	readOnly                 bool
	allowPrivilegedWrites    bool
	allowedImageRepositories string
	baseDomain               string
	insecureHTTP             bool
	kubeconfig               string
	kubeContext              string
	headscaleURL             string
	apiKeyFile               string
}

func parseFlags(args []string) (options, error) {
	var o options

	fs := flag.NewFlagSet("headscale-mcp", flag.ContinueOnError)
	fs.BoolVar(&o.readOnly, "read-only", false, "Register only tools that change nothing.")
	fs.BoolVar(&o.allowPrivilegedWrites, "allow-privileged-writes", false,
		"Also register the privileged tools (tenant_set_image, policy_set, node_approve_routes, apikey_create, "+
			"oauth_client_create). --read-only still removes every mutating tool.")
	fs.StringVar(&o.allowedImageRepositories, "allowed-image-repositories", "",
		"Comma-separated image repositories (or prefixes ending in \"/\") tenant images may come from, as the operator's flag "+
			"of that name. Empty means only the repository the tenant already runs.")
	fs.StringVar(&o.baseDomain, "base-domain", "",
		"Tenant base domain; when set, a Tenant's status.hostname must be <name>.<base-domain>.")
	fs.BoolVar(&o.insecureHTTP, "insecure-http", false,
		"Allow a plain http:// --headscale-url to a non-loopback host (the admin key crosses the network in clear).")
	fs.StringVar(&o.kubeconfig, "kubeconfig", "", "Path to a kubeconfig; default: standard loading rules (KUBECONFIG, ~/.kube/config, in-cluster).")
	fs.StringVar(&o.kubeContext, "context", "", "Kubeconfig context to use; default: the current context.")
	fs.StringVar(&o.headscaleURL, "headscale-url", os.Getenv("HEADSCALE_URL"),
		"Direct headscale target used when a tool call names no tenant (env HEADSCALE_URL).")
	fs.StringVar(&o.apiKeyFile, "api-key-file", os.Getenv("HEADSCALE_API_KEY_FILE"),
		"File holding the admin API key of --headscale-url (env HEADSCALE_API_KEY_FILE).")

	if err := fs.Parse(args); err != nil {
		return options{}, fmt.Errorf("parse flags: %w", err)
	}

	if fs.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected arguments: %q", fs.Args())
	}

	return o, nil
}

// directTarget validates --headscale-url and reads --api-key-file. Either
// both are set or neither. Errors never contain the key.
func directTarget(o options) (baseURL, apiKey string, err error) {
	if o.headscaleURL == "" && o.apiKeyFile == "" {
		return "", "", nil
	}

	if o.headscaleURL == "" || o.apiKeyFile == "" {
		return "", "", errors.New("--headscale-url and --api-key-file must be given together")
	}

	if err := mcpserver.ValidateDirectURL(o.headscaleURL, o.insecureHTTP); err != nil {
		return "", "", fmt.Errorf("--headscale-url: %w", err)
	}

	data, err := os.ReadFile(o.apiKeyFile) //nolint:gosec // G304: the operator names the key file.
	if err != nil {
		return "", "", fmt.Errorf("read --api-key-file: %w", err)
	}

	apiKey = strings.TrimSpace(string(data))
	if apiKey == "" {
		return "", "", fmt.Errorf("--api-key-file %q is empty", o.apiKeyFile)
	}

	return strings.TrimSuffix(o.headscaleURL, "/"), apiKey, nil
}

// parseAllowedRepositories parses --allowed-image-repositories with the
// operator's entry rules (repository or prefix ending in "/", no tag or
// digest).
func parseAllowedRepositories(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}

	parts := strings.Split(value, ",")
	allowed := make([]string, 0, len(parts))

	for _, part := range parts {
		prefix := strings.TrimSpace(part)
		if err := workload.ValidateRepositoryPrefix(prefix); err != nil {
			return nil, fmt.Errorf("--allowed-image-repositories: %w", err)
		}

		allowed = append(allowed, prefix)
	}

	return allowed, nil
}

// kubeLoader returns a function that builds the Kubernetes client on first
// call, with client-go's standard loading rules.
func kubeLoader(o options) func() (client.Client, error) {
	return sync.OnceValues(func() (client.Client, error) {
		rules := clientcmd.NewDefaultClientConfigLoadingRules()
		rules.ExplicitPath = o.kubeconfig

		overrides := &clientcmd.ConfigOverrides{CurrentContext: o.kubeContext}

		cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).ClientConfig()
		if err != nil {
			return nil, fmt.Errorf("load kubeconfig: %w", err)
		}

		scheme := runtime.NewScheme()
		if err := clientgoscheme.AddToScheme(scheme); err != nil {
			return nil, fmt.Errorf("build scheme: %w", err)
		}

		if err := tenancyv1alpha1.AddToScheme(scheme); err != nil {
			return nil, fmt.Errorf("build scheme: %w", err)
		}

		c, err := client.New(cfg, client.Options{Scheme: scheme})
		if err != nil {
			return nil, fmt.Errorf("build kubernetes client: %w", err)
		}

		return c, nil
	})
}

func run(ctx context.Context, args []string, logger *slog.Logger) error {
	o, err := parseFlags(args)
	if err != nil {
		return err
	}

	baseURL, apiKey, err := directTarget(o)
	if err != nil {
		return err
	}

	allowed, err := parseAllowedRepositories(o.allowedImageRepositories)
	if err != nil {
		return err
	}

	if o.baseDomain != "" {
		if err := naming.ValidateBaseDomain(o.baseDomain); err != nil {
			return fmt.Errorf("--base-domain: %w", err)
		}
	}

	srv := mcpserver.New(mcpserver.Config{
		ReadOnly:                 o.readOnly,
		AllowPrivilegedWrites:    o.allowPrivilegedWrites,
		AllowedImageRepositories: allowed,
		BaseDomain:               o.baseDomain,
		HeadscaleURL:             baseURL,
		APIKey:                   apiKey,
		Kube:                     kubeLoader(o),
		Logger:                   logger,
		Version:                  version,
	})

	logger.Info("starting", "read_only", o.readOnly, "privileged_writes", o.allowPrivilegedWrites && !o.readOnly,
		"direct_target", baseURL != "")

	return srv.Run(ctx)
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], logger); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("headscale-mcp failed", "error", err)
		stop()
		os.Exit(1)
	}
}
