package service

import (
	"sync"
	"time"
)

type quarantineTracker struct {
	ttl     time.Duration
	entries sync.Map // addr (ip:port) -> expireUnixNano (int64)
}

func newQuarantineTracker(ttl time.Duration) *quarantineTracker {
	if ttl <= 0 {
		ttl = 12 * time.Second
	}
	return &quarantineTracker{ttl: ttl}
}

func (q *quarantineTracker) Mark(addr string) {
	if addr == "" {
		return
	}
	q.entries.Store(addr, time.Now().Add(q.ttl).UnixNano())
}

func (q *quarantineTracker) IsQuarantined(addr string) bool {
	val, ok := q.entries.Load(addr)
	if !ok {
		return false
	}
	exp, _ := val.(int64)
	if time.Now().UnixNano() >= exp {
		q.entries.Delete(addr)
		return false
	}
	return true
}

func (q *quarantineTracker) Clear(addr string) {
	q.entries.Delete(addr)
}
