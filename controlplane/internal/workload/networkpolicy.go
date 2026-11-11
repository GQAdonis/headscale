package workload

import (
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
)

// Names of the allow policies placed next to the namespace's default-deny
// policy. Each selects only the tenant's headscale pod.
const (
	// PolicyAllowHTTP admits the Gateway data plane and the operator on
	// port 8080.
	PolicyAllowHTTP = "headscale-allow-http"
	// PolicyAllowMetrics admits the monitoring namespace on port 9090.
	PolicyAllowMetrics = "headscale-allow-metrics"
	// PolicyAllowEgress lets headscale reach Postgres and cluster DNS.
	PolicyAllowEgress = "headscale-allow-egress"

	// AnnotationPeers documents, on a policy, which flags select its peers.
	AnnotationPeers = "tenancy.know-me.tools/peers"

	labelNamespaceName = "kubernetes.io/metadata.name"
	postgresPort       = 5432
	dnsPort            = 53
)

// ErrNetworkConfig reports an invalid NetworkConfig.
var ErrNetworkConfig = errors.New("invalid tenant network policy configuration")

// Peer is a set of pods in a namespace: the namespace by name and,
// optionally, pods by label (empty means every pod in the namespace).
type Peer struct {
	Namespace string
	PodLabels map[string]string
}

// NetworkConfig names the peers tenant instances talk to. Every value is
// an operator flag; DefaultNetworkConfig holds the dev defaults.
type NetworkConfig struct {
	// Gateway is the Gateway data plane allowed on http: the Envoy proxy
	// pods of the shared Gateway. Envoy Gateway runs them in its own
	// namespace (envoy-gateway-system) and labels them with the owning
	// Gateway's name and namespace (route-tenant-hostnames, change 4).
	Gateway Peer
	// Operator is the control-plane operator, allowed on http for /api/v1
	// calls and the /verify fan-out (change 5).
	Operator Peer
	// MonitoringNamespaceLabels selects the namespaces (by label) whose
	// pods may scrape metrics.
	MonitoringNamespaceLabels map[string]string
	// Postgres is the tenant database server, reachable on 5432.
	Postgres Peer
	// DNS is the cluster DNS service, reachable on 53/udp and 53/tcp.
	DNS Peer
}

// Envoy Gateway labels every proxy pod with the Gateway it serves
// (github.com/envoyproxy/gateway internal/gatewayapi/translator.go).
const (
	LabelEnvoyOwningGatewayName      = "gateway.envoyproxy.io/owning-gateway-name"
	LabelEnvoyOwningGatewayNamespace = "gateway.envoyproxy.io/owning-gateway-namespace"
)

// Defaults of the shared tenant Gateway (deploy/components/gateway).
const (
	DefaultGatewayNamespace = "envoy-gateway-system"
	DefaultGatewayName      = "tenants"
	DefaultGatewayListener  = "https"
)

// GatewayProxyLabels select the Envoy proxy pods of one Gateway.
func GatewayProxyLabels(gatewayNamespace, gatewayName string) map[string]string {
	return map[string]string{
		LabelEnvoyOwningGatewayName:      gatewayName,
		LabelEnvoyOwningGatewayNamespace: gatewayNamespace,
	}
}

// DefaultNetworkConfig matches deploy/base and deploy/overlays/dev.
func DefaultNetworkConfig(operatorNamespace string) NetworkConfig {
	return NetworkConfig{
		Gateway: Peer{
			Namespace: DefaultGatewayNamespace,
			PodLabels: GatewayProxyLabels(DefaultGatewayNamespace, DefaultGatewayName),
		},
		Operator: Peer{Namespace: operatorNamespace, PodLabels: map[string]string{LabelAppName: "controlplane-operator"}},
		MonitoringNamespaceLabels: map[string]string{
			"tenancy.know-me.tools/metrics-scraper": "true",
		},
		Postgres: Peer{Namespace: "controlplane-postgres", PodLabels: map[string]string{LabelAppName: "postgres"}},
		DNS:      Peer{Namespace: "kube-system", PodLabels: map[string]string{"k8s-app": "kube-dns"}},
	}
}

