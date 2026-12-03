// SPDX-License-Identifier: MIT

// Package spaceship is a cert-manager DNS-01 webhook solver for Spaceship DNS.
package spaceship

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	cmacme "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
	"k8s.io/client-go/kubernetes"
	restclient "k8s.io/client-go/rest"
)

const (
	recordTTL = 60               // TTL of created TXT records, unchanged from before
	budget    = 45 * time.Second // whole Present or CleanUp, below kube-apiserver's timeout
)

// defaultHTTPClient never follows redirects: the credential headers would go along.
var defaultHTTPClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Solver implements the cert-manager webhook solver interface for Spaceship DNS.
type Solver struct {
	kube     kubernetes.Interface
	log      *slog.Logger
	logLevel *slog.LevelVar

	// Tests point these at a fake.
	baseURL    string
	httpClient *http.Client
	policy     webhook.Policy
}

// NewSolver returns a Solver for cmd.RunWebhookServer.
func NewSolver() *Solver {
	log, lv := newLogger()
	return &Solver{
		log: log, logLevel: lv,
		baseURL: defaultBaseURL, httpClient: defaultHTTPClient, policy: webhook.DefaultPolicy,
	}
}

// SetLogLevel sets the level: debug, info, warn or error.
func (s *Solver) SetLogLevel(level string) error {
	if err := s.logLevel.UnmarshalText([]byte(level)); err != nil {
		return fmt.Errorf("spaceship: log level %q, want debug, info, warn or error: %w", level, err)
	}
	return nil
}

// Name is the solver name Issuers reference.
func (s *Solver) Name() string { return "spaceship" }

// Initialize builds the Kubernetes client used to read Secrets.
func (s *Solver) Initialize(cfg *restclient.Config, _ <-chan struct{}) error {
	cl, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("spaceship: create kubernetes client: %w", err)
	}
	s.kube = cl
	return nil
}

// Present adds the challenge TXT record unless it already exists.
func (s *Solver) Present(ch *cmacme.ChallengeRequest) error {
	return s.run(ch, "present", func(ctx context.Context, st webhook.TXTStore) error {
		return webhook.EnsurePresent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key, recordTTL)
	})
}

// CleanUp deletes the challenge TXT record and nothing else.
func (s *Solver) CleanUp(ch *cmacme.ChallengeRequest) error {
	return s.run(ch, "cleanup", func(ctx context.Context, st webhook.TXTStore) error {
		return webhook.EnsureAbsent(ctx, st, ch.ResolvedZone, ch.ResolvedFQDN, ch.Key)
	})
}

// run builds a store from the request's config and Secrets and calls fn within budget.
// Logs carry zone and fqdn, never a credential or the TXT value.
func (s *Solver) run(ch *cmacme.ChallengeRequest, op string, fn func(context.Context, webhook.TXTStore) error) error {
	log := s.log.With("op", op, "zone", ch.ResolvedZone, "fqdn", ch.ResolvedFQDN)
	log.Info("DNS01 challenge")
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	st, err := s.store(ctx, ch)
	if err == nil {
		err = fn(ctx, st)
	}
	if err != nil {
		log.Error("DNS01 challenge failed", "error", err)
		return err
	}
	log.Debug("DNS01 challenge done")
	return nil
}

func (s *Solver) store(ctx context.Context, ch *cmacme.ChallengeRequest) (*store, error) {
	cfg, err := loadConfig(ch.Config)
	if err != nil {
		return nil, err
	}
	key, err := webhook.LoadSecretValue(ctx, s.kube, ch.ResourceNamespace, cfg.APIKeyRef)
	if err != nil {
		return nil, fmt.Errorf("spaceship: apiKeyRef: %w", err)
	}
	secret, err := webhook.LoadSecretValue(ctx, s.kube, ch.ResourceNamespace, cfg.APISecretRef)
	if err != nil {
		return nil, fmt.Errorf("spaceship: apiSecretRef: %w", err)
	}
	return newStore(newClient(s.httpClient, s.baseURL, key, secret), s.policy), nil
}
