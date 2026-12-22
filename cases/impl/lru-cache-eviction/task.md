Implement the generic LRU cache in `lru.go`:

- `New[K comparable, V any](capacity int) *Cache[K, V]`
- `Get(key K) (V, bool)` — returns the value and marks `key` as most-recently used.
- `Put(key K, val V)` — inserts or updates `key` and marks it most-recently used. When inserting past `capacity`, evicts the least-recently used entry. If `capacity <= 0`, `Put` is a no-op.
- `Delete(key K) bool` — removes `key` if present and reports whether it existed.
- `Len() int` — returns the current number of entries.

Add unit tests covering eviction order, recency updates on `Get` and `Put`, `Delete`, and `capacity <= 0`.
