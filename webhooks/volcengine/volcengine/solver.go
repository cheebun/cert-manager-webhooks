// SPDX-License-Identifier: MIT

// Package volcengine is a cert-manager DNS-01 webhook solver for Volcengine DNS.
package volcengine

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	cmacme "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"github.com/volcengine/volc-sdk-golang/service/dns"
	"k8s.io/client-go/kubernetes"
	restclient "k8s.io/client-go/rest"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

// defaultBudget bounds a whole Present or CleanUp, below kube-apiserver's 60 s timeout.
const defaultBudget = 45 * time.Second

// Solver implements the cert-manager webhook solver interface for Volcengine DNS.
type Solver struct {
	kube     kubernetes.Interface
	log      *slog.Logger
	logLevel *slog.LevelVar

	// Tests shorten the budget and point the per-request caller and store at a fake.
	budget time.Duration
	patch  func(*caller, *store)
}

// NewSolver returns a Solver for cmd.RunWebhookServer.
func NewSolver() *Solver {
	log, lv := newLogger(os.Stdout)
	return &Solver{log: log, logLevel: lv, budget: defaultBudget}
}

// SetLogLevel sets the level: debug, info, warn or error.
func (s *Solver) SetLogLevel(level string) error {
	if err := s.logLevel.UnmarshalText([]byte(level)); err != nil {
		return fmt.Errorf("volcengine: log level %q, want debug, info, warn or error: %w", level, err)
	}
	return nil
}

// Name is the solver name Issuers reference.
func (s *Solver) Name() string { return "volcengine" }

// Initialize builds the Kubernetes client used to read Secrets.
func (s *Solver) Initialize(cfg *restclient.Config, _ <-chan struct{}) error {
	cl, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("volcengine: create kubernetes client: %w", err)
	}
	s.kube = cl
	return nil
}

// Present adds the challenge TXT record unless it already exists.
func (s *Solver) Present(ch *cmacme.ChallengeRequest) error {
	return s.run(ch, "present", func(ctx context.Context, st webhook.TXTStore, ttl int) error {
		return webhook.EnsurePresent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key, ttl)
	})
}

// CleanUp deletes the challenge TXT record and nothing else.
func (s *Solver) CleanUp(ch *cmacme.ChallengeRequest) error {
	return s.run(ch, "cleanup", func(ctx context.Context, st webhook.TXTStore, _ int) error {
		return webhook.EnsureAbsent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key)
	})
}

// run builds a caller and store from the request's config and Secrets and calls fn
// within the budget. Logs carry zone and fqdn, never a credential or the TXT value.
func (s *Solver) run(ch *cmacme.ChallengeRequest, op string,
	fn func(context.Context, webhook.TXTStore, int) error) error {
	log := s.log.With("op", op, "zone", ch.ResolvedZone, "fqdn", ch.ResolvedFQDN)
	log.Info("DNS01 challenge")
	ctx, cancel := context.WithTimeout(context.Background(), s.budget)
	defer cancel()
	st, cfg, err := s.store(ctx, ch, log)
	if err == nil {
		err = fn(ctx, st, cfg.TTL)
	}
	if err != nil {
		log.Error("DNS01 challenge failed", "error", err)
		return err
	}
	log.Debug("DNS01 challenge done")
	return nil
}

func (s *Solver) store(ctx context.Context, ch *cmacme.ChallengeRequest, log *slog.Logger) (*store, Config, error) {
	cfg, err := loadConfig(ch.Config)
	if err != nil {
		return nil, cfg, err
	}
	ak, err := webhook.LoadSecretValue(ctx, s.kube, ch.ResourceNamespace, cfg.AccessKeyIDRef)
	if err != nil {
		return nil, cfg, fmt.Errorf("volcengine: accessKeyIdRef: %w", err)
	}
	sk, err := webhook.LoadSecretValue(ctx, s.kube, ch.ResourceNamespace, cfg.SecretAccessKeyRef)
	if err != nil {
		return nil, cfg, fmt.Errorf("volcengine: secretAccessKeyRef: %w", err)
	}
	c := newCaller(cfg, ak, sk, log)
	st := newStore(dns.NewClient(c), log)
	if s.patch != nil {
		s.patch(c, st)
	}
	return st, cfg, nil
}
