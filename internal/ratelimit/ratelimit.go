// Package ratelimit slows down password and code guessing.
package ratelimit

import (
	"sync"
	"time"
)

// Limiter allows a few failures per key, then makes that key pause. The
// pause doubles with every further failure. A cap over all keys limits
// guessing from many addresses at once.
type Limiter struct {
	// PerMinute is the cap on failures of all keys together (0: no cap).
	PerMinute int
	// Free is how many failures a key has before the first pause (default 5).
	Free int

	mu     sync.Mutex
	keys   map[string]*state
	recent []time.Time
}

type state struct {
	fails int
	last  time.Time
	until time.Time
}

const (
	firstPause = 30 * time.Second
	maxDouble  = 10 // the longest pause is firstPause * 2^10, about 8.5 hours
	forget     = 24 * time.Hour
	maxKeys    = 20000
)

// Allow reports whether key may try now. When it may not, wait says how
// long the pause still lasts.
func (l *Limiter) Allow(key string, now time.Time) (ok bool, wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := l.keys[key]; s != nil && now.Before(s.until) {
		return false, s.until.Sub(now)
	}
	if l.PerMinute <= 0 {
		return true, 0
	}
	keep := l.recent[:0]
	for _, t := range l.recent {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	l.recent = keep
	if len(keep) >= l.PerMinute {
		return false, time.Minute - now.Sub(keep[0])
	}
	return true, 0
}

// Failed records a wrong try.
func (l *Limiter) Failed(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.PerMinute > 0 {
		l.recent = append(l.recent, now)
	}
	if l.keys == nil {
		l.keys = map[string]*state{}
	}
	s := l.keys[key]
	if s == nil {
		if len(l.keys) >= maxKeys {
			l.prune(now)
		}
		s = &state{}
		l.keys[key] = s
	} else if now.Sub(s.last) > forget {
		*s = state{}
	}
	s.fails++
	s.last = now
	free := l.Free
	if free <= 0 {
		free = 5
	}
	if s.fails >= free {
		s.until = now.Add(firstPause << min(s.fails-free, maxDouble))
	}
}

// OK forgets the failures of key after a correct try.
func (l *Limiter) OK(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.keys, key)
}

// prune makes room: first keys that are not pausing, then any.
func (l *Limiter) prune(now time.Time) {
	for k, s := range l.keys {
		if !now.Before(s.until) {
			delete(l.keys, k)
		}
	}
	for k := range l.keys {
		if len(l.keys) < maxKeys/2 {
			return
		}
		delete(l.keys, k)
	}
}
