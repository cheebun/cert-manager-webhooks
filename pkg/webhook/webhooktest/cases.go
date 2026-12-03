// SPDX-License-Identifier: MIT

package webhooktest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/cheebun/cert-manager-webhooks/pkg/webhook"
)

const caseListPaginates = "list-paginates"

// Cases returns every contract check in the spec's order. Names are stable identifiers.
func Cases(opts Options) []Case {
	probe := max(opts.PageProbe, 0)
	return []Case{
		{"list-empty", checkListEmpty},
		{"create-then-list", checkCreateThenList},
		{"create-keeps-others", checkCreateKeepsOthers},
		{"create-duplicate", checkCreateDuplicate},
		{"delete-only-target", checkDeleteOnlyTarget},
		{"delete-gone-is-nil", checkDeleteGoneIsNil},
		{"list-isolated", checkListIsolated},
		{caseListPaginates, func(ctx context.Context, s webhook.TXTStore, env Env) error {
			return checkListPaginates(ctx, s, env, probe)
		}},
		{"list-cancelled-ctx", checkListCancelledCtx},
		{"ensure-present-adds", checkEnsurePresentAdds},
		{"ensure-present-idempotent", checkEnsurePresentIdempotent},
		{"ensure-absent-only-matching", checkEnsureAbsentOnlyMatching},
		{"ensure-absent-no-match", checkEnsureAbsentNoMatch},
		{"ensure-absent-idempotent", checkEnsureAbsentIdempotent},
		{"wildcard-and-apex", checkWildcardAndApex},
		{"concurrent-present", checkConcurrentPresent},
	}
}

func checkListEmpty(ctx context.Context, s webhook.TXTStore, env Env) error {
	name := env.NewName()
	recs, err := s.List(ctx, env.Zone(), name)
	if err != nil {
		return fmt.Errorf("list %s: %w", name, err)
	}
	if len(recs) != 0 {
		return fmt.Errorf("zone %s name %s: want no records, got %q", env.Zone(), name, normalized(recs))
	}
	return nil
}

func checkCreateThenList(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a := env.NewName(), env.NewValue()
	if err := env.create(ctx, s, name, a); err != nil {
		return err
	}
	recs, err := env.waitFor(ctx, s, name, fmt.Sprintf("exactly [%q]", a), func(got []string) bool {
		return slices.Equal(got, []string{a})
	})
	if err != nil {
		return err
	}
	if r := recs[0]; r.ID == "" || !webhook.HostMatches(r.Name, name, env.Zone()) {
		return fmt.Errorf("zone %s name %s: want a non-empty ID and a name matching it, got ID %q name %q", env.Zone(), name, r.ID, r.Name)
	}
	return nil
}

