package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/testenv"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// Security review 6.4 B1 and H1 against a real API server: its own envtest
// with RBAC authorization, the generated ClusterRoles and Role, the shipped
// RoleBindings and the admission policies installed, and a client
// authenticated as the operator ServiceAccount. It is separate from the
// shared suite because the namespace identity policy refuses tenant labels
// written by anyone but that ServiceAccount, which the shared suite's
// manager (an admin) is not.

const operatorUsername = "system:serviceaccount:controlplane-system:controlplane-operator"

// securityManifests are installed exactly as shipped (paths from the
// repository root). Namespaced objects without a namespace go to
// controlplane-system, as the base kustomization's namespace does.
var securityManifests = []string{
	"deploy/base/rbac/service_account.yaml",
	"deploy/base/rbac/role.yaml",
	"deploy/base/rbac/role_binding.yaml",
	"deploy/base/rbac/tenant-workload/role.yaml",
	"deploy/base/admission/tenant-namespace-identity.yaml",
	"deploy/base/admission/operator-rolebinding-scope.yaml",
	"deploy/base/admission/tenant-service-type.yaml",
	"deploy/components/gateway/route-hostname-policy.yaml",
}

type securitySuite struct {
	env      *envtest.Environment
	admin    client.Client
	operator client.Client
	cancel   context.CancelFunc
}

var (
	securityOnce sync.Once
	security     *securitySuite
	errSecurity  error
)

func requireSecuritySuite(t *testing.T) *securitySuite {
	t.Helper()
	testenv.SkipIfUnavailable(t)

	securityOnce.Do(func() { security, errSecurity = startSecuritySuite() })

	if errSecurity != nil {
		t.Fatalf("start security envtest: %v", errSecurity)
	}

	return security
}

// stopSecuritySuite is called from TestMain.
func stopSecuritySuite() {
	if security == nil {
		return
	}

	security.cancel()

	if err := security.env.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, "stop security envtest:", err)
	}
}

func startSecuritySuite() (*securitySuite, error) {
	env, err := testenv.New()
	if err != nil {
		return nil, err
	}

	cfg, err := env.Start()
	if err != nil {
		return nil, fmt.Errorf("start envtest: %w", err)
	}

	s, err := setupSecuritySuite(env, cfg)
	if err != nil {
		if stopErr := env.Stop(); stopErr != nil {
			fmt.Fprintln(os.Stderr, "stop envtest:", stopErr)
		}

		return nil, err
	}

	return s, nil
}

func setupSecuritySuite(env *envtest.Environment, cfg *rest.Config) (*securitySuite, error) {
	scheme, err := testenv.Scheme()
	if err != nil {
		return nil, err
	}

	admin, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("admin client: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	fail := func(err error) (*securitySuite, error) {
		cancel()

		return nil, err
	}

	if err := admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: DefaultOperatorNamespace}}); err != nil {
		return fail(fmt.Errorf("create operator namespace: %w", err))
	}

	for _, path := range securityManifests {
		if err := applyManifest(ctx, admin, filepath.Join(testenv.RepoRoot(), path)); err != nil {
			return fail(err)
		}
	}

	if err := admin.Create(ctx, adminSecretFixture()); err != nil {
		return fail(fmt.Errorf("create postgres admin secret: %w", err))
	}

	user, err := env.AddUser(envtest.User{
		Name:   operatorUsername,
		Groups: []string{"system:serviceaccounts", "system:serviceaccounts:" + DefaultOperatorNamespace},
	}, cfg)
	if err != nil {
		return fail(fmt.Errorf("add operator user: %w", err))
	}

	operator, err := client.New(user.Config(), client.Options{Scheme: scheme})
	if err != nil {
		return fail(fmt.Errorf("operator client: %w", err))
	}

	if err := waitForNamespacePolicy(ctx, admin); err != nil {
		return fail(err)
	}

	go runFakeKubelet(ctx, admin)
	go runFakeGatewayController(ctx, admin)

	return &securitySuite{env: env, admin: admin, operator: operator, cancel: cancel}, nil
}

