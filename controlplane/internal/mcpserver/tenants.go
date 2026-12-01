package mcpserver

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/naming"
)

type conditionOut struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type tenantSummary struct {
	Name        string     `json:"name"`
	Ready       string     `json:"ready"`
	ReadyReason string     `json:"readyReason,omitempty"`
	Hostname    string     `json:"hostname,omitempty"`
	Suspended   bool       `json:"suspended"`
	Deleting    bool       `json:"deleting"`
	PurgeAfter  *time.Time `json:"purgeAfter,omitempty"`
}

type tenantDetail struct {
	Name               string         `json:"name"`
	Spec               tenantSpecOut  `json:"spec"`
	Status             tenantStatus   `json:"status"`
	Conditions         []conditionOut `json:"conditions"`
	DeletionRequested  *time.Time     `json:"deletionRequested,omitempty"`
	PurgeAfterOverride string         `json:"purgeAfterAnnotation,omitempty"`
}

type tenantSpecOut struct {
	Suspend        bool   `json:"suspend"`
	HeadscaleImage string `json:"headscaleImage,omitempty"`
}

type tenantStatus struct {
	ObservedGeneration int64      `json:"observedGeneration"`
	Namespace          string     `json:"namespace,omitempty"`
	DatabaseName       string     `json:"databaseName,omitempty"`
	Hostname           string     `json:"hostname,omitempty"`
	MagicDNSBaseDomain string     `json:"magicDNSBaseDomain,omitempty"`
	IPv4Prefix         string     `json:"ipv4Prefix,omitempty"`
	IPv6Prefix         string     `json:"ipv6Prefix,omitempty"`
	AdminKeySecret     string     `json:"adminKeySecret,omitempty"`
	PreAuthKeySecret   string     `json:"preAuthKeySecret,omitempty"`
	HeadscaleImage     string     `json:"headscaleImage,omitempty"`
	PurgeAfter         *time.Time `json:"purgeAfter,omitempty"`
}

type (
	tenantNameArgs struct {
		Name string `json:"name" jsonschema:"Tenant name."`
	}
	tenantListArgs   struct{}
	tenantCreateArgs struct {
		Name           string `json:"name" jsonschema:"New tenant name: lowercase DNS label, at most 40 characters, not a reserved name (derp, api, ts, www, auth, admin, controlplane)."`
		Suspend        bool   `json:"suspend,omitempty" jsonschema:"Create the tenant suspended."`
		HeadscaleImage string `json:"headscale_image,omitempty" jsonschema:"Optional headscale image override pinned by digest: repo[:tag]@sha256:<64 lowercase hex>."`
	}
	tenantSetImageArgs struct {
		Name  string `json:"name" jsonschema:"Tenant name."`
		Image string `json:"image" jsonschema:"Image pinned by digest (repo[:tag]@sha256:<64 lowercase hex>), or an empty string to return to the operator default."`
	}
	tenantDeleteArgs struct {
		Name    string `json:"name" jsonschema:"Tenant name."`
		Confirm string `json:"confirm" jsonschema:"Must equal name exactly; guards against deleting the wrong tenant."`
	}
	tenantExtendPurgeArgs struct {
		Name       string `json:"name" jsonschema:"Name of a tenant that is being deleted."`
		PurgeAfter string `json:"purge_after" jsonschema:"RFC 3339 time after which the tenant's data is purged; must be later than the current purge time."`
	}
)

func nameLabel(in tenantNameArgs) string { return "tenant/" + in.Name }

func registerTenants(s *Server) {
	addKubeTool(s, toolSpec{name: "tenants_list", description: "List the control plane's tenants with readiness, hostname and lifecycle state."},
		func(tenantListArgs) string { return "tenants" }, tenantsList)
	addKubeTool(s, toolSpec{name: "tenant_get", description: "Show one tenant's spec, status and conditions."}, nameLabel, tenantGet)
	addKubeTool(s, toolSpec{name: "tenant_create", mutating: true, description: "Create a tenant (a new isolated headscale tailnet); headscale_image needs privileged writes and an image allowlist."},
		func(in tenantCreateArgs) string { return "tenant/" + in.Name }, s.tenantCreate)
	addKubeTool(s, toolSpec{name: "tenant_suspend", mutating: true, description: "Suspend a tenant: scale its headscale to zero and deny its nodes the relay, keeping all data."}, nameLabel, tenantSuspend)
	addKubeTool(s, toolSpec{name: "tenant_resume", mutating: true, description: "Resume a suspended tenant."}, nameLabel, tenantResume)
	addKubeTool(s, toolSpec{name: "tenant_set_image", mutating: true, privileged: true, description: "Set or clear a tenant's digest-pinned headscale image override (a per-tenant upgrade); the repository must be on the allowlist, by default the one the tenant already runs."},
		func(in tenantSetImageArgs) string { return "tenant/" + in.Name }, s.tenantSetImage)
	addKubeTool(s, toolSpec{name: "tenant_delete", mutating: true, destructive: true, description: "Delete a tenant (data is purged after the grace period); confirm must equal the name."},
		func(in tenantDeleteArgs) string { return "tenant/" + in.Name }, tenantDelete)
	addKubeTool(s, toolSpec{name: "tenant_extend_purge", mutating: true, description: "Postpone the purge of a deleted tenant's data to a later time."},
		func(in tenantExtendPurgeArgs) string { return "tenant/" + in.Name }, tenantExtendPurge)
}

