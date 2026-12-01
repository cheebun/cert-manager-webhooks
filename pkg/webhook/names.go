// SPDX-License-Identifier: MIT

package webhook

import (
	"errors"
	"fmt"
	"strings"
)

// canonical lowercases a DNS name and drops one trailing dot.
func canonical(name string) string {
	return strings.ToLower(strings.TrimSuffix(name, "."))
}

// RecordName returns the part of fqdn left of zone, lowercased, for example
// ("_acme-challenge.a.example.com.", "example.com.") returns "_acme-challenge.a".
// It returns "@" when fqdn equals zone. Comparison is case-insensitive and a trailing
// dot on either argument is ignored. It returns an error if either argument is empty
// or fqdn is not zone or a subdomain of it on a label boundary.
func RecordName(fqdn, zone string) (string, error) {
	f, z := canonical(fqdn), canonical(zone)
	if f == "" || z == "" {
		return "", errors.New("record name: fqdn and zone must not be empty")
	}
	if f == z {
		return "@", nil
	}
	host, ok := strings.CutSuffix(f, "."+z)
	if !ok || host == "" {
		return "", fmt.Errorf("record name: %q is not under zone %q", fqdn, zone)
	}
	return host, nil
}

// HostMatches reports whether host, as a provider reports it, names the same record as
// fqdn in zone. host may be a name relative to zone, "@" for the apex, or an absolute
// name with or without a trailing dot. An empty host never matches. Comparison is
// case-insensitive and trailing dots on fqdn and zone are ignored.
func HostMatches(host, fqdn, zone string) bool {
	f, z, h := canonical(fqdn), canonical(zone), strings.ToLower(host)
	if f == "" || h == "" {
		return false
	}
	if h == "@" {
		return f == z
	}
	if abs, ok := strings.CutSuffix(h, "."); ok {
		return abs == f
	}
	return h == f || h+"."+z == f
}

// NormalizeTXTValue trims surrounding ASCII whitespace from v, then removes one pair of
// surrounding double quotes. Multi-string TXT values are not handled.
func NormalizeTXTValue(v string) string {
	v = strings.Trim(v, " \t\n\v\f\r")
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}
