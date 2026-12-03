package auth

import (
	"sync"
	"time"
)

type limitBucket struct {
	hits []time.Time
	lock time.Time
}

// Limiter 按客户端地址对登录失败与验证码请求限流.
type Limiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	buckets map[string]*limitBucket
}

func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, buckets: map[string]*limitBucket{}}
}

func (l *Limiter) Blocked(key string) time.Duration {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok || !now.Before(b.lock) {
		return 0
	}
	return b.lock.Sub(now)
}

func (l *Limiter) Take(key string) time.Duration {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		b = &limitBucket{}
		l.buckets[key] = b
	}
	if now.Before(b.lock) {
		return b.lock.Sub(now)
	}
	cutoff := now.Add(-l.window)
	kept := b.hits[:0]
	for _, t := range b.hits {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	b.hits = append(kept, now)
	if len(b.hits) > l.max {
		b.lock = now.Add(l.window)
		return l.window
	}
	return 0
}

func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	delete(l.buckets, key)
	l.mu.Unlock()
}
