package util

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestKeyedRWMutex(t *testing.T) {
	var (
		m       KeyedRWMutex[int]
		wg      sync.WaitGroup
		writers [2]atomic.Int32
		readers [2]atomic.Int32
		written [2]int
	)
	for i := range 2000 {
		key := i % 2
		wg.Go(func() {
			if i%10 < 2 {
				defer m.Lock(key)()
				if writers[key].Add(1) != 1 || readers[key].Load() != 0 {
					t.Error("a writer shares the key")
				}
				written[key]++
				writers[key].Add(-1)
				return
			}
			defer m.RLock(key)()
			readers[key].Add(1)
			if writers[key].Load() != 0 {
				t.Error("a reader shares the key with a writer")
			}
			readers[key].Add(-1)
		})
	}
	wg.Wait()
	require.Equal(t, [2]int{200, 200}, written)
	require.Empty(t, m.locks, "keys that are not in use are kept")
}

func TestKeyedRWMutex_KeysAndReadersDoNotWait(t *testing.T) {
	var m KeyedRWMutex[string]
	defer m.RLock("a")()
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.RLock("a")()
		m.Lock("b")()
	}()
	select {
	case <-done:
		require.Len(t, m.locks, 1)
	case <-time.After(10 * time.Second):
		t.Fatal("a reader waits for another one, or for another key")
	}
}
