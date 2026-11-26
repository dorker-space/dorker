package services

import (
	"context"
	"sync"
)

// keyedMutex serializes concurrent operations per key while respecting context cancellation.
type keyedMutex[K comparable] struct {
	mu    sync.Mutex
	locks map[K]chan struct{}
}

func newKeyedMutex[K comparable]() *keyedMutex[K] {
	return &keyedMutex[K]{
		locks: make(map[K]chan struct{}),
	}
}

func (m *keyedMutex[K]) channel(key K) chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()

	ch, ok := m.locks[key]
	if !ok {
		ch = make(chan struct{}, 1)
		m.locks[key] = ch
	}

	return ch
}

// Acquire blocks until the key lock is obtained or ctx is canceled.
// The returned unlock function is safe to invoke multiple times.
func (m *keyedMutex[K]) Acquire(ctx context.Context, key K) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ch := m.channel(key)

	select {
	case ch <- struct{}{}:
		var once sync.Once

		return func() {
			once.Do(func() {
				<-ch
			})
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
