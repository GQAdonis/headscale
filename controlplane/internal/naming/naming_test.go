package naming

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr error
	}{
		{name: "simple", input: "alpha"},
		{name: "hyphenated", input: "team-a"},
		{name: "digits", input: "a1"},
		{name: "single char", input: "a"},
		{name: "40 chars accepted", input: strings.Repeat("a", 40)},
		{name: "41 chars rejected", input: strings.Repeat("a", 41), wantErr: ErrNameTooLong},
		{name: "empty", input: "", wantErr: ErrNameEmpty},
		{name: "uppercase", input: "Alpha", wantErr: ErrNameFormat},
		{name: "underscore", input: "a_b", wantErr: ErrNameFormat},
		{name: "dot", input: "a.b", wantErr: ErrNameFormat},
		{name: "leading hyphen", input: "-a", wantErr: ErrNameFormat},
		{name: "trailing hyphen", input: "a-", wantErr: ErrNameFormat},
		{name: "reserved derp", input: "derp", wantErr: ErrNameReserved},
		{name: "reserved api", input: "api", wantErr: ErrNameReserved},
		{name: "reserved ts", input: "ts", wantErr: ErrNameReserved},
		{name: "reserved www", input: "www", wantErr: ErrNameReserved},
		{name: "reserved auth", input: "auth", wantErr: ErrNameReserved},
		{name: "reserved admin", input: "admin", wantErr: ErrNameReserved},
		{name: "reserved controlplane", input: "controlplane", wantErr: ErrNameReserved},
		{name: "reserved prefix is fine", input: "derp2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.input)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("Validate(%q) = %v, want nil", tt.input, err)
				}

				return
			}

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Validate(%q) = %v, want %v", tt.input, err, tt.wantErr)
			}
		})
	}
}

func TestDerive(t *testing.T) {
	tests := []struct {
		name string
		want Identifiers
	}{
		{
			name: "alpha",
			want: Identifiers{
				Namespace:          "tenant-alpha",
				DatabaseName:       "hs_alpha",
				Hostname:           "alpha.know-me.tools",
				MagicDNSBaseDomain: "alpha.ts.know-me.tools",
			},
		},
		{
			name: "team-a",
			want: Identifiers{
				Namespace:          "tenant-team-a",
				DatabaseName:       "hs_team_a",
				Hostname:           "team-a.know-me.tools",
				MagicDNSBaseDomain: "team-a.ts.know-me.tools",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Derive(tt.name); got != tt.want {
				t.Fatalf("Derive(%q) = %+v, want %+v", tt.name, got, tt.want)
			}
		})
	}
}

func TestDeriveLengthsFitLimits(t *testing.T) {
	ids := Derive(strings.Repeat("a", MaxNameLength))
	if len(ids.Namespace) > 63 {
		t.Errorf("namespace %d chars exceeds 63", len(ids.Namespace))
	}

	if len(ids.DatabaseName) > 63 {
		t.Errorf("database name %d chars exceeds 63", len(ids.DatabaseName))
	}
}

func TestDeriveForBaseDomain(t *testing.T) {
	ids := DeriveFor("alpha", "example.org")
	require.Equal(t, "alpha.example.org", ids.Hostname)
	require.Equal(t, "alpha.ts.example.org", ids.MagicDNSBaseDomain)
	require.Equal(t, Derive("alpha").Namespace, ids.Namespace)
	require.Equal(t, DeriveFor("alpha", BaseDomain), Derive("alpha"))
}

func TestValidateBaseDomain(t *testing.T) {
	tests := []struct {
		name    string
		domain  string
		wantErr bool
	}{
		{name: "default", domain: BaseDomain},
		{name: "three labels", domain: "corp.example.org"},
		{name: "empty", domain: "", wantErr: true},
		{name: "single label", domain: "localhost", wantErr: true},
		{name: "uppercase", domain: "Know-Me.tools", wantErr: true},
		{name: "trailing dot", domain: "know-me.tools.", wantErr: true},
		{name: "scheme", domain: "https://know-me.tools", wantErr: true},
		{name: "too long", domain: strings.Repeat("a.", 110) + "tools", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateBaseDomain(tt.domain)
			if tt.wantErr {
				require.ErrorIs(t, err, ErrBaseDomain)

				return
			}

			require.NoError(t, err)
		})
	}
}
