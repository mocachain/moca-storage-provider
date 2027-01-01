package util

import "sync"

// KeyedRWMutex is a sync.RWMutex for each key. It keeps only the keys that are in use. The zero value is ready to use.
type KeyedRWMutex[K comparable] struct {
	mux   sync.Mutex
	locks map[K]*countedRWMutex
}

type countedRWMutex struct {
	sync.RWMutex
	users int // that hold the lock or wait for it
}

// Lock locks the key for writing and returns the function that unlocks it.
func (m *KeyedRWMutex[K]) Lock(key K) (unlock func()) {
	lock := m.use(key)
	lock.Lock()
	return func() {
		lock.Unlock()
		m.release(key, lock)
	}
}

// RLock locks the key for reading and returns the function that unlocks it.
func (m *KeyedRWMutex[K]) RLock(key K) (unlock func()) {
	lock := m.use(key)
	lock.RLock()
	return func() {
		lock.RUnlock()
		m.release(key, lock)
	}
}

func (m *KeyedRWMutex[K]) use(key K) *countedRWMutex {
	m.mux.Lock()
	defer m.mux.Unlock()
	lock, ok := m.locks[key]
	if !ok {
		if m.locks == nil {
			m.locks = make(map[K]*countedRWMutex)
		}
		lock = &countedRWMutex{}
		m.locks[key] = lock
	}
	lock.users++
	return lock
}

func (m *KeyedRWMutex[K]) release(key K, lock *countedRWMutex) {
	m.mux.Lock()
	defer m.mux.Unlock()
	if lock.users--; lock.users == 0 {
		delete(m.locks, key)
	}
}
