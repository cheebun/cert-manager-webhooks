// SPDX-License-Identifier: MIT

// Package dnspod is a cert-manager DNS-01 webhook solver for Tencent Cloud DNSPod.
package dnspod

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// requestBudget bounds one Present or CleanUp, below kube-apiserver's 60 s request timeout.
const requestBudget = 45 * time.Second

// Solver implements cert-manager's webhook.Solver for DNSPod. It keeps no state between
// requests besides the Kubernetes client and the cleanup cooldown: config, Secrets and
// the DNSPod client are loaded per request.
type Solver struct {
	kube     kubernetes.Interface
	log      *slog.Logger
	logLevel *slog.LevelVar

	// Test seams; NewSolver sets the production values.
	endpoint, scheme string // "" means the SDK default (dnspod.tencentcloudapi.com, HTTPS)
	budget           time.Duration
	policy           webhook.Policy

	cooldown *webhook.Cooldown // names cleaned up within their TTL; see webhook.Cooldown
}

// NewSolver returns a Solver logging JSON to stdout at info level.
func NewSolver() *Solver {
	log, level := newLogger()
	return &Solver{log: log, logLevel: level, budget: requestBudget, policy: webhook.DefaultPolicy,
		cooldown: webhook.NewCooldown(nil)}
}

// Name is the solverName used in Issuer configs.
func (s *Solver) Name() string { return "dnspod" }

// Initialize creates the Kubernetes client used to read Secrets.
func (s *Solver) Initialize(cfg *rest.Config, _ <-chan struct{}) error {
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("dnspod: creating kubernetes client: %w", err)
	}
	s.kube = kube
	return nil
}

// Present adds the challenge TXT record unless an equal value already exists. Within the
// record TTL after a CleanUp on the same name it returns an error instead, so that
// cert-manager retries once resolvers have dropped the old answer (see webhook.Cooldown).
func (s *Solver) Present(ch *v1alpha1.ChallengeRequest) error {
	if ch != nil {
		if d := s.cooldown.Remaining(ch.ResolvedFQDN); d > 0 {
			d = d.Round(time.Second)
			s.log.Info("dnspod present waiting for resolver caches", "op", "present",
				"zone", ch.ResolvedZone, "fqdn", ch.ResolvedFQDN, "wait", d.String())
			return fmt.Errorf("dnspod: present %s: TXT records at this name were removed within "+
				"their TTL and resolvers may still serve them; retry in %s", ch.ResolvedFQDN, d)
		}
	}
	return s.run("present", ch, func(ctx context.Context, st *store, cfg Config) error {
		return webhook.EnsurePresent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key, cfg.TTL)
	})
}

// CleanUp deletes the TXT records whose value equals the challenge value, and nothing else,
// then starts the name's cooldown for the configured TTL.
func (s *Solver) CleanUp(ch *v1alpha1.ChallengeRequest) error {
	return s.run("cleanup", ch, func(ctx context.Context, st *store, cfg Config) error {
		if err := webhook.EnsureAbsent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key); err != nil {
			return err
		}
		s.cooldown.Start(ch.ResolvedFQDN, cfg.TTL)
		return nil
	})
}

// run loads config and credentials, builds a store and calls op under the request budget.
func (s *Solver) run(op string, ch *v1alpha1.ChallengeRequest, f func(context.Context, *store, Config) error) error {
	if ch == nil {
		return fmt.Errorf("dnspod: %s: nil challenge request", op)
	}
	log := s.log.With("op", op, "zone", ch.ResolvedZone, "fqdn", ch.ResolvedFQDN)
	ctx, cancel := context.WithTimeout(context.Background(), s.budget)
	defer cancel()
	if err := s.exec(ctx, ch, log, f); err != nil {
		log.Error("dnspod "+op+" failed", "error", err)
		return fmt.Errorf("dnspod: %s %s: %w", op, ch.ResolvedFQDN, err)
	}
	log.Info("dnspod " + op + " done")
	return nil
}

func (s *Solver) exec(ctx context.Context, ch *v1alpha1.ChallengeRequest, log *slog.Logger,
	f func(context.Context, *store, Config) error) error {
	cfg, err := loadConfig(ch.Config)
	if err != nil {
		return err
	}
	id, err := webhook.LoadSecretValue(ctx, s.kube, ch.ResourceNamespace, cfg.SecretIDRef)
	if err != nil {
		return err
	}
	key, err := webhook.LoadSecretValue(ctx, s.kube, ch.ResourceNamespace, cfg.SecretKeyRef)
	if err != nil {
		return err
	}
	st, err := s.newStore(id, key, cfg.RecordLine, log)
	if err != nil {
		return err
	}
	return f(ctx, st, cfg)
}
