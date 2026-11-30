package verify

import (
	"context"
	"fmt"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// KubeTenantLister lists tenants from a controller-runtime reader (the
// manager's informer cache in the operator, so no API call per request).
type KubeTenantLister struct {
	Reader client.Reader
}

var _ TenantLister = KubeTenantLister{}

// TargetURL is the in-cluster /verify URL of a tenant's headscale Service.
func TargetURL(tenant string) string {
	return fmt.Sprintf("http://%s.%s.svc:%d%s",
		workload.ServiceName, naming.Derive(tenant).Namespace, hsconfig.HTTPPort, Path)
}

// Ineligibility returns the deny reason for a tenant the fan-out must not
// ask, or "" for an eligible one (design decision 10). It reads the fields
// directly, never the Deleting or Suspended conditions, so a tenant stops
// being asked the moment its deletion timestamp or spec.suspend is
// visible, without waiting for a status write. Deletion takes precedence
// over suspension (decision 11).
func Ineligibility(t *tenancyv1alpha1.Tenant) string {
	switch {
	case !t.DeletionTimestamp.IsZero():
		return ReasonTenantDeleting
	case t.Spec.Suspend:
		return ReasonTenantSuspended
	}

	return ""
}

// ReadyTenants returns, sorted by name, one target per eligible tenant
// whose Ready condition is True, plus one target with Skip set per
// deleting or suspended tenant (whatever its Ready condition): those are
// never asked and only attribute denies. Names that fail validation are
// left out (they cannot exist past admission, but the name becomes part of
// a URL).
func (l KubeTenantLister) ReadyTenants(ctx context.Context) ([]Target, error) {
	var list tenancyv1alpha1.TenantList
	if err := l.Reader.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}

	targets := make([]Target, 0, len(list.Items))

	for i := range list.Items {
		t := &list.Items[i]
		if naming.Validate(t.Name) != nil {
			continue
		}

		if skip := Ineligibility(t); skip != "" {
			targets = append(targets, Target{Tenant: t.Name, Skip: skip})

			continue
		}

		if !meta.IsStatusConditionTrue(t.Status.Conditions, tenancyv1alpha1.ConditionReady) {
			continue
		}

		targets = append(targets, Target{Tenant: t.Name, URL: TargetURL(t.Name)})
	}

	slices.SortFunc(targets, func(a, b Target) int { return strings.Compare(a.Tenant, b.Tenant) })

	return targets, nil
}

// TenantEligible reports whether tenant would be asked now: a valid name,
// a Tenant that exists, is neither deleting nor suspended, and is Ready.
// It reads the one object by name (from the informer cache in the
// operator: an indexed lookup that copies one Tenant, not the whole
// list). A missing Tenant is not eligible; any other read error is
// returned, and the caller treats it as not eligible (fail closed).
func (l KubeTenantLister) TenantEligible(ctx context.Context, tenant string) (bool, error) {
	if naming.Validate(tenant) != nil {
		return false, nil //nolint:nilerr // an invalid name names no Tenant: not eligible.
	}

	var t tenancyv1alpha1.Tenant

	err := l.Reader.Get(ctx, client.ObjectKey{Name: tenant}, &t)
	switch {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("get tenant %s: %w", tenant, err)
	}

	return Ineligibility(&t) == "" && meta.IsStatusConditionTrue(t.Status.Conditions, tenancyv1alpha1.ConditionReady), nil
}