// Validate checks every namespace name and label.
func (c NetworkConfig) Validate() error {
	for what, p := range map[string]Peer{"gateway": c.Gateway, "operator": c.Operator, "postgres": c.Postgres, "dns": c.DNS} {
		if errs := validation.IsDNS1123Label(p.Namespace); len(errs) > 0 {
			return fmt.Errorf("%w: %s namespace %q", ErrNetworkConfig, what, p.Namespace)
		}

		if err := validateLabels(p.PodLabels); err != nil {
			return fmt.Errorf("%w: %s pod labels: %w", ErrNetworkConfig, what, err)
		}
	}

	if len(c.MonitoringNamespaceLabels) == 0 {
		return fmt.Errorf("%w: monitoring namespace labels are empty (would admit every namespace)", ErrNetworkConfig)
	}

	if err := validateLabels(c.MonitoringNamespaceLabels); err != nil {
		return fmt.Errorf("%w: monitoring namespace labels: %w", ErrNetworkConfig, err)
	}

	return nil
}

func validateLabels(labels map[string]string) error {
	for k, v := range labels {
		if errs := validation.IsQualifiedName(k); len(errs) > 0 {
			return fmt.Errorf("key %q: %v", k, errs)
		}

		if errs := validation.IsValidLabelValue(v); len(errs) > 0 {
			return fmt.Errorf("value of %q: %v", k, errs)
		}
	}

	return nil
}

func (p Peer) networkPolicyPeer() networkingv1.NetworkPolicyPeer {
	peer := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{labelNamespaceName: p.Namespace}},
	}

	if len(p.PodLabels) > 0 {
		peer.PodSelector = &metav1.LabelSelector{MatchLabels: copyLabels(p.PodLabels)}
	}

	return peer
}

func copyLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

func tcpPort(port int) networkingv1.NetworkPolicyPort {
	return networkingv1.NetworkPolicyPort{Protocol: protocol(corev1.ProtocolTCP), Port: portRef(port)}
}

func protocol(p corev1.Protocol) *corev1.Protocol { return &p }

func portRef(port int) *intstr.IntOrString {
	v := intstr.FromInt32(int32(port)) //nolint:gosec // G115: ports are small constants.

	return &v
}

// NetworkPolicies returns the allow policies for one tenant. They only add
// to the namespace's default-deny policy; other tenant namespaces are never
// admitted, so a pod in tenant-bravo cannot reach alpha's instance.
func NetworkPolicies(namespace, tenant string, cfg NetworkConfig) []*networkingv1.NetworkPolicy {
	podSelector := metav1.LabelSelector{MatchLabels: SelectorLabels(tenant)}
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: CommonLabels(tenant)}
	}

	httpPolicy := &networkingv1.NetworkPolicy{
		ObjectMeta: meta(PolicyAllowHTTP),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: podSelector,
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{
					// The shared Gateway's Envoy proxy pods only.
					From:  []networkingv1.NetworkPolicyPeer{cfg.Gateway.networkPolicyPeer()},
					Ports: []networkingv1.NetworkPolicyPort{tcpPort(hsconfig.HTTPPort)},
				},
				{
					From:  []networkingv1.NetworkPolicyPeer{cfg.Operator.networkPolicyPeer()},
					Ports: []networkingv1.NetworkPolicyPort{tcpPort(hsconfig.HTTPPort)},
				},
			},
		},
	}
	httpPolicy.Annotations = map[string]string{
		AnnotationPeers: "rule 0: Envoy proxy pods of the shared Gateway (--gateway-namespace, --gateway-pod-selector); " +
			"rule 1: the operator (--operator-pod-selector)",
	}

	metricsPolicy := &networkingv1.NetworkPolicy{
		ObjectMeta: meta(PolicyAllowMetrics),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: podSelector,
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{MatchLabels: copyLabels(cfg.MonitoringNamespaceLabels)},
				}},
				Ports: []networkingv1.NetworkPolicyPort{tcpPort(hsconfig.MetricsPort)},
			}},
		},
	}

	egressPolicy := &networkingv1.NetworkPolicy{
		ObjectMeta: meta(PolicyAllowEgress),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: podSelector,
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To:    []networkingv1.NetworkPolicyPeer{cfg.Postgres.networkPolicyPeer()},
					Ports: []networkingv1.NetworkPolicyPort{tcpPort(postgresPort)},
				},
				{
					To: []networkingv1.NetworkPolicyPeer{cfg.DNS.networkPolicyPeer()},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: protocol(corev1.ProtocolUDP), Port: portRef(dnsPort)},
						tcpPort(dnsPort),
					},
				},
			},
		},
	}

	return []*networkingv1.NetworkPolicy{httpPolicy, metricsPolicy, egressPolicy}
}
