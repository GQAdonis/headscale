package verify

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// KubeTenantLister lists Ready tenants from a controller-runtime reader
// (the manager's informer cache in the operator, so no API call per
// request).
type KubeTenantLister struct {
	Reader client.Reader
}

var _ TenantLister = KubeTenantLister{}

// TargetURL is the in-cluster /verify URL of a tenant's headscale Service.
func TargetURL(tenant string) string {
	return fmt.Sprintf("http://%s.%s.svc:%d%s",
		workload.ServiceName, naming.Derive(tenant).Namespace, hsconfig.HTTPPort, Path)
}

// ReadyTenants returns one target per tenant whose Ready condition is True,
// sorted by name. Names that fail validation are skipped (they cannot exist
// past admission, but the name becomes part of a URL).
func (l KubeTenantLister) ReadyTenants(ctx context.Context) ([]Target, error) {
	var list tenancyv1alpha1.TenantList
	if err := l.Reader.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}

	targets := make([]Target, 0, len(list.Items))

	for i := range list.Items {
		t := &list.Items[i]
		if !meta.IsStatusConditionTrue(t.Status.Conditions, tenancyv1alpha1.ConditionReady) {
			continue
		}

		if naming.Validate(t.Name) != nil {
			continue
		}

		targets = append(targets, Target{Tenant: t.Name, URL: TargetURL(t.Name)})
	}

	slices.SortFunc(targets, func(a, b Target) int { return strings.Compare(a.Tenant, b.Tenant) })

	return targets, nil
}
