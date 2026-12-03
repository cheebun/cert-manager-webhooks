// SPDX-License-Identifier: MIT

package spaceship

import (
	"testing"

	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// TestLoadConfig_DocumentedShape decodes the config documented in the chart's
// values.yaml, plus a field this version does not know, which must stay accepted.
func TestLoadConfig_DocumentedShape(t *testing.T) {
	t.Parallel()
	raw := `{"apiKeyRef":{"name":"spaceship-credentials","key":"api-key"},` +
		`"apiSecretRef":{"name":"spaceship-credentials","key":"api-secret"},"futureField":1}`

	got, err := loadConfig(&extapi.JSON{Raw: []byte(raw)})
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}

	want := config{
		APIKeyRef:    cmmeta.SecretKeySelector{LocalObjectReference: cmmeta.LocalObjectReference{Name: "spaceship-credentials"}, Key: "api-key"},
		APISecretRef: cmmeta.SecretKeySelector{LocalObjectReference: cmmeta.LocalObjectReference{Name: "spaceship-credentials"}, Key: "api-secret"},
	}
	if got != want {
		t.Errorf("config = %+v, want %+v", got, want)
	}
}

func TestLoadConfig_InvalidJSON(t *testing.T) {
	t.Parallel()
	if _, err := loadConfig(&extapi.JSON{Raw: []byte(`{"apiKeyRef":`)}); err == nil {
		t.Error("loadConfig of truncated JSON = nil error, want error")
	}
}