// applyManifest creates every object of a multi-document YAML file.
func applyManifest(ctx context.Context, c client.Client, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)

	for {
		obj := &unstructured.Unstructured{}

		err := dec.Decode(&obj.Object)
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}

		if len(obj.Object) == 0 {
			continue
		}

		switch obj.GetKind() {
		case "Role", "RoleBinding", "ServiceAccount":
			if obj.GetNamespace() == "" {
				obj.SetNamespace(DefaultOperatorNamespace)
			}
		}

		if err := c.Create(ctx, obj); err != nil {
			return fmt.Errorf("create %s %s from %s: %w", obj.GetKind(), obj.GetName(), path, err)
		}
	}
}

// waitForNamespacePolicy waits until the admission policies are enforced:
// a non-operator labelling a namespace for a tenant is refused.
func waitForNamespacePolicy(ctx context.Context, admin client.Client) error {
	deadline := time.Now().Add(envTimeout)

	for time.Now().Before(deadline) {
		probe := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   "tenant-policy-probe",
			Labels: map[string]string{tenancyv1alpha1.LabelTenant: "policy-probe"},
		}}

		if err := admin.Create(ctx, probe, client.DryRunAll); err != nil {
			return nil
		}

		time.Sleep(envTick)
	}

	return errors.New("admission policy tenant-namespace-identity never took effect")
}

// requireDenied fails unless err is an admission or authorization refusal
// whose message contains want.
func requireDenied(t *testing.T, err error, want string) {
	t.Helper()

	require.Error(t, err)
	require.True(t, apierrors.IsForbidden(err) || apierrors.IsInvalid(err), "expected a refusal, got %v", err)
	require.Contains(t, err.Error(), want)
}

func tenantNamespace(name, tenant, uid string) *corev1.Namespace {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: namespaceLabels(tenant)}}
	if uid != "" {
		ns.Annotations = map[string]string{tenancyv1alpha1.AnnotationTenantUID: uid}
	}

	return ns
}

