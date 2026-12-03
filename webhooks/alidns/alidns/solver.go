// SPDX-License-Identifier: MIT

package alidns

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	acme "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const (
	// budget bounds one Present or CleanUp, below kube-apiserver's request timeout.
	budget = 45 * time.Second
	// ttl is the record TTL; v1 sent none, and 600 is the API's default.
	ttl = 600
)

// Solver implements the cert-manager DNS01 webhook solver for Alibaba Cloud DNS.
type Solver struct {
	kube     kubernetes.Interface
	log      *slog.Logger
	logLevel *slog.LevelVar

	endpoint string // "" means endpointFor(config region); tests set an httptest host
	protocol string
	budget   time.Duration
}

// NewSolver returns a Solver ready for cmd.RunWebhookServer.
func NewSolver() *Solver {
	log, level := newLogger()
	return &Solver{log: log, logLevel: level, protocol: "https", budget: budget}
}

// SetLogLevel sets the log level: debug, info, warn or error.
func (s *Solver) SetLogLevel(level string) error {
	if err := s.logLevel.UnmarshalText([]byte(level)); err != nil {
		s.log.Error("invalid log level, valid values are debug, info, warn, error", "level", level)
		return err
	}
	return nil
}

// Name is the solver name referenced from the Issuer.
func (s *Solver) Name() string { return "alidns" }

// Initialize builds the Kubernetes client used to read credential Secrets.
func (s *Solver) Initialize(kubeClientConfig *rest.Config, _ <-chan struct{}) (err error) {
	s.kube, err = kubernetes.NewForConfig(kubeClientConfig)
	return err
}

// Present creates the challenge TXT record unless one with the same value exists.
func (s *Solver) Present(ch *acme.ChallengeRequest) error {
	return s.run(ch, "present", func(ctx context.Context, st webhook.TXTStore) error {
		return webhook.EnsurePresent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key, ttl)
	})
}

// CleanUp deletes the TXT records whose value equals the challenge value, and no others.
func (s *Solver) CleanUp(ch *acme.ChallengeRequest) error {
	return s.run(ch, "cleanup", func(ctx context.Context, st webhook.TXTStore) error {
		return webhook.EnsureAbsent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key)
	})
}

// run loads config and credentials, builds a fresh store and calls fn, all within budget.
func (s *Solver) run(ch *acme.ChallengeRequest, op string, fn func(context.Context, webhook.TXTStore) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.budget)
	defer cancel()
	log := s.log.With("op", op, "zone", ch.ResolvedZone, "fqdn", ch.ResolvedFQDN)
	err := func() error {
		cfg, err := loadConfig(ch.Config)
		if err != nil {
			return err
		}
		id, err := s.credential(ctx, ch.ResourceNamespace, "accessKeyIdRef", cfg.AccessKeyIdRef)
		if err != nil {
			return err
		}
		secret, err := s.credential(ctx, ch.ResourceNamespace, "accessKeySecretRef", cfg.AccessKeySecretRef)
		if err != nil {
			return err
		}
		endpoint := s.endpoint
		if endpoint == "" {
			endpoint = endpointFor(cfg.Region)
		}
		st, err := newStore(endpoint, s.protocol, id, secret, log)
		if err != nil {
			return err
		}
		return fn(ctx, st)
	}()
	if err != nil {
		log.ErrorContext(ctx, "alidns "+op+" failed", "error", err)
		return fmt.Errorf("alidns %s %s: %w", op, ch.ResolvedFQDN, err)
	}
	log.InfoContext(ctx, "alidns "+op+" done")
	return nil
}

// credential loads a Secret value and keeps v1's check: no blanks or control characters.
func (s *Solver) credential(ctx context.Context, ns, field string, ref cmmeta.SecretKeySelector) (string, error) {
	v, err := webhook.LoadSecretValue(ctx, s.kube, ns, ref)
	if err != nil {
		return "", fmt.Errorf("alidns: %s: %w", field, err)
	}
	if strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return "", fmt.Errorf("alidns: %s: value contains blank or control characters", field)
	}
	return v, nil
}
