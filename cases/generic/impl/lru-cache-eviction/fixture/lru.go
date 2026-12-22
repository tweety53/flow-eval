package lru

// Cache is a fixed-capacity least-recently-used cache.
type Cache[K comparable, V any] struct {
	cap int
}

// New creates a Cache with the given maximum capacity.
func New[K comparable, V any](capacity int) *Cache[K, V] {
	return &Cache[K, V]{cap: capacity}
}

func (c *Cache[K, V]) Get(key K) (V, bool) {
	var zero V
	return zero, false
}

func (c *Cache[K, V]) Put(key K, val V) {}

func (c *Cache[K, V]) Delete(key K) bool { return false }

func (c *Cache[K, V]) Len() int { return 0 }
