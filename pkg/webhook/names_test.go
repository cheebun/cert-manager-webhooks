// SPDX-License-Identifier: MIT

package webhook

import "testing"

func TestRecordName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, fqdn, zone, want string
		wantErr                bool
	}{
		{name: "subdomain", fqdn: "_acme-challenge.a.example.com.", zone: "example.com.", want: "_acme-challenge.a"},
		{name: "single label", fqdn: "_acme-challenge.example.com.", zone: "example.com.", want: "_acme-challenge"},
		{name: "apex", fqdn: "example.com.", zone: "example.com.", want: "@"},
		{name: "apex mixed case", fqdn: "Example.COM.", zone: "example.com.", want: "@"},
		{name: "mixed case", fqdn: "_ACME-Challenge.A.Example.COM.", zone: "EXAMPLE.com.", want: "_acme-challenge.a"},
		{name: "fqdn without trailing dot", fqdn: "_acme-challenge.a.example.com", zone: "example.com.", want: "_acme-challenge.a"},
		{name: "zone without trailing dot", fqdn: "_acme-challenge.a.example.com.", zone: "example.com", want: "_acme-challenge.a"},
		{name: "neither has trailing dot", fqdn: "_acme-challenge.a.example.com", zone: "example.com", want: "_acme-challenge.a"},
		{name: "label boundary", fqdn: "a.badexample.com.", zone: "example.com.", wantErr: true},
		{name: "suffix without label", fqdn: "badexample.com.", zone: "example.com.", wantErr: true},
		{name: "not under zone", fqdn: "_acme-challenge.example.org.", zone: "example.com.", wantErr: true},
		{name: "zone longer than fqdn", fqdn: "example.com.", zone: "a.example.com.", wantErr: true},
		{name: "empty fqdn", fqdn: "", zone: "example.com.", wantErr: true},
		{name: "empty zone", fqdn: "a.example.com.", zone: "", wantErr: true},
		{name: "root dot fqdn", fqdn: ".", zone: "example.com.", wantErr: true},
		{name: "root dot zone", fqdn: "a.example.com.", zone: ".", wantErr: true},
		{name: "both empty", fqdn: "", zone: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := RecordName(tt.fqdn, tt.zone)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("RecordName(%q, %q) = %q, want error", tt.fqdn, tt.zone, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("RecordName(%q, %q) error: %v", tt.fqdn, tt.zone, err)
			}
			if got != tt.want {
				t.Errorf("RecordName(%q, %q) = %q, want %q", tt.fqdn, tt.zone, got, tt.want)
			}
		})
	}
}

func TestHostMatches(t *testing.T) {
	t.Parallel()
	const (
		fqdn = "_acme-challenge.a.example.com."
		zone = "example.com."
		apex = "example.com."
	)
	tests := []struct {
		name, host, fqdn, zone string
		want                   bool
	}{
		{name: "relative", host: "_acme-challenge.a", fqdn: fqdn, zone: zone, want: true},
		{name: "relative zone without dot", host: "_acme-challenge.a", fqdn: "_acme-challenge.a.example.com", zone: "example.com", want: true},
		{name: "relative different case", host: "_ACME-Challenge.A", fqdn: fqdn, zone: "Example.COM.", want: true},
		{name: "absolute with trailing dot", host: "_acme-challenge.a.example.com.", fqdn: fqdn, zone: zone, want: true},
		{name: "absolute without trailing dot", host: "_acme-challenge.a.example.com", fqdn: fqdn, zone: zone, want: true},
		{name: "absolute different case", host: "_Acme-Challenge.A.EXAMPLE.com.", fqdn: fqdn, zone: zone, want: true},
		{name: "apex at", host: "@", fqdn: apex, zone: zone, want: true},
		{name: "apex at mixed case zone", host: "@", fqdn: "EXAMPLE.com", zone: "example.COM.", want: true},
		{name: "apex absolute", host: "example.com.", fqdn: apex, zone: zone, want: true},
		{name: "empty host is not apex", host: "", fqdn: apex, zone: zone, want: false},
		{name: "at for non-apex fqdn", host: "@", fqdn: fqdn, zone: zone, want: false},
		{name: "sibling", host: "_acme-challenge.b", fqdn: fqdn, zone: zone, want: false},
		{name: "sibling absolute", host: "_acme-challenge.b.example.com.", fqdn: fqdn, zone: zone, want: false},
		{name: "child", host: "x._acme-challenge.a", fqdn: fqdn, zone: zone, want: false},
		{name: "child absolute", host: "x._acme-challenge.a.example.com.", fqdn: fqdn, zone: zone, want: false},
		{name: "parent", host: "a", fqdn: fqdn, zone: zone, want: false},
		{name: "parent absolute", host: "a.example.com.", fqdn: fqdn, zone: zone, want: false},
		{name: "relative with trailing dot is absolute", host: "_acme-challenge.a.", fqdn: fqdn, zone: zone, want: false},
		{name: "empty fqdn", host: "@", fqdn: "", zone: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := HostMatches(tt.host, tt.fqdn, tt.zone); got != tt.want {
				t.Errorf("HostMatches(%q, %q, %q) = %v, want %v", tt.host, tt.fqdn, tt.zone, got, tt.want)
			}
		})
	}
}

func TestNormalizeTXTValue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, in, want string
	}{
		{name: "plain", in: "abc", want: "abc"},
		{name: "quoted", in: `"abc"`, want: "abc"},
		{name: "whitespace", in: " abc \n", want: "abc"},
		{name: "all ascii whitespace", in: "\t\n\v\f\r abc \t\n\v\f\r", want: "abc"},
		{name: "whitespace around quotes", in: "  \"abc\"\n", want: "abc"},
		{name: "only one pair removed", in: `""abc""`, want: `"abc"`},
		{name: "inner whitespace kept", in: `" abc "`, want: " abc "},
		{name: "lone quote", in: `"`, want: `"`},
		{name: "leading quote only", in: `"abc`, want: `"abc`},
		{name: "trailing quote only", in: `abc"`, want: `abc"`},
		{name: "empty quotes", in: `""`, want: ""},
		{name: "empty", in: "", want: ""},
		{name: "whitespace only", in: " \n ", want: ""},
		{name: "non-ascii space kept", in: "\u00a0abc", want: "\u00a0abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := NormalizeTXTValue(tt.in); got != tt.want {
				t.Errorf("NormalizeTXTValue(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