// Review 6.4 H1 and the B1 residual: only the operator writes the tenant
// label and UID, only on tenant-<t>, and it creates or updates only tenant-*
// namespaces (it cannot strip pod-security labels from kube-system).
func TestNamespaceIdentityPolicy(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()
	uid := string(testTenantUID("nsid"))

	t.Run("non-operator adds the tenant label", func(t *testing.T) {
		err := s.admin.Create(ctx, tenantNamespace("tenant-nsid", "nsid", uid), client.DryRunAll)
		requireDenied(t, err, "only the controlplane operator")

		err = s.admin.Create(ctx, tenantNamespace("evil", "nsid", ""), client.DryRunAll)
		requireDenied(t, err, "only the controlplane operator")
	})

	t.Run("operator labels tenant-bravo for alpha", func(t *testing.T) {
		err := s.operator.Create(ctx, tenantNamespace("tenant-bravo", "alpha", uid), client.DryRunAll)
		requireDenied(t, err, "only allowed on namespace tenant-alpha")
	})

	t.Run("operator creates a non-tenant namespace", func(t *testing.T) {
		err := s.operator.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-foo"}}, client.DryRunAll)
		requireDenied(t, err, "only create or update tenant-* namespaces")
	})

	t.Run("operator patches kube-system labels", func(t *testing.T) {
		ns := &corev1.Namespace{}
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "kube-system"}, ns))

		patched := ns.DeepCopy()
		if patched.Labels == nil {
			patched.Labels = map[string]string{}
		}

		patched.Labels["pod-security.kubernetes.io/enforce"] = "privileged"
		err := s.operator.Patch(ctx, patched, client.MergeFrom(ns), client.DryRunAll)
		requireDenied(t, err, "only create or update tenant-* namespaces")
	})

	t.Run("operator creates its own tenant namespace", func(t *testing.T) {
		require.NoError(t, s.operator.Create(ctx, tenantNamespace("tenant-nsid", "nsid", uid)))
	})

	t.Run("operator patches its tenant namespace labels", func(t *testing.T) {
		ns := &corev1.Namespace{}
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-nsid"}, ns))

		patched := ns.DeepCopy()
		patched.Labels[labelPSAEnforce] = psaRestricted
		patched.Labels["team"] = "operator"
		require.NoError(t, s.operator.Patch(ctx, patched, client.MergeFrom(ns)))
	})

	// Re-review 6.6 NB1: the operator may not weaken Pod Security on its
	// own tenant namespace (privileged would let it run a hostPath pod
	// through its Deployment writes).
	t.Run("operator relabels its tenant namespace privileged", func(t *testing.T) {
		ns := &corev1.Namespace{}
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-nsid"}, ns))

		privileged := ns.DeepCopy()
		privileged.Labels[labelPSAEnforce] = "privileged"
		requireDenied(t, s.operator.Patch(ctx, privileged, client.MergeFrom(ns), client.DryRunAll),
			"must keep pod-security.kubernetes.io/enforce=restricted")

		removed := ns.DeepCopy()
		delete(removed.Labels, labelPSAEnforce)
		// The operator holds patch (not update) on namespaces (review 6.4
		// B1), so the removal is sent the way it could actually send it.
		requireDenied(t, s.operator.Patch(ctx, removed, client.MergeFrom(ns), client.DryRunAll),
			"must keep pod-security.kubernetes.io/enforce=restricted")

		pinned := ns.DeepCopy()
		pinned.Labels[labelPSAEnforceVersion] = "v1.29"
		requireDenied(t, s.operator.Patch(ctx, pinned, client.MergeFrom(ns), client.DryRunAll),
			"must keep pod-security.kubernetes.io/enforce=restricted")

		restricted := ns.DeepCopy()
		restricted.Labels[labelPSAEnforce] = psaRestricted
		restricted.Labels[labelPSAEnforceVersion] = psaLatest
		restricted.Labels["team"] = "operator-again"
		require.NoError(t, s.operator.Patch(ctx, restricted, client.MergeFrom(ns), client.DryRunAll),
			"a patch keeping restricted/latest is allowed")
	})

	t.Run("operator creates a tenant namespace without restricted", func(t *testing.T) {
		ns := tenantNamespace("tenant-nspriv", "nspriv", string(testTenantUID("nspriv")))
		ns.Labels[labelPSAEnforce] = "baseline"
		requireDenied(t, s.operator.Create(ctx, ns, client.DryRunAll),
			"must keep pod-security.kubernetes.io/enforce=restricted")
	})

	// Final review (deploy-base): on an existing tenant namespace even the
	// operator may not remove or change the tenant label or UID; dropping
	// the label would take the namespace out of tenant-service-type's
	// selector while the operator still holds Service writes there.
	t.Run("operator removes or changes the tenant label or uid", func(t *testing.T) {
		ns := &corev1.Namespace{}
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-nsid"}, ns))

		for name, mutate := range map[string]func(*corev1.Namespace){
			"remove label": func(n *corev1.Namespace) { delete(n.Labels, tenancyv1alpha1.LabelTenant) },
			"change label": func(n *corev1.Namespace) { n.Labels[tenancyv1alpha1.LabelTenant] = "other" },
			"remove uid":   func(n *corev1.Namespace) { delete(n.Annotations, tenancyv1alpha1.AnnotationTenantUID) },
			"change uid": func(n *corev1.Namespace) {
				n.Annotations[tenancyv1alpha1.AnnotationTenantUID] = string(testTenantUID("other"))
			},
		} {
			t.Run(name, func(t *testing.T) {
				changed := ns.DeepCopy()
				mutate(changed)
				// Sent as a merge patch, the only namespace write the
				// operator holds (review 6.4 B1).
				requireDenied(t, s.operator.Patch(ctx, changed, client.MergeFrom(ns), client.DryRunAll),
					"cannot be changed or removed")
			})
		}

		same := ns.DeepCopy()
		same.Labels["team"] = "operator-keeps-identity"
		require.NoError(t, s.operator.Patch(ctx, same, client.MergeFrom(ns), client.DryRunAll),
			"a patch keeping the label and uid is allowed")
	})

	t.Run("non-operator changes the uid or removes the label", func(t *testing.T) {
		ns := &corev1.Namespace{}
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-nsid"}, ns))

		changed := ns.DeepCopy()
		changed.Annotations[tenancyv1alpha1.AnnotationTenantUID] = string(testTenantUID("other"))
		requireDenied(t, s.admin.Update(ctx, changed, client.DryRunAll), "only the controlplane operator")

		stripped := ns.DeepCopy()
		delete(stripped.Labels, tenancyv1alpha1.LabelTenant)
		requireDenied(t, s.admin.Update(ctx, stripped, client.DryRunAll), "only the controlplane operator")

		other := ns.DeepCopy()
		other.Labels["team"] = "x"
		require.NoError(t, s.admin.Update(ctx, other, client.DryRunAll), "other labels stay writable")
	})
}

