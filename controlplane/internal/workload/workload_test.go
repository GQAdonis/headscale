package workload

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/yaml"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
	"github.com/juanfont/headscale/controlplane/internal/naming"
)

// testImage has the shape of the image the e2e harness builds from this
// tree; the digest is not a real image.
const testImage = "localhost/headscale-dev@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func alphaParams(t *testing.T) Params {
	t.Helper()

	rendered, err := hsconfig.Render(hsconfig.Params{
		Tenant:             "alpha",
		ServerURL:          "https://alpha.know-me.tools",
		MagicDNSBaseDomain: "alpha.ts.know-me.tools",
		IPv4Prefix:         netip.MustParsePrefix("100.64.4.0/22"),
		IPv6Prefix:         netip.MustParsePrefix("fd7a:115c:a1e0:2::/64"),
		DERP:               hsconfig.DefaultDERPRegion("know-me.tools"),
	})
	require.NoError(t, err)

	return Params{
		Tenant:             "alpha",
		Namespace:          "tenant-alpha",
		Image:              testImage,
		Rendered:           rendered,
		DatabaseSecretName: "headscale-db",
	}
}

func TestValidateImage(t *testing.T) {
	require.NoError(t, ValidateImage(testImage))
	require.NoError(t, ValidateImage("registry.local:5000/headscale@sha256:"+strings.Repeat("a", 64)))

	for _, bad := range []string{
		"localhost/headscale-dev:latest",
		"ghcr.io/juanfont/headscale:latest",
		"ghcr.io/juanfont/headscale@sha256:abc",
		"ghcr.io/juanfont/headscale@sha256:" + strings.Repeat("A", 64),
		"",
	} {
		require.ErrorIs(t, ValidateImage(bad), ErrImageNotPinned, bad)
	}
}

// Spec "Suspend and resume": a suspended tenant's Deployment has 0
// replicas and an otherwise identical spec, so resuming does not roll the
// pod template.
func TestDeploymentSuspendedHasZeroReplicas(t *testing.T) {
	running := Deployment(alphaParams(t))

	p := alphaParams(t)
	p.Suspended = true
	suspended := Deployment(p)

	require.Equal(t, int32(0), *suspended.Spec.Replicas)
	require.Equal(t, int32(1), *running.Spec.Replicas)
	require.Equal(t, running.Spec.Template, suspended.Spec.Template, "suspend must not change the pod template")
	require.Equal(t, running.Spec.Selector, suspended.Spec.Selector)
	require.Equal(t, PersistentVolumeClaim(alphaParams(t)), PersistentVolumeClaim(p), "suspend keeps the PVC")
}