func validName(name string) error {
	if err := naming.Validate(name); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}

	return nil
}

func tenantsList(ctx context.Context, c client.Client, _ tenantListArgs) (any, error) {
	var list tenancyv1alpha1.TenantList

	if err := c.List(ctx, &list); err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}

	out := make([]tenantSummary, 0, len(list.Items))

	for i := range list.Items {
		t := &list.Items[i]
		sum := tenantSummary{
			Name:      t.Name,
			Ready:     string(metav1.ConditionUnknown),
			Hostname:  t.Status.Hostname,
			Suspended: t.Spec.Suspend,
			Deleting:  t.DeletionTimestamp != nil,
		}

		if ready := meta.FindStatusCondition(t.Status.Conditions, tenancyv1alpha1.ConditionReady); ready != nil {
			sum.Ready, sum.ReadyReason = string(ready.Status), ready.Reason
		}

		if t.Status.PurgeAfter != nil {
			sum.PurgeAfter = &t.Status.PurgeAfter.Time
		}

		out = append(out, sum)
	}

	return map[string]any{"tenants": out}, nil
}

func tenantGet(ctx context.Context, c client.Client, in tenantNameArgs) (any, error) {
	if err := validName(in.Name); err != nil {
		return nil, err
	}

	t, err := getTenant(ctx, c, in.Name)
	if err != nil {
		return nil, err
	}

	return map[string]any{"tenant": tenantDetailFrom(t)}, nil
}

func tenantDetailFrom(t *tenancyv1alpha1.Tenant) tenantDetail {
	st := t.Status
	out := tenantDetail{
		Name: t.Name,
		Spec: tenantSpecOut{Suspend: t.Spec.Suspend, HeadscaleImage: t.Spec.HeadscaleImage},
		Status: tenantStatus{
			ObservedGeneration: st.ObservedGeneration,
			Namespace:          st.Namespace,
			DatabaseName:       st.DatabaseName,
			Hostname:           st.Hostname,
			MagicDNSBaseDomain: st.MagicDNSBaseDomain,
			IPv4Prefix:         st.IPv4Prefix,
			IPv6Prefix:         st.IPv6Prefix,
			AdminKeySecret:     st.AdminKeySecret,
			PreAuthKeySecret:   st.PreAuthKeySecret,
			HeadscaleImage:     st.HeadscaleImage,
		},
		Conditions:         make([]conditionOut, 0, len(st.Conditions)),
		PurgeAfterOverride: t.Annotations[tenancyv1alpha1.AnnotationPurgeAfter],
	}

	if st.PurgeAfter != nil {
		out.Status.PurgeAfter = &st.PurgeAfter.Time
	}

	if t.DeletionTimestamp != nil {
		out.DeletionRequested = &t.DeletionTimestamp.Time
	}

	for _, cond := range st.Conditions {
		out.Conditions = append(out.Conditions, conditionOut{
			Type: cond.Type, Status: string(cond.Status), Reason: cond.Reason, Message: cond.Message,
		})
	}

	return out
}

func (s *Server) tenantCreate(ctx context.Context, c client.Client, in tenantCreateArgs) (any, error) {
	if err := validName(in.Name); err != nil {
		return nil, err
	}

	if in.HeadscaleImage != "" {
		if err := s.createImageAllowed(in.HeadscaleImage); err != nil {
			return nil, err
		}
	}

	tenant := &tenancyv1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: in.Name},
		Spec:       tenancyv1alpha1.TenantSpec{Suspend: in.Suspend, HeadscaleImage: in.HeadscaleImage},
	}

	if err := c.Create(ctx, tenant); err != nil {
		return nil, fmt.Errorf("create tenant %q: %w", in.Name, err)
	}

	return map[string]any{
		"created": true,
		"name":    in.Name,
		"note":    "provisioning is asynchronous; poll tenant_get until the Ready condition is True",
	}, nil
}

