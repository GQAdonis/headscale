package workload

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Repository allowlist for per-tenant image overrides (threat model §8,
// L14). Digest pinning makes an image immutable, but it says nothing about
// who published it: spec.headscaleImage runs with the tenant's database
// credential and noise key, so an override must also come from a
// repository the operator trusts.

var (
	// ErrImageRepositoryNotAllowed means an override's repository matches
	// no entry of --allowed-image-repositories.
	ErrImageRepositoryNotAllowed = errors.New("headscale image repository is not in --allowed-image-repositories")
	// ErrInvalidRepositoryPrefix means an allowlist entry is not a lowercase
	// image repository (or repository prefix ending in "/").
	ErrInvalidRepositoryPrefix = errors.New("invalid image repository prefix")

	repositoryPrefixPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*$`)
)

// ImageRepository returns the repository part of an image reference:
// everything before "@", minus a ":tag". A colon before the last "/" is a
// registry port (localhost:5000/headscale) and is kept.
func ImageRepository(image string) string {
	repo, _, _ := strings.Cut(image, "@")

	lastSlash := strings.LastIndex(repo, "/")
	if colon := strings.LastIndex(repo, ":"); colon > lastSlash {
		repo = repo[:colon]
	}

	return repo
}

// ValidateRepositoryPrefix accepts a lowercase repository
// (ghcr.io/org/headscale) or a repository prefix ending in "/"
// (ghcr.io/org/). It refuses digests and tags: the allowlist names where
// images come from, not which image runs.
//
// An entry must name a path below a registry (security review R-12): a
// bare host such as ghcr.io or localhost:5000 would admit every image the
// registry serves, which is rarely what was meant. Allowing a whole
// registry takes an explicit trailing "/" (ghcr.io/).
func ValidateRepositoryPrefix(prefix string) error {
	if !repositoryPrefixPattern.MatchString(prefix) {
		return fmt.Errorf("%w: %q", ErrInvalidRepositoryPrefix, prefix)
	}

	// Checked before the tag test: without a "/" a colon is a registry port
	// (localhost:5000), which ImageRepository would otherwise read as a tag.
	if !strings.Contains(prefix, "/") {
		return fmt.Errorf("%w: %q has no path component; name a repository (registry/path) "+
			"or write %q to allow the whole registry", ErrInvalidRepositoryPrefix, prefix, prefix+"/")
	}

	if ImageRepository(prefix) != prefix {
		return fmt.Errorf("%w: %q", ErrInvalidRepositoryPrefix, prefix)
	}

	return nil
}

// RepositoryAllowed reports whether image's repository matches an entry of
// allowed. An entry matches its own repository and, on a path boundary,
// the repositories below it: ghcr.io/org/headscale allows
// ghcr.io/org/headscale and ghcr.io/org/headscale/dev but not
// ghcr.io/org/headscale-evil; ghcr.io/org/ allows everything under
// ghcr.io/org.
func RepositoryAllowed(image string, allowed []string) bool {
	repo := ImageRepository(image)

	for _, prefix := range allowed {
		if prefix == "" {
			continue
		}

		if repo == prefix || strings.HasPrefix(repo, strings.TrimSuffix(prefix, "/")+"/") {
			return true
		}
	}

	return false
}
