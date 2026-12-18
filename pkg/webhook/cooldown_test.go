// SPDX-License-Identifier: MIT

package webhook

import (
	"testing"
	"time"
)

func TestCooldown(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 4, 52, 47, 0, time.UTC)
	c := NewCooldown(func() time.Time { return now })
	name := "_acme-challenge.upg.example.com."

	if d := c.Remaining(name); d != 0 {
		t.Fatalf("Remaining before Start = %v, want 0", d)
	}
	c.Start(name, 600)
	if d := c.Remaining(name); d != 600*time.Second {
		t.Fatalf("Remaining right after Start = %v, want 10m", d)
	}
	if d := c.Remaining("_ACME-challenge.UPG.example.com"); d != 600*time.Second {
		t.Fatalf("Remaining is not case and trailing-dot insensitive: %v", d)
	}
	if d := c.Remaining("_acme-challenge.other.example.com."); d != 0 {
		t.Fatalf("Remaining for another name = %v, want 0", d)
	}
	now = now.Add(599 * time.Second)
	if d := c.Remaining(name); d != time.Second {
		t.Fatalf("Remaining after 599s = %v, want 1s", d)
	}
	now = now.Add(time.Second)
	if d := c.Remaining(name); d != 0 {
		t.Fatalf("Remaining after the TTL = %v, want 0", d)
	}
	if n := len(c.until); n != 0 {
		t.Fatalf("expired entries kept: %d", n)
	}
}

func TestCooldown_NonPositiveTTLIsNoOp(t *testing.T) {
	t.Parallel()
	c := NewCooldown(nil)
	c.Start("_acme-challenge.example.com.", 0)
	if d := c.Remaining("_acme-challenge.example.com."); d != 0 {
		t.Fatalf("Remaining after Start(ttl 0) = %v, want 0", d)
	}
}
