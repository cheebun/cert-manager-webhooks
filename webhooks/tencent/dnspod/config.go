// SPDX-License-Identifier: MIT

package dnspod

import (
	"encoding/json"
	"fmt"

	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

const (
	defaultTTL        = 600
	defaultRecordLine = "默认"
)

// Config is the solver config. Field names and defaults match earlier releases and
// imroc/cert-manager-webhook-dnspod; unknown fields are ignored so running Issuers keep
// working.
type Config struct {
	TTL          int                      `json:"ttl"`
	RecordLine   string                   `json:"recordLine"`
	SecretIDRef  cmmeta.SecretKeySelector `json:"secretIdRef"`
	SecretKeyRef cmmeta.SecretKeySelector `json:"secretKeyRef"`
}

// loadConfig decodes and validates the solver config, applying the defaults.
func loadConfig(raw *extapi.JSON) (Config, error) {
	cfg := Config{TTL: defaultTTL}
	if raw != nil {
		if err := json.Unmarshal(raw.Raw, &cfg); err != nil {
			return Config{}, fmt.Errorf("decoding solver config: %w", err)
		}
	}
	if cfg.RecordLine == "" {
		cfg.RecordLine = defaultRecordLine
	}
	if cfg.TTL < 1 {
		return Config{}, fmt.Errorf("solver config: ttl must be positive, got %d", cfg.TTL)
	}
	if err := requireRef("secretIdRef", cfg.SecretIDRef); err != nil {
		return Config{}, err
	}
	if err := requireRef("secretKeyRef", cfg.SecretKeyRef); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func requireRef(field string, ref cmmeta.SecretKeySelector) error {
	if ref.Name == "" || ref.Key == "" {
		return fmt.Errorf("solver config: %s.name and %s.key are required", field, field)
	}
	return nil
}
