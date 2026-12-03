// SPDX-License-Identifier: MIT

package volcengine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

const (
	defaultRegion = "cn-beijing"
	defaultHost   = "open.volcengineapi.com"
	defaultTTL    = 600
	maxTTL        = 86400
)

// Config is the solver's config block in an Issuer or ClusterIssuer.
type Config struct {
	AccessKeyIDRef     cmmeta.SecretKeySelector `json:"accessKeyIdRef"`
	SecretAccessKeyRef cmmeta.SecretKeySelector `json:"secretAccessKeyRef"`
	Region             string                   `json:"region"`
	Host               string                   `json:"host"`
	TTL                int                      `json:"ttl"`
}

// loadConfig decodes and validates the solver config. Absent optional fields get their
// defaults; fields present with an invalid value, including empty or zero, are errors.
func loadConfig(raw *apiextensionsv1.JSON) (Config, error) {
	if raw == nil || len(raw.Raw) == 0 {
		return Config{}, errors.New("volcengine: config is missing")
	}
	cfg := Config{Region: defaultRegion, Host: defaultHost, TTL: defaultTTL}
	dec := json.NewDecoder(bytes.NewReader(raw.Raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("volcengine: decode config: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("volcengine: decode config: trailing data after the JSON object")
	}
	for field, ref := range map[string]cmmeta.SecretKeySelector{
		"accessKeyIdRef": cfg.AccessKeyIDRef, "secretAccessKeyRef": cfg.SecretAccessKeyRef,
	} {
		if ref.Name == "" || ref.Key == "" {
			return Config{}, fmt.Errorf("volcengine: config %s needs both name and key", field)
		}
	}
	if cfg.Region == "" {
		return Config{}, errors.New("volcengine: config region must not be empty")
	}
	if !isBareHostname(cfg.Host) {
		return Config{}, fmt.Errorf("volcengine: config host %q must be a bare hostname, without scheme, path or port", cfg.Host)
	}
	if cfg.TTL < 1 || cfg.TTL > maxTTL {
		return Config{}, fmt.Errorf("volcengine: config ttl %d must be between 1 and %d", cfg.TTL, maxTTL)
	}
	return cfg, nil
}

// isBareHostname accepts letters, digits, '-' and '.', so a scheme, path, port,
// userinfo or IPv6 literal is rejected.
func isBareHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	return strings.Trim(h, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-.") == ""
}
