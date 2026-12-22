package lru

import "testing"

func TestHeldoutEvictionAndRecency(t *testing.T) {
	c := New[string, int](2)
	c.Put("a", 1)
	c.Put("b", 2)
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatalf("Get(a) = (%d, %v)", v, ok)
	}
	// "b" is now LRU; inserting "c" must evict "b".
	c.Put("c", 3)
	if _, ok := c.Get("b"); ok {
		t.Fatal("expected b to be evicted")
	}
	if c.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", c.Len())
	}
	// Updating existing key must not grow Len or evict "a".
	c.Put("c", 30)
	if v, ok := c.Get("c"); !ok || v != 30 {
		t.Fatalf("Get(c) = (%d, %v), want (30, true)", v, ok)
	}
	if _, ok := c.Get("a"); !ok {
		t.Fatal("expected a to remain after updating c")
	}
	if !c.Delete("a") || c.Delete("a") {
		t.Fatal("Delete(a) should return true once then false")
	}
	if c.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", c.Len())
	}
}

func TestHeldoutZeroCapacity(t *testing.T) {
	c := New[string, int](0)
	c.Put("x", 1)
	if c.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", c.Len())
	}
	if _, ok := c.Get("x"); ok {
		t.Fatal("zero-capacity cache must not store keys")
	}
}
