package nixmcp

import (
	"context"
	"sync"
	"time"
)

const cacheTTL = 6 * time.Hour

type memo[T any] struct {
	mu     sync.Mutex
	ok     bool
	at     time.Time
	val    T
	ttl    time.Duration
	now    func() time.Time
	loader func(context.Context) (T, error)
}

func newMemo[T any](ttl time.Duration, now func() time.Time, loader func(context.Context) (T, error)) *memo[T] {
	return &memo[T]{ttl: ttl, now: now, loader: loader}
}

func (m *memo[T]) get(ctx context.Context) (T, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ok && m.now().Sub(m.at) < m.ttl {
		return m.val, nil
	}
	v, err := m.loader(ctx)
	if err != nil {
		if m.ok {
			return m.val, nil
		}
		var zero T
		return zero, err
	}
	m.val, m.ok, m.at = v, true, m.now()
	return m.val, nil
}
