package limiter

import "sync"

// Store is where a key's state lives. Any store with an atomic compare-and-set works.
type Store interface {
	// Get gives the key's state, and whether there is any.
	Get(key string) (tat int, found bool)
	// Swap sets key to new only if it still holds old. nil means absent.
	Swap(key string, old, new *int) bool
}

// MemoryStore keeps everything in this process. The zero value is ready to use.
type MemoryStore struct {
	lock sync.Mutex
	data map[string]int
}

func (m *MemoryStore) Get(key string) (int, bool) {
	m.lock.Lock()
	defer m.lock.Unlock()
	tat, found := m.data[key]
	return tat, found
}

func (m *MemoryStore) Swap(key string, old, new *int) bool {
	m.lock.Lock()
	defer m.lock.Unlock()
	tat, found := m.data[key]
	if found != (old != nil) || found && tat != *old {
		return false
	}
	if new == nil {
		delete(m.data, key)
		return true
	}
	if m.data == nil {
		m.data = map[string]int{}
	}
	m.data[key] = *new
	return true
}
