package workload

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var testDigest = "@sha256:" + strings.Repeat("b", 64)

func TestImageRepository(t *testing.T) {
	tests := []struct {
		image    string
		expected string
	}{
		{image: testImage, expected: "localhost/headscale-dev"},
		{image: "ghcr.io/org/headscale:v0.30.0" + testDigest, expected: "ghcr.io/org/headscale"},
		{image: "registry.local:5000/headscale" + testDigest, expected: "registry.local:5000/headscale"},
		{image: "registry.local:5000/headscale:dev" + testDigest, expected: "registry.local:5000/headscale"},
		{image: "headscale", expected: "headscale"},
	}

	for _, tt := range tests {
		t.Run(tt.image, func(t *testing.T) {
			require.Equal(t, tt.expected, ImageRepository(tt.image))
		})
	}
}

func TestValidateRepositoryPrefix(t *testing.T) {
	for _, ok := range []string{"ghcr.io/org/headscale", "ghcr.io/org/", "localhost:5000/headscale", "localhost/headscale-dev"} {
		require.NoError(t, ValidateRepositoryPrefix(ok), ok)
	}

	for _, bad := range []string{"", "Ghcr.io/org", "ghcr.io/org/headscale:v1", "ghcr.io/org/headscale" + testDigest, " ghcr.io/org", "/abs"} {
		require.ErrorIs(t, ValidateRepositoryPrefix(bad), ErrInvalidRepositoryPrefix, bad)
	}
}

// Security review R-12: an entry without a path component would admit a
// whole registry, so it is refused unless the trailing "/" says so.
func TestValidateRepositoryPrefixRequiresPathOrExplicitRegistry(t *testing.T) {
	for _, hostOnly := range []string{"ghcr.io", "localhost:5000", "localhost", "headscale"} {
		err := ValidateRepositoryPrefix(hostOnly)
		require.ErrorIs(t, err, ErrInvalidRepositoryPrefix, hostOnly)
		require.ErrorContains(t, err, hostOnly+"/", "the error names the explicit opt-in")
	}

	for _, wholeRegistry := range []string{"ghcr.io/", "localhost:5000/"} {
		require.NoError(t, ValidateRepositoryPrefix(wholeRegistry), wholeRegistry)
	}

	require.True(t, RepositoryAllowed("ghcr.io/anyone/anything"+testDigest, []string{"ghcr.io/"}),
		"the explicit opt-in admits the registry")
}

// Threat model L14: an override is accepted only from an allowlisted
// repository, matched on a path boundary.
func TestRepositoryAllowed(t *testing.T) {
	tests := []struct {
		name     string
		image    string
		allowed  []string
		expected bool
	}{
		{name: "exact repository", image: "ghcr.io/org/headscale" + testDigest, allowed: []string{"ghcr.io/org/headscale"}, expected: true},
		{name: "tag ignored", image: "ghcr.io/org/headscale:v1" + testDigest, allowed: []string{"ghcr.io/org/headscale"}, expected: true},
		{name: "sub repository", image: "ghcr.io/org/headscale/dev" + testDigest, allowed: []string{"ghcr.io/org/headscale"}, expected: true},
		{name: "prefix with slash", image: "ghcr.io/org/other" + testDigest, allowed: []string{"ghcr.io/org/"}, expected: true},
		{name: "sibling with shared prefix refused", image: "ghcr.io/org/headscale-evil" + testDigest, allowed: []string{"ghcr.io/org/headscale"}, expected: false},
		{name: "other registry refused", image: "evil.example/headscale" + testDigest, allowed: []string{"ghcr.io/org/headscale"}, expected: false},
		{name: "second entry", image: "localhost/headscale-dev" + testDigest, allowed: []string{"ghcr.io/org/", "localhost/headscale-dev"}, expected: true},
		{name: "empty list refuses", image: "ghcr.io/org/headscale" + testDigest, allowed: nil, expected: false},
		{name: "empty entry ignored", image: "evil.example/x" + testDigest, allowed: []string{""}, expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, RepositoryAllowed(tt.image, tt.allowed))
		})
	}
}

// Changing the image changes the Deployment spec (and so its spec hash),
// which rolls the pod under Recreate.
func TestImageChangeChangesDeploymentSpec(t *testing.T) {
	p := alphaParams(t)
	before := Deployment(p)

	p.Image = "localhost/headscale-dev" + testDigest
	after := Deployment(p)

	require.Equal(t, p.Image, after.Spec.Template.Spec.Containers[0].Image)
	require.NotEqual(t, before.Spec, after.Spec)
	require.Equal(t, before.Spec.Strategy, after.Spec.Strategy)
}
