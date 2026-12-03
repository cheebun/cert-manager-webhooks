// SPDX-License-Identifier: MIT

package alidns

import (
	"testing"

	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func ref(name, key string) cmmeta.SecretKeySelector {
	return cmmeta.SecretKeySelector{LocalObjectReference: cmmeta.LocalObjectReference{Name: name}, Key: key}
}

// TestLoadConfig_Compat decodes the config shapes documented for v1 and expects the
// values v1 produced. It re-covers old TestConfig_Validate "happy" and "compatible".
func TestLoadConfig_Compat(t *testing.T) {
	t.Parallel()
	id, secret := ref("alidns-secret", "access-key-id"), ref("alidns-secret", "access-key-secret")
	for _, tc := range []struct {
		name, raw string
		want      Config
	}{
		{
			name: "accessKeySecretRef",
			raw: `{"region":"cn-hangzhou","accessKeyIdRef":{"name":"alidns-secret","key":"access-key-id"},` +
				`"accessKeySecretRef":{"name":"alidns-secret","key":"access-key-secret"}}`,
			want: Config{Region: "cn-hangzhou", AccessKeyIdRef: id, AccessKeySecretRef: secret},
		},
		{
			name: "secretAccessKeyRef alias",
			raw: `{"accessKeyIdRef":{"name":"alidns-secret","key":"access-key-id"},` +
				`"secretAccessKeyRef":{"name":"alidns-secret","key":"access-key-secret"}}`,
			want: Config{AccessKeyIdRef: id, AccessKeySecretRef: secret, SecretAccessKeyRef: secret},
		},
		{
			name: "accessKeySecretRef wins over alias",
			raw: `{"accessKeyIdRef":{"name":"alidns-secret","key":"access-key-id"},` +
				`"accessKeySecretRef":{"name":"alidns-secret","key":"access-key-secret"},` +
				`"secretAccessKeyRef":{"name":"other","key":"k"}}`,
			want: Config{AccessKeyIdRef: id, AccessKeySecretRef: secret, SecretAccessKeyRef: ref("other", "k")},
		},
		{
			name: "unknown fields accepted",
			raw: `{"accessKeyIdRef":{"name":"alidns-secret","key":"access-key-id"},` +
				`"accessKeySecretRef":{"name":"alidns-secret","key":"access-key-secret"},"ttl":600}`,
			want: Config{AccessKeyIdRef: id, AccessKeySecretRef: secret},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := loadConfig(&extapi.JSON{Raw: []byte(tc.raw)})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestLoadConfig_Invalid re-covers old "empty json", "no accessKeyId" and
// "no accessKeySecret", and adds the field name to each error.
func TestLoadConfig_Invalid(t *testing.T) {
	t.Parallel()
	const id = `"accessKeyIdRef":{"name":"s","key":"id"}`
	const sec = `"accessKeySecretRef":{"name":"s","key":"secret"}`
	for _, tc := range []struct {
		name    string
		raw     string // "" means nil config
		wantErr string
	}{
		{"nil config", "", "accessKeyIdRef"},
		{"empty json", `{}`, "accessKeyIdRef"},
		{"not json", `{`, "config"},
		{"no accessKeyIdRef", `{` + sec + `}`, "accessKeyIdRef"},
		{"no accessKeySecretRef", `{` + id + `}`, "accessKeySecretRef"},
		{"id ref without key", `{"accessKeyIdRef":{"name":"s"},` + sec + `}`, "accessKeyIdRef"},
		{"secret ref without name", `{` + id + `,"accessKeySecretRef":{"key":"k"}}`, "accessKeySecretRef"},
		{"alias without key", `{` + id + `,"secretAccessKeyRef":{"name":"s"}}`, "accessKeySecretRef"},
		{"region with dot", `{` + id + `,` + sec + `,"region":"evil.com/x"}`, "region"},
		{"region with port", `{` + id + `,` + sec + `,"region":"cn:8080"}`, "region"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var raw *extapi.JSON
			if tc.raw != "" {
				raw = &extapi.JSON{Raw: []byte(tc.raw)}
			}
			_, err := loadConfig(raw)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// TestEndpointFor keeps v1's endpoint selection.
func TestEndpointFor(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "dns.aliyuncs.com", endpointFor(""))
	assert.Equal(t, "alidns.cn-hangzhou.aliyuncs.com", endpointFor("cn-hangzhou"))
}
