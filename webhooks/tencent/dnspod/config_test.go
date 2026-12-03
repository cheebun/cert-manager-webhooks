// SPDX-License-Identifier: MIT

package dnspod

import (
	"strings"
	"testing"

	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func loadJSON(t *testing.T, raw string) (Config, error) {
	t.Helper()
	return loadConfig(&extapi.JSON{Raw: []byte(raw)})
}

func assertConfig(t *testing.T, got Config, line string, ttl int) {
	t.Helper()
	if got.SecretIDRef.Name != "dnspod-secret" || got.SecretIDRef.Key != "secretId" ||
		got.SecretKeyRef.Name != "dnspod-secret" || got.SecretKeyRef.Key != "secretKey" {
		t.Fatalf("refs = %+v / %+v", got.SecretIDRef, got.SecretKeyRef)
	}
	if got.RecordLine != line || got.TTL != ttl {
		t.Fatalf("recordLine %q ttl %d, want %q %d", got.RecordLine, got.TTL, line, ttl)
	}
}

// TestConfig_TodaysJSON decodes the config this provider documents today.
func TestConfig_TodaysJSON(t *testing.T) {
	t.Parallel()
	cfg, err := loadJSON(t, `{"secretIdRef":{"name":"dnspod-secret","key":"secretId"},`+
		`"secretKeyRef":{"name":"dnspod-secret","key":"secretKey"},"recordLine":"电信","ttl":120}`)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	assertConfig(t, cfg, "电信", 120)
}

// TestConfig_Defaults: recordLine defaults to 默认 and ttl to 600, as before.
func TestConfig_Defaults(t *testing.T) {
	t.Parallel()
	cfg, err := loadJSON(t, testConfig)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	assertConfig(t, cfg, "默认", 600)
}

// TestConfig_ImrocDropIn decodes imroc/cert-manager-webhook-dnspod's issuer config,
// which sets recordLine to "" (the old code then used 默认).
func TestConfig_ImrocDropIn(t *testing.T) {
	t.Parallel()
	cfg, err := loadJSON(t, `{"secretIdRef":{"key":"secretId","name":"dnspod-secret"},`+
		`"secretKeyRef":{"key":"secretKey","name":"dnspod-secret"},"ttl":600,"recordLine":""}`)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	assertConfig(t, cfg, "默认", 600)
}

func TestConfig_UnknownFieldsAccepted(t *testing.T) {
	t.Parallel()
	cfg, err := loadJSON(t, `{"secretIdRef":{"name":"dnspod-secret","key":"secretId","extra":1},`+
		`"secretKeyRef":{"name":"dnspod-secret","key":"secretKey"},"region":"ap-guangzhou","future":{"x":true}}`)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	assertConfig(t, cfg, "默认", 600)
}

func TestConfig_Invalid(t *testing.T) {
	t.Parallel()
	const keyRef = `"secretKeyRef":{"name":"dnspod-secret","key":"secretKey"}`
	const idRef = `"secretIdRef":{"name":"dnspod-secret","key":"secretId"}`
	cases := []struct{ name, raw, want string }{
		{"empty", `{}`, "secretIdRef"},
		{"no secretIdRef", `{` + keyRef + `}`, "secretIdRef"},
		{"secretIdRef without name", `{"secretIdRef":{"key":"secretId"},` + keyRef + `}`, "secretIdRef"},
		{"secretIdRef without key", `{"secretIdRef":{"name":"s"},` + keyRef + `}`, "secretIdRef"},
		{"no secretKeyRef", `{` + idRef + `}`, "secretKeyRef"},
		{"secretKeyRef without key", `{` + idRef + `,"secretKeyRef":{"name":"s"}}`, "secretKeyRef"},
		{"ttl zero", `{` + idRef + `,` + keyRef + `,"ttl":0}`, "ttl"},
		{"ttl negative", `{` + idRef + `,` + keyRef + `,"ttl":-1}`, "ttl"},
		{"ttl string", `{` + idRef + `,` + keyRef + `,"ttl":"600"}`, "decod"},
		{"not json", `{`, "decod"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := loadJSON(t, c.raw)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("loadConfig(%s) error = %v, want it to mention %q", c.raw, err, c.want)
			}
		})
	}
	if _, err := loadConfig(nil); err == nil || !strings.Contains(err.Error(), "secretIdRef") {
		t.Fatalf("loadConfig(nil) error = %v, want it to mention secretIdRef", err)
	}
}