// Spec "Tenant workload / Workload objects": 1 replica, Recreate, non-root,
// digest-pinned image; the restricted Pod Security profile holds.
func TestDeploymentShape(t *testing.T) {
	d := Deployment(alphaParams(t))

	require.Equal(t, "tenant-alpha", d.Namespace)
	require.Equal(t, int32(1), *d.Spec.Replicas)
	require.Equal(t, appsv1.RecreateDeploymentStrategyType, d.Spec.Strategy.Type)
	require.Empty(t, d.OwnerReferences, "tenant objects carry no owner references")

	tpl := d.Spec.Template
	require.Equal(t, "headscale", tpl.Labels["app.kubernetes.io/name"], "Postgres NetworkPolicy matches this label")
	require.Equal(t, "alpha", tpl.Labels[tenancyv1alpha1.LabelTenant], "Postgres NetworkPolicy matches this label")

	for k, v := range d.Spec.Selector.MatchLabels {
		require.Equal(t, v, tpl.Labels[k], "selector must match the template")
	}

	pod := tpl.Spec
	require.False(t, *pod.AutomountServiceAccountToken)
	require.False(t, *pod.EnableServiceLinks, "service links would inject HEADSCALE_* variables")
	require.True(t, *pod.SecurityContext.RunAsNonRoot)
	require.NotZero(t, *pod.SecurityContext.RunAsUser, "the official image runs as uid 0 unless overridden")
	require.Equal(t, corev1.SeccompProfileTypeRuntimeDefault, pod.SecurityContext.SeccompProfile.Type)
	require.NotNil(t, pod.SecurityContext.FSGroup, "the PVC must be writable by the non-root user")

	require.Len(t, pod.Containers, 1)
	c := pod.Containers[0]
	require.Contains(t, c.Image, "@sha256:")
	require.Equal(t, []string{"headscale"}, c.Command)
	require.Equal(t, []string{"serve"}, c.Args)
	require.False(t, *c.SecurityContext.AllowPrivilegeEscalation)
	require.True(t, *c.SecurityContext.ReadOnlyRootFilesystem)
	require.Equal(t, []corev1.Capability{"ALL"}, c.SecurityContext.Capabilities.Drop)
	require.Empty(t, c.SecurityContext.Capabilities.Add)
	require.Equal(t, "/health", c.ReadinessProbe.HTTPGet.Path)

	// Credentials only through envFrom of the database Secret.
	require.Empty(t, c.Env)
	require.Len(t, c.EnvFrom, 1)
	require.Equal(t, "headscale-db", c.EnvFrom[0].SecretRef.Name)

	mounts := map[string]corev1.VolumeMount{}
	for _, m := range c.VolumeMounts {
		mounts[m.MountPath] = m
	}

	require.True(t, mounts[hsconfig.ConfigDir].ReadOnly)
	require.Contains(t, mounts, hsconfig.DataDir)
	require.Contains(t, mounts, hsconfig.SocketDir)

	volumes := map[string]corev1.Volume{}
	for _, v := range pod.Volumes {
		volumes[v.Name] = v
	}

	require.Equal(t, PVCName, volumes[mounts[hsconfig.DataDir].Name].PersistentVolumeClaim.ClaimName,
		"the noise key must live on the PVC (SC-9)")
	require.NotNil(t, volumes[mounts[hsconfig.SocketDir].Name].EmptyDir)
	require.Equal(t, ConfigMapName, volumes[mounts[hsconfig.ConfigDir].Name].ConfigMap.Name)

	for _, v := range pod.Volumes {
		require.Nil(t, v.HostPath, "hostPath is forbidden by the restricted profile")
	}
}

func TestConfigHashRollsPod(t *testing.T) {
	p := alphaParams(t)
	a := Deployment(p).Spec.Template.Annotations[AnnotationConfigHash]
	require.Equal(t, p.Rendered.Hash(), a)

	p.Rendered.Config = append([]byte("# changed\n"), p.Rendered.Config...)
	b := Deployment(p).Spec.Template.Annotations[AnnotationConfigHash]
	require.NotEqual(t, a, b)
}

func TestConfigMapCarriesBothFiles(t *testing.T) {
	cm := ConfigMap(alphaParams(t))
	require.Contains(t, cm.Data, hsconfig.ConfigFileName)
	require.Contains(t, cm.Data, hsconfig.DERPMapFileName)
	require.Empty(t, cm.BinaryData)
}

func TestPVC(t *testing.T) {
	p := alphaParams(t)
	pvc := PersistentVolumeClaim(p)
	require.Equal(t, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, pvc.Spec.AccessModes)
	require.Nil(t, pvc.Spec.StorageClassName, "empty means the cluster default class")
	q := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
	require.Equal(t, DefaultStorageSize.String(), q.String())

	p.StorageClassName = "fast"
	require.Equal(t, "fast", *PersistentVolumeClaim(p).Spec.StorageClassName)
}

