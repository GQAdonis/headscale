package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/naming"
)

// Admission tests run against the envtest API server with the shipped CRD,
// so they exercise the CEL rules in deploy/base/crd, not a Go mirror. The
// reconciler is running, which makes "no namespace or allocation is
// created" a meaningful check.

const noSideEffectWindow = 3 * time.Second

func TestAdmissionAccepts40CharacterName(t *testing.T) {
	s := requireEnvSuite(t)

	name := "a" + strings.Repeat("b", 38) + "c"
	require.Len(t, name, 40)

	createTenant(t, s.client, name)
	tenant := waitReady(t, s.client, name)
	require.Equal(t, "tenant-"+name, tenant.Status.Namespace)
}

func TestAdmissionRejects41CharacterName(t *testing.T) {
	s := requireEnvSuite(t)

	name := strings.Repeat("a", 41)

	err := s.client.Create(context.Background(), newTenant(name))
	require.Error(t, err)
	require.True(t, apierrors.IsInvalid(err), "want Invalid, got %v", err)
	require.Contains(t, err.Error(), "at most 40 characters")

	requireNoSideEffects(t, s, name)
}

func TestAdmissionRejectsReservedNames(t *testing.T) {
	s := requireEnvSuite(t)

	for _, name := range naming.ReservedNames {
		t.Run(name, func(t *testing.T) {
			err := s.client.Create(context.Background(), newTenant(name))
			require.Error(t, err)
			require.True(t, apierrors.IsInvalid(err), "want Invalid, got %v", err)
			require.Contains(t, err.Error(), "reserved")

			got := &tenancyv1alpha1.Tenant{}
			err = s.client.Get(context.Background(), types.NamespacedName{Name: name}, got)
			require.True(t, apierrors.IsNotFound(err), "no Tenant object may exist for %q", name)
		})
	}

	requireNoSideEffects(t, s, "derp")
}

func TestAdmissionRejectsUppercaseAndUnderscore(t *testing.T) {
	s := requireEnvSuite(t)

	for _, name := range []string{"Alpha", "a_b"} {
		t.Run(name, func(t *testing.T) {
			err := s.client.Create(context.Background(), newTenant(name))
			require.Error(t, err)
			require.True(t, apierrors.IsInvalid(err), "want Invalid, got %v", err)
		})
	}
}

// requireNoSideEffects checks, for a window long enough for the running
// reconciler to act, that no namespace and no ledger entry appear.
func requireNoSideEffects(t *testing.T, s *envSuite, name string) {
	t.Helper()

	require.Never(t, func() bool {
		err := s.client.Get(context.Background(), types.NamespacedName{Name: "tenant-" + name}, &corev1.Namespace{})
		if err == nil {
			return true
		}

		ledger := &corev1.ConfigMap{}
		if err := s.client.Get(context.Background(), envLedgerKey, ledger); err == nil {
			_, found := ledger.Data[name]

			return found
		}

		return false
	}, noSideEffectWindow, envTick, "rejected tenant %q must not get a namespace or an allocation", name)
}

// digest64 is 64 lowercase hex characters; it names no real image.
const digest64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// headscaleImageMessage is the CRD's CEL message for spec.headscaleImage.
const headscaleImageMessage = "headscaleImage must be pinned by digest"

func tenantWithImage(name, image string) *tenancyv1alpha1.Tenant {
	tenant := newTenant(name)
	tenant.Spec.HeadscaleImage = image

	return tenant
}

// extend-tenant-lifecycle-api 2.2: the CEL rule on spec.headscaleImage
// rejects every image that is not digest-pinned. A rejected create stores
// nothing.
func TestAdmissionRejectsUnpinnedHeadscaleImage(t *testing.T) {
	s := requireEnvSuite(t)

	tests := []struct {
		name   string
		tenant string
		image  string
	}{
		{name: "tag only", tenant: "img-tag-only", image: "headscale:tag-without-digest"},
		{name: "repository only", tenant: "img-repo-only", image: "registry.local/headscale"},
		{name: "short digest", tenant: "img-short-digest", image: "registry.local/headscale:v1@sha256:" + digest64[:63]},
		{name: "long digest", tenant: "img-long-digest", image: "registry.local/headscale:v1@sha256:" + digest64 + "0"},
		{name: "uppercase hex", tenant: "img-uppercase", image: "registry.local/headscale:v1@sha256:" + strings.ToUpper(digest64)},
		{name: "non-hex digest", tenant: "img-non-hex", image: "registry.local/headscale@sha256:" + strings.Repeat("g", 64)},
		{name: "empty digest", tenant: "img-empty-digest", image: "registry.local/headscale:v1@sha256:"},
		{name: "other algorithm", tenant: "img-sha512", image: "registry.local/headscale@sha512:" + digest64},
		{name: "no repository", tenant: "img-no-repo", image: "@sha256:" + digest64},
		{name: "whitespace", tenant: "img-whitespace", image: "registry.local/head scale@sha256:" + digest64},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := s.client.Create(context.Background(), tenantWithImage(tt.tenant, tt.image))
			require.Error(t, err)
			require.True(t, apierrors.IsInvalid(err), "want Invalid, got %v", err)
			require.Contains(t, err.Error(), headscaleImageMessage)

			got := &tenancyv1alpha1.Tenant{}
			err = s.client.Get(context.Background(), types.NamespacedName{Name: tt.tenant}, got)
			require.True(t, apierrors.IsNotFound(err), "no Tenant may be stored for %q", tt.image)
		})
	}
}

