package service

import (
	"fmt"
	"sync"
	"time"
)

// Limit on requests that reach Revolut, so a looping model cannot hammer the
// API. One token per request from the model; the paging and checks inside a
// request are free. These are this server's own numbers, not Revolut's limits.
// ponytail: one in-memory bucket per process; per-operation buckets if needed.
const (
	rateBurst = 30
	rateEvery = 2 * time.Second // refill: one token
)

type bucket struct {
	mu   sync.Mutex
	used float64 // tokens spent and not yet refilled
	last time.Time
}

// throttle takes a token or fails at once; it never queues.
func (s *Service) throttle() error {
	b := &s.rate
	b.mu.Lock()
	defer b.mu.Unlock()
	now := s.clock()
	if d := now.Sub(b.last); d > 0 {
		b.used = max(0, b.used-float64(d)/float64(rateEvery))
		b.last = now
	}
	if b.used+1 > rateBurst {
		wait := time.Duration((b.used + 1 - rateBurst) * float64(rateEvery))
		return fmt.Errorf("rate limit reached: wait %s and try again", wait.Round(time.Second)+time.Second)
	}
	b.used++
	return nil
}
