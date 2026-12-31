package transport

import (
	"sync"
	"time"
)

// Limiter tracks failed token authentications per source IP.
type Limiter struct {
	mu          sync.Mutex
	failures    map[string]int
	lockedUntil map[string]time.Time
	maxFailures int
	lockFor     time.Duration
	now         func() time.Time
}

// NewLimiter creates an authentication limiter. maxFailures <= 0 and lockFor <= 0
// use safe defaults.
func NewLimiter(maxFailures int, lockFor time.Duration) *Limiter {
	if maxFailures <= 0 {
		maxFailures = 5
	}
	if lockFor <= 0 {
		lockFor = 60 * time.Second
	}
	return &Limiter{
		failures:    make(map[string]int),
		lockedUntil: make(map[string]time.Time),
		maxFailures: maxFailures,
		lockFor:     lockFor,
		now:         time.Now,
	}
}

// Locked reports whether ip is currently locked.
func (l *Limiter) Locked(ip string) (bool, time.Duration) {
	if l == nil || ip == "" {
		return false, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.lockedUntil[ip]
	if !ok {
		return false, 0
	}
	now := l.now()
	if !now.Before(until) {
		delete(l.lockedUntil, ip)
		delete(l.failures, ip)
		return false, 0
	}
	return true, until.Sub(now)
}

// Failure records one failed authentication for ip.
func (l *Limiter) Failure(ip string) {
	if l == nil || ip == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.failures) > 4096 {
		now := l.now()
		for key, until := range l.lockedUntil {
			if !now.Before(until) {
				delete(l.lockedUntil, key)
			}
		}
		if len(l.failures) > 4096 {
			clear(l.failures)
		}
	}
	l.failures[ip]++
	if l.failures[ip] >= l.maxFailures {
		l.lockedUntil[ip] = l.now().Add(l.lockFor)
	}
}

// Success clears failures for ip.
func (l *Limiter) Success(ip string) {
	if l == nil || ip == "" {
		return
	}
	l.mu.Lock()
	delete(l.failures, ip)
	delete(l.lockedUntil, ip)
	l.mu.Unlock()
}