func testRoute(namespace, host string) *gatewayv1.HTTPRoute {
	return workload.HTTPRoute("x", namespace, host, workload.DefaultGatewayRef())
}

// Review 6.4 H1: a route for alpha's hostname is refused outside
// tenant-alpha even in a namespace labelled alpha, and a tenant route may
// attach only to the shared Gateway and send traffic only to its own
// headscale Service.
func TestRoutePolicy_NamespaceMustMatchLabel(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()

	// A namespace "evil" labelled tenant=rpalpha can exist only while the
	// namespace identity policy is unbound: lift it, create the namespace,
	// restore it.
	binding := &unstructured.Unstructured{}
	binding.SetAPIVersion("admissionregistration.k8s.io/v1")
	binding.SetKind("ValidatingAdmissionPolicyBinding")
	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-namespace-identity"}, binding))

	saved := binding.DeepCopy()
	saved.SetResourceVersion("")
	saved.SetUID("")
	saved.SetManagedFields(nil)
	saved.SetCreationTimestamp(metav1.Time{})
	saved.SetGeneration(0)

	require.NoError(t, s.admin.Delete(ctx, binding))
	require.Eventually(t, func() bool {
		return s.admin.Create(ctx, tenantNamespace("evil-rp", "rpalpha", "")) == nil
	}, envTimeout, envTick)
	require.NoError(t, s.admin.Create(ctx, saved))
	require.NoError(t, waitForNamespacePolicy(ctx, s.admin))

	err := s.admin.Create(ctx, testRoute("evil-rp", "rpalpha.know-me.tools"), client.DryRunAll)
	requireDenied(t, err, "only allowed in namespace tenant-rpalpha")

	require.NoError(t, s.operator.Create(ctx, tenantNamespace("tenant-rpbravo", "rpbravo", string(testTenantUID("rpbravo")))))

	require.NoError(t, s.admin.Create(ctx, testRoute("tenant-rpbravo", "rpbravo.know-me.tools"), client.DryRunAll),
		"the operator's own route shape is accepted")

	foreignBackend := testRoute("tenant-rpbravo", "rpbravo.know-me.tools")
	foreignBackend.Spec.Rules[0].BackendRefs[0].Namespace = ptr.To(gatewayv1.Namespace("tenant-rpother"))
	requireDenied(t, s.admin.Create(ctx, foreignBackend, client.DryRunAll), "Service headscale in their own namespace")

	otherService := testRoute("tenant-rpbravo", "rpbravo.know-me.tools")
	otherService.Spec.Rules[0].BackendRefs[0].Name = "kubernetes"
	requireDenied(t, s.admin.Create(ctx, otherService, client.DryRunAll), "Service headscale in their own namespace")

	otherGateway := testRoute("tenant-rpbravo", "rpbravo.know-me.tools")
	otherGateway.Spec.ParentRefs[0].Name = "attacker"
	requireDenied(t, s.admin.Create(ctx, otherGateway, client.DryRunAll), "Gateway envoy-gateway-system/tenants")

	// Re-review 6.6 NL2: a mirror (or any) filter would copy decrypted
	// /api/v1 traffic elsewhere, so filters are refused on rules and on
	// backendRefs.
	mirror := gatewayv1.HTTPRouteFilter{
		Type: gatewayv1.HTTPRouteFilterRequestMirror,
		RequestMirror: &gatewayv1.HTTPRequestMirrorFilter{
			BackendRef: gatewayv1.BackendObjectReference{
				Name:      "attacker",
				Namespace: ptr.To(gatewayv1.Namespace("default")),
				Port:      ptr.To(gatewayv1.PortNumber(80)),
			},
		},
	}

	ruleFilter := testRoute("tenant-rpbravo", "rpbravo.know-me.tools")
	ruleFilter.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{mirror}
	requireDenied(t, s.admin.Create(ctx, ruleFilter, client.DryRunAll), "may not use filters")

	backendFilter := testRoute("tenant-rpbravo", "rpbravo.know-me.tools")
	backendFilter.Spec.Rules[0].BackendRefs[0].Filters = []gatewayv1.HTTPRouteFilter{mirror}
	requireDenied(t, s.admin.Create(ctx, backendFilter, client.DryRunAll), "may not use filters")
}

