// SPDX-License-Identifier: MIT

package webhook

import (
	"sync"
	"time"
)

// Cooldown remembers, per record name, until when a resolver may still serve the TXT
// answer it cached before the last CleanUp on that name.
//
// cert-manager solves the challenges for one name one after another (an apex and its
// wildcard share _acme-challenge.<name>). When the second value is added right after the
// first is deleted, a CA resolver that cached the first answer keeps returning it for up
// to the record TTL and the second authorization fails with "Incorrect TXT record".
// A provider calls Start after a successful CleanUp and makes Present fail while
// Remaining is positive; cert-manager retries Present with backoff.
//
// shortcut: state is in process memory, so a webhook restart (or a second replica)
// forgets it and Present proceeds at once, as without Cooldown. Persist it if that
// ever matters.
type Cooldown struct {
	mu    sync.Mutex
	until map[string]time.Time
	now   func() time.Time
}

// NewCooldown returns an empty Cooldown. now is the clock; nil means time.Now.
func NewCooldown(now func() time.Time) *Cooldown {
	if now == nil {
		now = time.Now
	}
	return &Cooldown{until: map[string]time.Time{}, now: now}
}

// Start records that the TXT records at name were just cleaned up and that resolvers may
// cache the old answer for ttl seconds. A ttl of 0 or less records nothing.
func (c *Cooldown) Start(name string, ttl int) {
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.until[canonical(name)] = c.now().Add(time.Duration(ttl) * time.Second)
}

// Remaining returns how long Present on name should still wait, or 0. It drops expired
// entries, so the map only holds names cleaned up within the last TTL.
func (c *Cooldown) Remaining(name string) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for n, u := range c.until {
		if !now.Before(u) {
			delete(c.until, n)
		}
	}
	if u, ok := c.until[canonical(name)]; ok {
		return u.Sub(now)
	}
	return 0
}