// Digest-pinned images are accepted with or without a tag, and from a
// registry with a port and a nested path. Server-side dry run runs the
// full admission chain without storing a Tenant the reconciler would
// provision.
func TestAdmissionAcceptsDigestPinnedHeadscaleImage(t *testing.T) {
	s := requireEnvSuite(t)

	for name, image := range map[string]string{
		"img-ok-tag":       "registry.local/headscale:v1@sha256:" + digest64,
		"img-ok-no-tag":    "headscale@sha256:" + digest64,
		"img-ok-port-path": "registry.local:5000/team/headscale:v0.30.0-dev@sha256:" + digest64,
	} {
		t.Run(name, func(t *testing.T) {
			tenant := tenantWithImage(name, image)
			require.NoError(t, s.client.Create(context.Background(), tenant, client.DryRunAll))
			require.Equal(t, image, tenant.Spec.HeadscaleImage)
		})
	}
}

// A Tenant without a spec (as every Tenant before this change) is still
// accepted, and defaulting stores spec.suspend: false (scenario "Default is
// not suspended").
func TestAdmissionAcceptsTenantWithoutSpec(t *testing.T) {
	s := requireEnvSuite(t)

	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(tenancyv1alpha1.GroupVersion.WithKind("Tenant"))
	obj.SetName("img-no-spec")

	require.NoError(t, s.client.Create(context.Background(), obj, client.DryRunAll))

	suspend, found, err := unstructured.NestedBool(obj.Object, "spec", "suspend")
	require.NoError(t, err)
	require.True(t, found, "spec.suspend must be defaulted, got %v", obj.Object["spec"])
	require.False(t, suspend)

	_, found, err = unstructured.NestedString(obj.Object, "spec", "headscaleImage")
	require.NoError(t, err)
	require.False(t, found, "spec.headscaleImage has no default")
}

// LC-5 negative control: setting a tag-only image on a stored Tenant is
// rejected at admission and the stored Tenant is unchanged; spec.suspend
// can be set (scenario "Suspend accepted", here as a dry run so the
// tenant is not actually suspended).
func TestAdmissionRejectsTagOnlyImageUpdate(t *testing.T) {
	s := requireEnvSuite(t)

	const name = "img-lc5-update"

	createTenant(t, s.client, name)

	key := types.NamespacedName{Name: name}
	before := &tenancyv1alpha1.Tenant{}
	require.NoError(t, s.client.Get(context.Background(), key, before))

	patch := client.RawPatch(types.MergePatchType, []byte(`{"spec":{"headscaleImage":"headscale:tag-without-digest"}}`))
	err := s.client.Patch(context.Background(), before.DeepCopy(), patch)
	require.Error(t, err)
	require.True(t, apierrors.IsInvalid(err), "want Invalid, got %v", err)
	require.Contains(t, err.Error(), headscaleImageMessage)

	after := &tenancyv1alpha1.Tenant{}
	require.NoError(t, s.client.Get(context.Background(), key, after))
	require.Empty(t, after.Spec.HeadscaleImage)
	require.Equal(t, before.Generation, after.Generation, "a rejected patch must not change the stored spec")

	suspended := after.DeepCopy()
	suspendPatch := client.RawPatch(types.MergePatchType, []byte(`{"spec":{"suspend":true}}`))
	require.NoError(t, s.client.Patch(context.Background(), suspended, suspendPatch, client.DryRunAll))
	require.True(t, suspended.Spec.Suspend)
}
