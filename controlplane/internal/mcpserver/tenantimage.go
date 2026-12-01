package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// imageDigestPattern mirrors the CEL rule on TenantSpec.HeadscaleImage.
var imageDigestPattern = regexp.MustCompile(`^[^@\s]+(:[^@\s/]+)?@sha256:[a-f0-9]{64}$`)

// maxImageLength mirrors the CRD's MaxLength on spec.headscaleImage.
const maxImageLength = 512

// ErrImageNotAllowed means an image's repository is not on the allowlist.
var ErrImageNotAllowed = errors.New("image repository not allowed")

func validImage(image string) error {
	if len(image) > maxImageLength {
		return fmt.Errorf("%w: image exceeds %d characters", ErrInvalidArgument, maxImageLength)
	}

	if !imageDigestPattern.MatchString(image) {
		return fmt.Errorf("%w: image %q must be pinned by digest: <repo>[:tag]@sha256:<64 lowercase hex>", ErrInvalidArgument, image)
	}

	return nil
}

// createImageAllowed gates an image chosen at creation: a new tenant has
// no current image to compare against, so it needs privileged writes and an
// explicit --allowed-image-repositories entry.
func (s *Server) createImageAllowed(image string) error {
	if err := validImage(image); err != nil {
		return err
	}

	if !s.cfg.AllowPrivilegedWrites || len(s.cfg.AllowedImageRepositories) == 0 {
		return fmt.Errorf("%w: headscale_image at creation needs --allow-privileged-writes and --allowed-image-repositories; "+
			"omit it to use the operator default", ErrImageNotAllowed)
	}

	if !workload.RepositoryAllowed(image, s.cfg.AllowedImageRepositories) {
		return fmt.Errorf("%w: repository %q is not in --allowed-image-repositories", ErrImageNotAllowed, workload.ImageRepository(image))
	}

	return nil
}

// imageAllowed checks an override against the allowlist: the configured
// --allowed-image-repositories, or else the repositories the tenant already
// runs (status.headscaleImage, spec.headscaleImage). Clearing the override
// is always allowed.
func (s *Server) imageAllowed(t *tenancyv1alpha1.Tenant, image string) error {
	if image == "" {
		return nil
	}

	allowed := s.cfg.AllowedImageRepositories
	if len(allowed) == 0 {
		for _, current := range []string{t.Status.HeadscaleImage, t.Spec.HeadscaleImage} {
			if current != "" {
				allowed = append(allowed, workload.ImageRepository(current))
			}
		}
	}

	if len(allowed) == 0 {
		return fmt.Errorf("%w: tenant %q has no current image to compare against; pass --allowed-image-repositories",
			ErrImageNotAllowed, t.Name)
	}

	if !workload.RepositoryAllowed(image, allowed) {
		return fmt.Errorf("%w: repository %q is not allowed (allowed: %v)", ErrImageNotAllowed, workload.ImageRepository(image), allowed)
	}

	return nil
}

func (s *Server) tenantSetImage(ctx context.Context, c client.Client, in tenantSetImageArgs) (any, error) {
	if in.Image != "" {
		if err := validImage(in.Image); err != nil {
			return nil, err
		}
	}

	t, err := patchTenant(ctx, c, in.Name, func(t *tenancyv1alpha1.Tenant) error {
		if err := s.imageAllowed(t, in.Image); err != nil {
			return err
		}

		t.Spec.HeadscaleImage = in.Image

		return nil
	})
	if err != nil {
		return nil, err
	}

	return map[string]any{"name": t.Name, "headscaleImage": t.Spec.HeadscaleImage, "rolledOutImage": t.Status.HeadscaleImage}, nil
}