// Spec "Per-tenant metrics": the Service has http and metrics ports and
// the plain tenant label.
func TestServiceShape(t *testing.T) {
	s := Service(alphaParams(t))
	require.Equal(t, "headscale", s.Name)
	require.Equal(t, "alpha", s.Labels["tenant"])
	require.Equal(t, "alpha", s.Labels[tenancyv1alpha1.LabelTenant])
	require.Equal(t, "headscale", s.Labels["app.kubernetes.io/name"])
	require.Equal(t, "true", s.Annotations["prometheus.io/scrape"])
	require.Equal(t, "9090", s.Annotations["prometheus.io/port"])

	ports := map[string]int32{}
	for _, p := range s.Spec.Ports {
		ports[p.Name] = p.Port
	}

	require.Equal(t, map[string]int32{"http": 8080, "metrics": 9090}, ports)
	require.Equal(t, SelectorLabels("alpha"), s.Spec.Selector)
}

// Spec "Tenant instance network exposure": http only from the Gateway and
// the operator, metrics only from monitoring namespaces, never from another
// tenant namespace; egress only to Postgres and DNS.
func TestNetworkPolicies(t *testing.T) {
	cfg := DefaultNetworkConfig("controlplane-system")
	require.NoError(t, cfg.Validate())

	policies := NetworkPolicies("tenant-alpha", "alpha", cfg, false)
	byName := map[string]*networkingv1.NetworkPolicy{}

	for _, p := range policies {
		byName[p.Name] = p
		require.Equal(t, "tenant-alpha", p.Namespace)
		require.Equal(t, SelectorLabels("alpha"), p.Spec.PodSelector.MatchLabels, "%s must select only the headscale pod", p.Name)

		for _, rule := range p.Spec.Ingress {
			for _, from := range rule.From {
				require.NotNil(t, from.NamespaceSelector, "%s: a peer without namespace selector means this namespace only", p.Name)
				require.NotEmpty(t, from.NamespaceSelector.MatchLabels, "%s: an empty namespace selector admits every namespace", p.Name)
				require.Empty(t, from.NamespaceSelector.MatchExpressions)
				require.NotContains(t, from.NamespaceSelector.MatchLabels, tenancyv1alpha1.LabelTenant,
					"%s must not admit tenant namespaces", p.Name)
				require.Nil(t, from.IPBlock)
			}
		}
	}

	httpRules := byName[PolicyAllowHTTP].Spec.Ingress
	require.Len(t, httpRules, 2)
	require.Equal(t, "envoy-gateway-system", httpRules[0].From[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"])
	require.Equal(t, map[string]string{
		"gateway.envoyproxy.io/owning-gateway-name":      "tenants",
		"gateway.envoyproxy.io/owning-gateway-namespace": "envoy-gateway-system",
	}, httpRules[0].From[0].PodSelector.MatchLabels, "only the shared Gateway's Envoy proxy pods")
	require.Equal(t, "controlplane-system", httpRules[1].From[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"])
	require.Equal(t, "controlplane-operator", httpRules[1].From[0].PodSelector.MatchLabels["app.kubernetes.io/name"])

	for _, r := range httpRules {
		require.Len(t, r.Ports, 1)
		require.Equal(t, int32(8080), r.Ports[0].Port.IntVal)
	}

	metrics := byName[PolicyAllowMetrics].Spec.Ingress
	require.Len(t, metrics, 1)
	require.Equal(t, int32(9090), metrics[0].Ports[0].Port.IntVal)

	egress := byName[PolicyAllowEgress].Spec
	require.Equal(t, []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}, egress.PolicyTypes)
	require.Len(t, egress.Egress, 2)
	require.Equal(t, "controlplane-postgres", egress.Egress[0].To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"])
	require.Equal(t, int32(5432), egress.Egress[0].Ports[0].Port.IntVal)
	require.Equal(t, "kube-system", egress.Egress[1].To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"])
	require.Len(t, egress.Egress[1].Ports, 2, "DNS over UDP and TCP")
}

// Sign-in adds public https only, and the operator's shipped policy, which
// checks the same services, excludes the same ranges.
func TestSignInEgress(t *testing.T) {
	policies := NetworkPolicies("tenant-alpha", "alpha", DefaultNetworkConfig("controlplane-system"), true)
	rules := policies[len(policies)-1].Spec.Egress
	require.Len(t, rules, 3)

	rule := rules[2]
	require.Len(t, rule.Ports, 1)
	require.Equal(t, int32(443), rule.Ports[0].Port.IntVal)
	require.Contains(t, rule.To[0].IPBlock.Except, "10.0.0.0/8")
	require.Contains(t, rule.To[0].IPBlock.Except, "169.254.0.0/16")

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "base", "manager", "networkpolicy.yaml"))
	require.NoError(t, err)

	var shipped *networkingv1.NetworkPolicy

	for _, doc := range strings.Split(string(raw), "\n---\n") {
		p := &networkingv1.NetworkPolicy{}
		require.NoError(t, yaml.Unmarshal([]byte(doc), p))

		if p.Name == "controlplane-operator-egress" {
			shipped = p
		}
	}

	require.NotNil(t, shipped)

	last := shipped.Spec.Egress[len(shipped.Spec.Egress)-1]
	require.Equal(t, rule.To, last.To)
	require.Equal(t, int32(443), last.Ports[0].Port.IntVal)
}

func TestNetworkConfigValidate(t *testing.T) {
	cfg := DefaultNetworkConfig("controlplane-system")
	cfg.MonitoringNamespaceLabels = nil
	require.ErrorIs(t, cfg.Validate(), ErrNetworkConfig)

	cfg = DefaultNetworkConfig("Bad_NS")
	require.ErrorIs(t, cfg.Validate(), ErrNetworkConfig)

	cfg = DefaultNetworkConfig("controlplane-system")
	cfg.Gateway.PodLabels = map[string]string{"bad key!": "x"}
	require.ErrorIs(t, cfg.Validate(), ErrNetworkConfig)
}

// W-21: flag misconfigurations that would widen the allow policies are
// refused.
func TestNetworkConfigValidate_RefusesWideningPeers(t *testing.T) {
	require.NoError(t, DefaultNetworkConfig("controlplane-system").Validate(), "positive control")

	tests := []struct {
		name   string
		mutate func(*NetworkConfig)
	}{
		{name: "gateway labels empty", mutate: func(c *NetworkConfig) { c.Gateway.PodLabels = nil }},
		{name: "gateway labels empty map", mutate: func(c *NetworkConfig) { c.Gateway.PodLabels = map[string]string{} }},
		{name: "operator labels empty", mutate: func(c *NetworkConfig) { c.Operator.PodLabels = nil }},
		{name: "gateway in a tenant namespace", mutate: func(c *NetworkConfig) { c.Gateway.Namespace = "tenant-alpha" }},
		{name: "operator in a tenant namespace", mutate: func(c *NetworkConfig) { c.Operator.Namespace = "tenant-bravo" }},
		{name: "postgres in a tenant namespace", mutate: func(c *NetworkConfig) { c.Postgres.Namespace = "tenant-alpha" }},
		{name: "dns in a tenant namespace", mutate: func(c *NetworkConfig) { c.DNS.Namespace = "tenant-x" }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultNetworkConfig("controlplane-system")
			tt.mutate(&cfg)
			require.ErrorIs(t, cfg.Validate(), ErrNetworkConfig)
		})
	}

	// Postgres and DNS may still select a whole (non-tenant) namespace.
	cfg := DefaultNetworkConfig("controlplane-system")
	cfg.Postgres.PodLabels, cfg.DNS.PodLabels = nil, nil
	require.NoError(t, cfg.Validate())

	// "tenants" is not the tenant- prefix.
	cfg = DefaultNetworkConfig("tenants")
	require.NoError(t, cfg.Validate())
}

// The local tenant namespace prefix matches what internal/naming derives.
func TestTenantNamespacePrefixMatchesNaming(t *testing.T) {
	require.Equal(t, tenantNamespacePrefix+"alpha", naming.Derive("alpha").Namespace)
}