// patchTenant reads the tenant, applies mutate to a copy and sends the
// difference as a merge patch.
func patchTenant(ctx context.Context, c client.Client, name string, mutate func(*tenancyv1alpha1.Tenant) error) (*tenancyv1alpha1.Tenant, error) {
	if err := validName(name); err != nil {
		return nil, err
	}

	current, err := getTenant(ctx, c, name)
	if err != nil {
		return nil, err
	}

	desired := current.DeepCopy()
	if err := mutate(desired); err != nil {
		return nil, err
	}

	if err := c.Patch(ctx, desired, client.MergeFrom(current)); err != nil {
		return nil, fmt.Errorf("patch tenant %q: %w", name, err)
	}

	return desired, nil
}

func setSuspend(ctx context.Context, c client.Client, name string, suspend bool) (any, error) {
	t, err := patchTenant(ctx, c, name, func(t *tenancyv1alpha1.Tenant) error {
		t.Spec.Suspend = suspend

		return nil
	})
	if err != nil {
		return nil, err
	}

	return map[string]any{"name": t.Name, "suspend": t.Spec.Suspend}, nil
}

func tenantSuspend(ctx context.Context, c client.Client, in tenantNameArgs) (any, error) {
	return setSuspend(ctx, c, in.Name, true)
}

func tenantResume(ctx context.Context, c client.Client, in tenantNameArgs) (any, error) {
	return setSuspend(ctx, c, in.Name, false)
}

func tenantDelete(ctx context.Context, c client.Client, in tenantDeleteArgs) (any, error) {
	if err := validName(in.Name); err != nil {
		return nil, err
	}

	if err := requireConfirm(in.Confirm, in.Name, "tenant name"); err != nil {
		return nil, err
	}

	t, err := getTenant(ctx, c, in.Name)
	if err != nil {
		return nil, err
	}

	if err := c.Delete(ctx, t, client.Preconditions{UID: &t.UID}); err != nil {
		return nil, fmt.Errorf("delete tenant %q: %w", in.Name, err)
	}

	return map[string]any{
		"deletionRequested": true,
		"name":              in.Name,
		"note":              "the tenant is quiesced and its data kept until status.purgeAfter; use tenant_extend_purge to postpone",
	}, nil
}

func tenantExtendPurge(ctx context.Context, c client.Client, in tenantExtendPurgeArgs) (any, error) {
	when, err := time.Parse(time.RFC3339, in.PurgeAfter)
	if err != nil {
		return nil, fmt.Errorf("%w: purge_after must be an RFC 3339 time: %w", ErrInvalidArgument, err)
	}

	// Whole seconds first, so the "later than" check compares the value that
	// is actually stored.
	when = when.Truncate(time.Second)

	t, err := patchTenant(ctx, c, in.Name, func(t *tenancyv1alpha1.Tenant) error {
		return applyPurgeAfter(t, when)
	})
	if err != nil {
		return nil, err
	}

	return map[string]any{"name": t.Name, "purgeAfter": t.Annotations[tenancyv1alpha1.AnnotationPurgeAfter]}, nil
}

// applyPurgeAfter sets the purge-after annotation on a deleted tenant to
// when, which must be later than the current purge time (the annotation,
// else status.purgeAfter) and in the future.
func applyPurgeAfter(t *tenancyv1alpha1.Tenant, when time.Time) error {
	if t.DeletionTimestamp == nil {
		return fmt.Errorf("%w: tenant %q is not being deleted; there is no purge to postpone", ErrInvalidArgument, t.Name)
	}

	current := time.Now()

	if t.Status.PurgeAfter != nil && t.Status.PurgeAfter.After(current) {
		current = t.Status.PurgeAfter.Time
	}

	if v, err := time.Parse(time.RFC3339, t.Annotations[tenancyv1alpha1.AnnotationPurgeAfter]); err == nil && v.After(current) {
		current = v
	}

	if !when.After(current) {
		return fmt.Errorf("%w: purge_after %s must be later than the current purge time %s",
			ErrInvalidArgument, when.UTC().Format(time.RFC3339), current.UTC().Format(time.RFC3339))
	}

	if t.Annotations == nil {
		t.Annotations = map[string]string{}
	}

	t.Annotations[tenancyv1alpha1.AnnotationPurgeAfter] = when.UTC().Format(time.RFC3339)

	return nil
}
