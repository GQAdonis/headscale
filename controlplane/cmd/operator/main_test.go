package main

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
)

func TestParseSecretRef(t *testing.T) {
	tests := []struct {
		name     string
		ref      string
		expected types.NamespacedName
		wantErr  bool
	}{
		{name: "bare name uses operator namespace", ref: "postgres-admin", expected: types.NamespacedName{Namespace: "controlplane-system", Name: "postgres-admin"}},
		{name: "namespaced", ref: "db/admin", expected: types.NamespacedName{Namespace: "db", Name: "admin"}},
		{name: "empty", ref: "", wantErr: true},
		{name: "empty name", ref: "db/", wantErr: true},
		{name: "inline credentials are not a reference", ref: "postgres://user:pass@host/db", wantErr: true},
		{name: "uppercase", ref: "Admin", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSecretRef(tt.ref, "controlplane-system")
			if tt.wantErr {
				require.Error(t, err)

				if tt.ref != "" {
					require.NotContains(t, err.Error(), tt.ref, "the flag value must not be echoed")
				}

				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.expected, got)
		})
	}
}
