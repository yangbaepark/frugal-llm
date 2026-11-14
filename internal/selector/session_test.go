package selector

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type countingExecutor struct {
	mu        sync.Mutex
	callCount int32
	response  string
	err       error
}

func (c *countingExecutor) ExecuteInternal(ctx context.Context, modelName string, prompt string, temperature *float64, maxTokens int) (string, error) {
	atomic.AddInt32(&c.callCount, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.response, c.err
}

func TestSelectModelForSession_SameKeyCallsClassifierOnce(t *testing.T) {
	cfg := testConfig()
	exec := &countingExecutor{response: "openai/gpt-5.6-sol"}
	sel := NewDynamicSelector(cfg, testProviders(), exec)

	segs := []Segment{{Tier: TierUser, Label: "[User]", Text: "Hello world"}}
	sessionKey := "sess-abc-123"

	// First call should run classification
	target1, reason1, err := sel.SelectModelForSession(context.Background(), sessionKey, segs)
	if err != nil {
		t.Fatalf("first call failed: %v", err)
	}
	if target1 != "openai/gpt-5.6-sol" {
		t.Fatalf("expected openai/gpt-5.6-sol, got %s", target1)
	}
	if atomic.LoadInt32(&exec.callCount) != 1 {
		t.Fatalf("expected callCount 1, got %d", atomic.LoadInt32(&exec.callCount))
	}

	// Second call with same key should use session binding without calling classifier again
	target2, reason2, err := sel.SelectModelForSession(context.Background(), sessionKey, segs)
	if err != nil {
		t.Fatalf("second call failed: %v", err)
	}
	if target2 != target1 {
		t.Fatalf("expected same target %s, got %s", target1, target2)
	}
	if reason2 != "session_binding: openai/gpt-5.6-sol" {
		t.Fatalf("expected session_binding reason, got %s", reason2)
	}
	if atomic.LoadInt32(&exec.callCount) != 1 {
		t.Fatalf("expected callCount to remain 1, got %d", atomic.LoadInt32(&exec.callCount))
	}

	// Different key triggers a new classification
	diffKey := "sess-xyz-999"
	target3, _, err := sel.SelectModelForSession(context.Background(), diffKey, segs)
	if err != nil {
		t.Fatalf("call with different key failed: %v", err)
	}
	if target3 != "openai/gpt-5.6-sol" {
		t.Fatalf("expected openai/gpt-5.6-sol, got %s", target3)
	}
	if atomic.LoadInt32(&exec.callCount) != 2 {
		t.Fatalf("expected callCount to be 2 for different key, got %d", atomic.LoadInt32(&exec.callCount))
	}
	_ = reason1
}

func TestSelectModelForSession_SlidingTTLRefresh(t *testing.T) {
	store := NewSessionStore(50*time.Millisecond, 100)
	store.Set("key1", "target1")

	// Wait 30ms (before expiry) and Get to refresh TTL
	time.Sleep(30 * time.Millisecond)
	target, ok := store.Get("key1")
	if !ok || target != "target1" {
		t.Fatalf("expected key1 to still be alive")
	}

	// Wait another 30ms. If TTL was refreshed (+50ms from get), it should still be alive!
	time.Sleep(30 * time.Millisecond)
	target, ok = store.Get("key1")
	if !ok || target != "target1" {
		t.Fatalf("expected key1 to be refreshed and still alive")
	}

	// Wait 60ms without accessing; now it must expire
	time.Sleep(60 * time.Millisecond)
	_, ok = store.Get("key1")
	if ok {
		t.Fatalf("expected key1 to have expired")
	}
}

func TestSelectModelForSession_TTLExpiryReclassifies(t *testing.T) {
	cfg := testConfig()
	cfg.SessionTTL = 1 // 1 second
	exec := &countingExecutor{response: "openai/gpt-5.6-sol"}
	sel := NewDynamicSelector(cfg, testProviders(), exec)
	// Replace store with short TTL for test speed
	sel.sessionStore = NewSessionStore(40*time.Millisecond, 100)

	segs := []Segment{{Tier: TierUser, Label: "[User]", Text: "Test expiry"}}
	sessionKey := "sess-expiry-test"

	_, _, err := sel.SelectModelForSession(context.Background(), sessionKey, segs)
	if err != nil {
		t.Fatalf("first call failed: %v", err)
	}
	if atomic.LoadInt32(&exec.callCount) != 1 {
		t.Fatalf("expected callCount 1, got %d", atomic.LoadInt32(&exec.callCount))
	}

	// Wait for TTL to expire
	time.Sleep(60 * time.Millisecond)

	// Call again with same key -> should reclassify
	_, _, err = sel.SelectModelForSession(context.Background(), sessionKey, segs)
	if err != nil {
		t.Fatalf("call after expiry failed: %v", err)
	}
	if atomic.LoadInt32(&exec.callCount) != 2 {
		t.Fatalf("expected callCount to be 2 after expiry, got %d", atomic.LoadInt32(&exec.callCount))
	}
}

func TestSelectModelForSession_LRUEvictionAtCap(t *testing.T) {
	store := NewSessionStore(1*time.Hour, 2) // Cap = 2 entries

	store.Set("k1", "v1")
	store.Set("k2", "v2")
	if store.Len() != 2 {
		t.Fatalf("expected store length 2, got %d", store.Len())
	}

	// Access k1 to make k2 the least recently used
	_, _ = store.Get("k1")

	// Adding k3 should evict k2
	store.Set("k3", "v3")
	if store.Len() != 2 {
		t.Fatalf("expected store length to remain 2, got %d", store.Len())
	}

	// k1 should still exist
	if _, ok := store.Get("k1"); !ok {
		t.Fatalf("expected k1 to survive")
	}
	// k2 should be evicted
	if _, ok := store.Get("k2"); ok {
		t.Fatalf("expected k2 to be evicted by LRU")
	}
	// k3 should exist
	if _, ok := store.Get("k3"); !ok {
		t.Fatalf("expected k3 to exist")
	}
}

func TestSelectModelForSession_ClassifierFailureStoresNothing(t *testing.T) {
	cfg := testConfig()
	exec := &countingExecutor{err: fmt.Errorf("classifier offline")}
	sel := NewDynamicSelector(cfg, testProviders(), exec)

	segs := []Segment{{Tier: TierUser, Label: "[User]", Text: "Failing prompt"}}
	sessionKey := "sess-fail"

	_, _, err := sel.SelectModelForSession(context.Background(), sessionKey, segs)
	if err == nil {
		t.Fatalf("expected error on classifier failure, got nil")
	}

	// Store should not have any binding
	if _, ok := sel.sessionStore.Get(sessionKey); ok {
		t.Fatalf("expected no binding stored on classifier failure")
	}

	// Now fix classifier
	exec.mu.Lock()
	exec.err = nil
	exec.response = "openai/gpt-5.6-sol"
	exec.mu.Unlock()

	target, _, err := sel.SelectModelForSession(context.Background(), sessionKey, segs)
	if err != nil {
		t.Fatalf("retry after fixing classifier failed: %v", err)
	}
	if target != "openai/gpt-5.6-sol" {
		t.Fatalf("expected openai/gpt-5.6-sol, got %s", target)
	}
	// Now binding should be stored
	if _, ok := sel.sessionStore.Get(sessionKey); !ok {
		t.Fatalf("expected binding stored after success")
	}
}

func TestDeriveSessionKey_Precedence(t *testing.T) {
	// 1. prompt_cache_key wins over session_id and hash
	k1 := DeriveSessionKey("cache-key-1", "header-session-2", "instructions", "first text")
	if k1 != "cache-key-1" {
		t.Fatalf("expected prompt_cache_key to take precedence, got %s", k1)
	}

	// 2. session_id wins when prompt_cache_key is empty
	k2 := DeriveSessionKey("", "header-session-2", "instructions", "first text")
	if k2 != "header-session-2" {
		t.Fatalf("expected session_id to take precedence over hash, got %s", k2)
	}

	// 3. Hash of instructions + firstInputText when both are empty
	k3 := DeriveSessionKey("", "", "instr-abc", "input-text-def")
	if k3 == "" {
		t.Fatalf("expected non-empty hash key")
	}
	// Identical instructions and first text produce identical hash
	k3Repeat := DeriveSessionKey("", "", "instr-abc", "input-text-def")
	if k3 != k3Repeat {
		t.Fatalf("expected deterministic hash key, got %s vs %s", k3, k3Repeat)
	}

	// Different text produces different hash
	k4 := DeriveSessionKey("", "", "instr-abc", "different-text")
	if k3 == k4 {
		t.Fatalf("expected different hash for different input text")
	}
}

func TestSessionStore_ConcurrentAccessRace(t *testing.T) {
	store := NewSessionStore(100*time.Millisecond, 20)
	var wg sync.WaitGroup

	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", id%10)
			for j := 0; j < 50; j++ {
				store.Set(key, fmt.Sprintf("target-%d", id))
				store.Get(key)
			}
		}(i)
	}

	wg.Wait()
}
