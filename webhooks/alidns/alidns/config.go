// SPDX-License-Identifier: MIT

package alidns

import (
	"encoding/json"
	"fmt"
	"regexp"

	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// Config is the solver config. Field names are kept from v1 and unknown fields are
// accepted, so existing Issuers keep working.
type Config struct {
	// Region selects the endpoint alidns.<region>.aliyuncs.com; empty means dns.aliyuncs.com.
	Region string `json:"region"`
	// AccessKeyIdRef points at the AccessKey ID.
	AccessKeyIdRef cmmeta.SecretKeySelector `json:"accessKeyIdRef"` //nolint:revive // v1 field name
	// AccessKeySecretRef points at the AccessKey secret.
	AccessKeySecretRef cmmeta.SecretKeySelector `json:"accessKeySecretRef"`
	// SecretAccessKeyRef is v1's alias for AccessKeySecretRef, used when that has no name.
	SecretAccessKeyRef cmmeta.SecretKeySelector `json:"secretAccessKeyRef"`
}

// regionID guards the endpoint host built from Region.
var regionID = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// loadConfig decodes and validates the solver config.
func loadConfig(raw *extapi.JSON) (Config, error) {
	var cfg Config
	if raw != nil {
		if err := json.Unmarshal(raw.Raw, &cfg); err != nil {
			return Config{}, fmt.Errorf("alidns: decode solver config: %w", err)
		}
	}
	if cfg.AccessKeySecretRef.Name == "" {
		cfg.AccessKeySecretRef = cfg.SecretAccessKeyRef
	}
	if err := checkRef("accessKeyIdRef", cfg.AccessKeyIdRef); err != nil {
		return Config{}, err
	}
	if err := checkRef("accessKeySecretRef", cfg.AccessKeySecretRef); err != nil {
		return Config{}, err
	}
	if cfg.Region != "" && !regionID.MatchString(cfg.Region) {
		return Config{}, fmt.Errorf("alidns: solver config: region %q is not a region ID", cfg.Region)
	}
	return cfg, nil
}

func checkRef(field string, ref cmmeta.SecretKeySelector) error {
	if ref.Name == "" || ref.Key == "" {
		return fmt.Errorf("alidns: solver config: %s needs a name and a key", field)
	}
	return nil
}

// endpointFor returns the API host for region, as v1 did.
func endpointFor(region string) string {
	if region == "" {
		return "dns.aliyuncs.com"
	}
	return "alidns." + region + ".aliyuncs.com"
}
