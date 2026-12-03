// SPDX-License-Identifier: MIT

package namesilo

import (
	"encoding/json"
	"errors"
	"fmt"

	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// Config is the solver config in the Issuer. Field names are part of the compatibility
// contract; unknown fields are ignored.
type Config struct {
	APIKey cmmeta.SecretKeySelector `json:"apiKey"`
}

// loadConfig decodes and validates the solver config.
func loadConfig(raw *extapi.JSON) (Config, error) {
	var cfg Config
	if raw == nil {
		return cfg, errors.New("namesilo: solver config is missing; apiKey is required")
	}
	if err := json.Unmarshal(raw.Raw, &cfg); err != nil {
		return cfg, fmt.Errorf("namesilo: decode solver config: %w", err)
	}
	if cfg.APIKey.Name == "" {
		return cfg, errors.New("namesilo: apiKey.name must not be empty")
	}
	if cfg.APIKey.Key == "" {
		return cfg, errors.New("namesilo: apiKey.key must not be empty")
	}
	return cfg, nil
}