// Re-review 6.6 NM2: in a tenant-labelled namespace only ClusterIP
// Services without externalIPs are admitted, whoever writes them; the
// operator's headscale Service shape passes.
func TestServiceTypePolicy(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()

	require.NoError(t, s.operator.Create(ctx, tenantNamespace("tenant-svcpol", "svcpol", string(testTenantUID("svcpol")))))

	svc := func(mutate func(*corev1.ServiceSpec)) *corev1.Service {
		out := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-svcpol", Name: "probe"},
			Spec: corev1.ServiceSpec{
				Selector: map[string]string{"app": "probe"},
				Ports:    []corev1.ServicePort{{Name: "http", Port: 8080}},
			},
		}
		mutate(&out.Spec)

		return out
	}

	const want = "must be type ClusterIP without externalIPs"

	for name, mutate := range map[string]func(*corev1.ServiceSpec){
		"LoadBalancer": func(sp *corev1.ServiceSpec) { sp.Type = corev1.ServiceTypeLoadBalancer },
		"NodePort":     func(sp *corev1.ServiceSpec) { sp.Type = corev1.ServiceTypeNodePort },
		"ExternalName": func(sp *corev1.ServiceSpec) {
			sp.Type = corev1.ServiceTypeExternalName
			sp.ExternalName = "attacker.example.com"
			sp.Selector = nil
		},
		"ClusterIP with externalIPs": func(sp *corev1.ServiceSpec) {
			sp.Type = corev1.ServiceTypeClusterIP
			sp.ExternalIPs = []string{"198.51.100.7"}
		},
	} {
		t.Run(name+" refused", func(t *testing.T) {
			requireDenied(t, s.admin.Create(ctx, svc(mutate), client.DryRunAll), want)
		})
	}

	t.Run("ClusterIP accepted", func(t *testing.T) {
		require.NoError(t, s.admin.Create(ctx, svc(func(sp *corev1.ServiceSpec) { sp.Type = corev1.ServiceTypeClusterIP }), client.DryRunAll))
		require.NoError(t, s.admin.Create(ctx, svc(func(*corev1.ServiceSpec) {}), client.DryRunAll), "type defaults to ClusterIP")
	})

	t.Run("outside tenant namespaces not constrained", func(t *testing.T) {
		lb := svc(func(sp *corev1.ServiceSpec) { sp.Type = corev1.ServiceTypeLoadBalancer })
		lb.Namespace = "default"
		require.NoError(t, s.admin.Create(ctx, lb, client.DryRunAll))
	})
}