func checkCreateKeepsOthers(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a, b := env.NewName(), env.NewValue(), env.NewValue()
	if err := env.create(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.create(ctx, s, name, b); err != nil {
		return err
	}
	return env.expectValues(ctx, s, name, a, b)
}

func checkCreateDuplicate(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a := env.NewName(), env.NewValue()
	if err := env.create(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.create(ctx, s, name, a); err != nil && !errors.Is(err, webhook.ErrRecordExists) {
		return fmt.Errorf("second create must return nil or ErrRecordExists: %w", err)
	}
	_, err := env.waitFor(ctx, s, name, fmt.Sprintf("one or more %q and nothing else", a), func(got []string) bool {
		return len(got) > 0 && !slices.ContainsFunc(got, func(v string) bool { return v != a })
	})
	return err
}

func checkDeleteOnlyTarget(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a, b := env.NewName(), env.NewValue(), env.NewValue()
	if err := env.create(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.create(ctx, s, name, b); err != nil {
		return err
	}
	if err := env.expectValues(ctx, s, name, a, b); err != nil {
		return err
	}
	recA, err := env.find(ctx, s, name, a)
	if err != nil {
		return err
	}
	if err := s.Delete(ctx, env.Zone(), recA); err != nil {
		return fmt.Errorf("delete %s value %s: %w", name, a, err)
	}
	return env.expectValues(ctx, s, name, b)
}

func checkDeleteGoneIsNil(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a := env.NewName(), env.NewValue()
	if err := env.create(ctx, s, name, a); err != nil {
		return err
	}
	recA, err := env.find(ctx, s, name, a)
	if err != nil {
		return err
	}
	if err := s.Delete(ctx, env.Zone(), recA); err != nil {
		return fmt.Errorf("delete %s value %s: %w", name, a, err)
	}
	if err := s.Delete(ctx, env.Zone(), recA); err != nil {
		return fmt.Errorf("second delete of %s value %s must return nil: %w", name, a, err)
	}
	return nil
}

// checkListIsolated uses N from NewName, its child x.N and its parent, never the apex.
func checkListIsolated(ctx context.Context, s webhook.TXTStore, env Env) error {
	name := env.NewName()
	_, parent, _ := strings.Cut(name, ".")
	if host, err := webhook.RecordName(parent, env.Zone()); err != nil || host == "@" {
		return fmt.Errorf("zone %s name %s: the parent of NewName must be below the zone apex", env.Zone(), name)
	}
	child := "x." + name
	a, b, c := env.NewValue(), env.NewValue(), env.NewValue()
	for _, w := range []struct{ name, value string }{{name, a}, {child, b}, {parent, c}} {
		if err := env.create(ctx, s, w.name, w.value); err != nil {
			return err
		}
	}
	if err := env.expectContains(ctx, s, child, b); err != nil {
		return err
	}
	if err := env.expectContains(ctx, s, parent, c); err != nil {
		return err
	}
	return env.expectValues(ctx, s, name, a)
}

func checkListPaginates(ctx context.Context, s webhook.TXTStore, env Env, probe int) error {
	if probe <= 0 {
		return nil
	}
	name := env.NewName()
	want := make([]string, probe)
	for i := range want {
		want[i] = env.NewValue()
		if err := env.create(ctx, s, name, want[i]); err != nil {
			return err
		}
	}
	return env.expectValues(ctx, s, name, want...)
}

func checkListCancelledCtx(ctx context.Context, s webhook.TXTStore, env Env) error {
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	name := env.NewName()
	if _, err := s.List(cctx, env.Zone(), name); err == nil {
		return fmt.Errorf("zone %s name %s: List with a cancelled context returned nil error", env.Zone(), name)
	}
	return nil
}

func checkEnsurePresentAdds(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a, b := env.NewName(), env.NewValue(), env.NewValue()
	if err := env.ensurePresent(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.ensurePresent(ctx, s, name, b); err != nil {
		return err
	}
	return env.expectValues(ctx, s, name, a, b)
}

func checkEnsurePresentIdempotent(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a := env.NewName(), env.NewValue()
	if err := env.ensurePresent(ctx, s, name, a); err != nil {
		return err
	}
	// Wait first, so a slow API is not blamed for EnsurePresent's own list missing A.
	if err := env.expectContains(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.ensurePresent(ctx, s, name, a); err != nil {
		return err
	}
	return env.expectValues(ctx, s, name, a)
}

func checkEnsureAbsentOnlyMatching(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a, b := env.NewName(), env.NewValue(), env.NewValue()
	if err := env.create(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.create(ctx, s, name, b); err != nil {
		return err
	}
	if err := env.expectValues(ctx, s, name, a, b); err != nil {
		return err
	}
	if err := env.ensureAbsent(ctx, s, name, a); err != nil {
		return err
	}
	return env.expectValues(ctx, s, name, b)
}

func checkEnsureAbsentNoMatch(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a, b := env.NewName(), env.NewValue(), env.NewValue()
	if err := env.create(ctx, s, name, b); err != nil {
		return err
	}
	if err := env.expectValues(ctx, s, name, b); err != nil {
		return err
	}
	if err := env.ensureAbsent(ctx, s, name, a); err != nil {
		return err
	}
	return env.expectValues(ctx, s, name, b)
}

// staleList answers List from a snapshot, like an API that has not caught up with a
// delete yet; other calls reach the real store.
type staleList struct {
	webhook.TXTStore
	recs []webhook.TXTRecord
}

func (s staleList) List(context.Context, string, string) ([]webhook.TXTRecord, error) {
	return s.recs, nil
}

// checkEnsureAbsentIdempotent runs the second EnsureAbsent against a stale List, so it
// deletes the already-gone record again, as a CleanUp retry does against a slow API.
func checkEnsureAbsentIdempotent(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a := env.NewName(), env.NewValue()
	if err := env.create(ctx, s, name, a); err != nil {
		return err
	}
	recs, err := env.waitFor(ctx, s, name, fmt.Sprintf("exactly [%q]", a), func(got []string) bool {
		return slices.Equal(got, []string{a})
	})
	if err != nil {
		return err
	}
	if err := env.ensureAbsent(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.ensureAbsent(ctx, staleList{s, recs}, name, a); err != nil {
		return fmt.Errorf("second (stale list): %w", err)
	}
	return env.expectValues(ctx, s, name)
}

// checkWildcardAndApex: example.com and *.example.com share one challenge name; each
// order's CleanUp must remove only its own value.
func checkWildcardAndApex(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a, b := env.NewName(), env.NewValue(), env.NewValue()
	if err := env.ensurePresent(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.ensurePresent(ctx, s, name, b); err != nil {
		return err
	}
	if err := env.expectValues(ctx, s, name, a, b); err != nil {
		return err
	}
	if err := env.ensureAbsent(ctx, s, name, b); err != nil {
		return err
	}
	if err := env.expectValues(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.ensureAbsent(ctx, s, name, a); err != nil {
		return err
	}
	return env.expectValues(ctx, s, name)
}

func checkConcurrentPresent(ctx context.Context, s webhook.TXTStore, env Env) error {
	name := env.NewName()
	want := make([]string, 4)
	errs := make([]error, len(want))
	var wg sync.WaitGroup
	for i := range want {
		want[i] = env.NewValue()
		wg.Go(func() { errs[i] = env.ensurePresent(ctx, s, name, want[i]) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return env.expectValues(ctx, s, name, want...)
}
