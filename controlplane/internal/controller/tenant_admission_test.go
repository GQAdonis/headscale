package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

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
