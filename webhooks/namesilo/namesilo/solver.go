// SPDX-License-Identifier: MIT

// Package namesilo is the cert-manager DNS-01 webhook solver for NameSilo.
package namesilo

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	v1alpha1 "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const (
	// budget bounds one Present or CleanUp, below kube-apiserver's 60 s request timeout.
	budget = 45 * time.Second
	// ttl is lego's NameSilo minimum; the API default when rrttl is omitted is 7207.
	ttl = 3600
)

// Solver is the NameSilo DNS-01 solver. Unexported fields other than kube and the logger
// are test seams; NewSolver sets the production values.
type Solver struct {
	kube    kubernetes.Interface
	baseURL string
	http    *http.Client
	policy  webhook.Policy
	budget  time.Duration
	log     *slog.Logger
	level   *slog.LevelVar
}

// NewSolver returns a Solver ready for cmd.RunWebhookServer.
func NewSolver() *Solver {
	log, level := newLogger(os.Stdout)
	return &Solver{
		baseURL: defaultBaseURL,
		http:    &http.Client{},
		policy:  webhook.DefaultPolicy,
		budget:  budget,
		log:     log,
		level:   level,
	}
}

// SetLogLevel sets the level: debug, info, warn or error.
func (s *Solver) SetLogLevel(level string) error {
	if err := s.level.UnmarshalText([]byte(level)); err != nil {
		return fmt.Errorf("log level (debug, info, warn, error): %w", err)
	}
	return nil
}

// Name is the solver name used in Issuer configs.
func (s *Solver) Name() string { return "namesilo" }

// Initialize builds the Kubernetes client.
func (s *Solver) Initialize(cfg *rest.Config, _ <-chan struct{}) error {
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("namesilo: kubernetes client: %w", err)
	}
	s.kube = kube
	return nil
}

// Present adds the challenge TXT record unless it already exists. Other values at the
// name are left alone.
func (s *Solver) Present(ch *v1alpha1.ChallengeRequest) error {
	return s.run(ch, "present", func(ctx context.Context, st *store) error {
		return webhook.EnsurePresent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key, ttl)
	})
}

// CleanUp deletes the TXT records at the name whose value is the challenge value, and
// nothing else.
func (s *Solver) CleanUp(ch *v1alpha1.ChallengeRequest) error {
	return s.run(ch, "cleanup", func(ctx context.Context, st *store) error {
		return webhook.EnsureAbsent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key)
	})
}

// run loads config and key and calls fn with a fresh store under the budget. It never
// logs the key or the challenge value.
func (s *Solver) run(ch *v1alpha1.ChallengeRequest, action string, fn func(context.Context, *store) error) error {
	// cert-manager's ChallengeRequest carries no context.
	ctx, cancel := context.WithTimeout(context.Background(), s.budget)
	defer cancel()
	log := s.log.With("action", action, "zone", ch.ResolvedZone, "fqdn", ch.ResolvedFQDN)

	cfg, err := loadConfig(ch.Config)
	if err != nil {
		log.ErrorContext(ctx, "invalid solver config", "err", err)
		return err
	}
	key, err := webhook.LoadSecretValue(ctx, s.kube, ch.ResourceNamespace, cfg.APIKey)
	if err != nil {
		log.ErrorContext(ctx, "load API key", "err", err)
		return fmt.Errorf("namesilo: %w", err)
	}
	log.DebugContext(ctx, "start")
	st := &store{c: &client{key: key, baseURL: s.baseURL, http: s.http, policy: s.policy}}
	if err := fn(ctx, st); err != nil {
		log.ErrorContext(ctx, "failed", "err", err)
		return err
	}
	log.InfoContext(ctx, "done")
	return nil
}
