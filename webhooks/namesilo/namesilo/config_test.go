// SPDX-License-Identifier: MIT

package namesilo

import (
	"os"
	"strings"
	"testing"

	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// TestLoadConfig_TodayJSON decodes the documented config (testdata/namesilo/config.json),
// plus an unknown field, which must stay accepted.
func TestLoadConfig_TodayJSON(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../testdata/namesilo/config.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{string(raw), `{"apiKey":{"name":"namesilo-api-key","key":"namesilo-api-key"},"ttl":600}`} {
		cfg, err := loadConfig(&extapi.JSON{Raw: []byte(in)})
		if err != nil {
			t.Fatalf("loadConfig(%s): %v", in, err)
		}
		if cfg.APIKey.Name != "namesilo-api-key" || cfg.APIKey.Key != "namesilo-api-key" {
			t.Errorf("loadConfig(%s) = %+v", in, cfg)
		}
	}
}

// TestLoadConfig_Invalid covers the old nil, empty-object and invalid-JSON tests. Missing
// refs now fail at load and name the field (the old code accepted nil and {}).
func TestLoadConfig_Invalid(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		cfg  *extapi.JSON
		want string
	}{
		{"nil", nil, "apiKey"},
		{"empty object", &extapi.JSON{Raw: []byte(`{}`)}, "apiKey.name"},
		{"missing key", &extapi.JSON{Raw: []byte(`{"apiKey":{"name":"s"}}`)}, "apiKey.key"},
		{"missing name", &extapi.JSON{Raw: []byte(`{"apiKey":{"key":"k"}}`)}, "apiKey.name"},
		{"invalid JSON", &extapi.JSON{Raw: []byte(`not-json`)}, "decode"},
	} {
		_, err := loadConfig(tc.cfg)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: loadConfig error = %v, want it to mention %q", tc.name, err, tc.want)
		}
	}
}
