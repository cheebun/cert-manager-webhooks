// SPDX-License-Identifier: MIT

package spaceship

import (
	"encoding/json"
	"errors"
	"fmt"

	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// config is an Issuer's solver config. Field names are part of the compatibility
// contract; unknown fields are accepted so existing Issuers keep working.
type config struct {
	APIKeyRef    cmmeta.SecretKeySelector `json:"apiKeyRef"`
	APISecretRef cmmeta.SecretKeySelector `json:"apiSecretRef"`
}

// loadConfig decodes raw and checks that both Secret refs name a Secret and a key.
func loadConfig(raw *extapi.JSON) (config, error) {
	var cfg config
	if raw == nil || len(raw.Raw) == 0 {
		return cfg, errors.New("spaceship: solver config is missing; set apiKeyRef and apiSecretRef")
	}
	if err := json.Unmarshal(raw.Raw, &cfg); err != nil {
		return cfg, fmt.Errorf("spaceship: decode solver config: %w", err)
	}
	for _, r := range []struct {
		field string
		ref   cmmeta.SecretKeySelector
	}{{"apiKeyRef", cfg.APIKeyRef}, {"apiSecretRef", cfg.APISecretRef}} {
		if r.ref.Name == "" || r.ref.Key == "" {
			return cfg, fmt.Errorf("spaceship: solver config: %s.name and %s.key must be set", r.field, r.field)
		}
	}
	return cfg, nil
}
