// SPDX-License-Identifier: MIT

package volcengine

import (
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

const refs = `"accessKeyIdRef":{"name":"volc","key":"ak"},"secretAccessKeyRef":{"name":"volc","key":"sk"}`

func TestLoadConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		raw     string // "" means a nil config
		want    Config
		wantErr string
	}{
		{name: "defaults", raw: `{` + refs + `}`, want: Config{Region: "cn-beijing", Host: "open.volcengineapi.com", TTL: 600}},
		{name: "all set", raw: `{` + refs + `,"region":"cn-shanghai","host":"dns.volcengineapi.com","ttl":3600}`,
			want: Config{Region: "cn-shanghai", Host: "dns.volcengineapi.com", TTL: 3600}},
		{name: "ttl min", raw: `{` + refs + `,"ttl":1}`, want: Config{Region: "cn-beijing", Host: "open.volcengineapi.com", TTL: 1}},
		{name: "ttl max", raw: `{` + refs + `,"ttl":86400}`, want: Config{Region: "cn-beijing", Host: "open.volcengineapi.com", TTL: 86400}},
		{name: "nil config", raw: "", wantErr: "config"},
		{name: "not json", raw: `{`, wantErr: "config"},
		{name: "unknown field", raw: `{` + refs + `,"accessKeyRef":{}}`, wantErr: "accessKeyRef"},
		{name: "unknown nested field", raw: `{"accessKeyIdRef":{"name":"volc","key":"ak","nmae":"x"},"secretAccessKeyRef":{"name":"volc","key":"sk"}}`, wantErr: "nmae"},
		{name: "missing access key ref", raw: `{"secretAccessKeyRef":{"name":"volc","key":"sk"}}`, wantErr: "accessKeyIdRef"},
		{name: "missing secret key ref", raw: `{"accessKeyIdRef":{"name":"volc","key":"ak"}}`, wantErr: "secretAccessKeyRef"},
		{name: "ref without key", raw: `{"accessKeyIdRef":{"name":"volc"},"secretAccessKeyRef":{"name":"volc","key":"sk"}}`, wantErr: "accessKeyIdRef"},
		{name: "ref without name", raw: `{"accessKeyIdRef":{"name":"volc","key":"ak"},"secretAccessKeyRef":{"key":"sk"}}`, wantErr: "secretAccessKeyRef"},
		{name: "ttl zero", raw: `{` + refs + `,"ttl":0}`, wantErr: "ttl"},
		{name: "ttl negative", raw: `{` + refs + `,"ttl":-1}`, wantErr: "ttl"},
		{name: "ttl too big", raw: `{` + refs + `,"ttl":86401}`, wantErr: "ttl"},
		{name: "empty region", raw: `{` + refs + `,"region":""}`, wantErr: "region"},
		{name: "empty host", raw: `{` + refs + `,"host":""}`, wantErr: "host"},
		{name: "host with scheme", raw: `{` + refs + `,"host":"https://open.volcengineapi.com"}`, wantErr: "host"},
		{name: "host with path", raw: `{` + refs + `,"host":"open.volcengineapi.com/dns"}`, wantErr: "host"},
		{name: "host with port", raw: `{` + refs + `,"host":"open.volcengineapi.com:443"}`, wantErr: "host"},
		{name: "host with userinfo", raw: `{` + refs + `,"host":"u@open.volcengineapi.com"}`, wantErr: "host"},
		{name: "trailing data", raw: `{` + refs + `}{}`, wantErr: "config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var raw *apiextensionsv1.JSON
			if tt.raw != "" {
				raw = &apiextensionsv1.JSON{Raw: []byte(tt.raw)}
			}
			got, err := loadConfig(raw)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("loadConfig(%s) err = %v, want it to mention %q", tt.raw, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadConfig(%s) error: %v", tt.raw, err)
			}
			tt.want.AccessKeyIDRef.Name, tt.want.AccessKeyIDRef.Key = "volc", "ak"
			tt.want.SecretAccessKeyRef.Name, tt.want.SecretAccessKeyRef.Key = "volc", "sk"
			if got != tt.want {
				t.Errorf("loadConfig(%s) = %+v, want %+v", tt.raw, got, tt.want)
			}
		})
	}
}