// Review 6.4 B1 (boundary R6): as the operator ServiceAccount, writes
// outside tenant namespaces are refused by RBAC or admission, yet a full
// reconcile of a tenant succeeds with exactly the shipped permissions.
func TestEnvtest_OperatorRBACScope(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()

	t.Run("Secret in kube-system", func(t *testing.T) {
		err := s.operator.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "x"}})
		require.True(t, apierrors.IsForbidden(err), "got %v", err)

		err = s.operator.Get(ctx, types.NamespacedName{Namespace: "kube-system", Name: AdminKeySecretName}, &corev1.Secret{})
		require.True(t, apierrors.IsForbidden(err), "got %v", err)
	})

	t.Run("Deployment in default", func(t *testing.T) {
		d := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "x"},
			Spec: appsv1.DeploymentSpec{
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"a": "b"}},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "x"}}},
				},
			},
		}
		require.True(t, apierrors.IsForbidden(s.operator.Create(ctx, d)))
	})

	t.Run("RoleBinding in kube-system", func(t *testing.T) {
		rb := TenantRoleBinding("kube-system", "alpha", types.NamespacedName{Namespace: DefaultOperatorNamespace, Name: DefaultOperatorServiceAccount})
		requireDenied(t, s.operator.Create(ctx, rb, client.DryRunAll), "only bind roles in tenant namespaces")
	})

	t.Run("operator namespace Secrets by name only", func(t *testing.T) {
		require.NoError(t, s.operator.Get(ctx, fakeAdminSecretKey, &corev1.Secret{}))

		err := s.operator.Get(ctx, types.NamespacedName{Namespace: DefaultOperatorNamespace, Name: "other"}, &corev1.Secret{})
		require.True(t, apierrors.IsForbidden(err), "got %v", err)
	})

	t.Run("full reconcile as the operator", func(t *testing.T) {
		require.NoError(t, s.admin.Create(ctx, newTenant("rbac-alpha")))

		alloc, err := ipam.NewAllocator(s.operator, s.operator, envLedgerKey)
		require.NoError(t, err)

		r := &TenantReconciler{
			Client:         s.operator,
			APIReader:      s.operator,
			Allocator:      alloc,
			AdminSecret:    fakeAdminSecretKey,
			NewProvisioner: (&fakeProvisioner{}).factory,
		}
		newInstanceFakes(t).wire(r)

		tenant := &tenancyv1alpha1.Tenant{}
		deadline := time.Now().Add(2 * envTimeout)

		for {
			res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "rbac-alpha"}})
			require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "rbac-alpha"}, tenant))

			if meta.IsStatusConditionTrue(tenant.Status.Conditions, tenancyv1alpha1.ConditionReady) {
				break
			}

			require.True(t, time.Now().Before(deadline), "tenant not Ready as the operator (last error %v): %+v", err, tenant.Status.Conditions)
			time.Sleep(min(max(res.RequeueAfter, envTick), time.Second))
		}

		rb := &rbacv1.RoleBinding{}
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Namespace: "tenant-rbac-alpha", Name: OperatorRoleBindingName}, rb))
		require.Equal(t, TenantWorkloadClusterRole, rb.RoleRef.Name)

		ns := &corev1.Namespace{}
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-rbac-alpha"}, ns))
		require.Equal(t, string(tenant.UID), ns.Annotations[tenancyv1alpha1.AnnotationTenantUID])
		require.False(t, strings.Contains(fmt.Sprint(tenant.Status.Conditions), "Forbidden"))
	})

	// The full reconcile proves the subject check admits the operator's own
	// ServiceAccount; this proves it still refuses any other subject in a
	// valid tenant namespace (the namespace field must actually be read).
	t.Run("RoleBinding for another ServiceAccount in a tenant namespace", func(t *testing.T) {
		for _, sa := range []types.NamespacedName{
			{Namespace: "kube-system", Name: DefaultOperatorServiceAccount},
			{Namespace: DefaultOperatorNamespace, Name: "default"},
		} {
			rb := TenantRoleBinding("tenant-rbac-alpha", "rbac-alpha", sa)
			rb.Name = "foreign-subject"
			requireDenied(t, s.operator.Create(ctx, rb, client.DryRunAll), "only bind its own ServiceAccount")
		}
	})
}
