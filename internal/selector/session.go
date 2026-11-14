package selector

import (
	"container/list"
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"time"
)

type sessionEntry struct {
	key       string
	target    string
	expiresAt time.Time
}

// SessionStore provides thread-safe in-memory session binding storage with sliding TTL and LRU eviction.
type SessionStore struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	entries    map[string]*list.Element
	lru        *list.List
}

// NewSessionStore creates a new SessionStore.
func NewSessionStore(ttl time.Duration, maxEntries int) *SessionStore {
	if ttl <= 0 {
		ttl = 2 * time.Hour
	}
	if maxEntries <= 0 {
		maxEntries = 10000
	}
	return &SessionStore{
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[string]*list.Element),
		lru:        list.New(),
	}
}

// Get retrieves the target model for a sessionKey, refreshing its sliding TTL on hit.
// Returns target and true if alive, or empty string and false if missing or expired.
func (s *SessionStore) Get(key string) (string, bool) {
	if key == "" {
		return "", false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	elem, ok := s.entries[key]
	if !ok {
		return "", false
	}

	entry := elem.Value.(*sessionEntry)
	now := time.Now()
	if now.After(entry.expiresAt) {
		s.lru.Remove(elem)
		delete(s.entries, key)
		return "", false
	}

	// Refresh sliding TTL on hit
	entry.expiresAt = now.Add(s.ttl)
	s.lru.MoveToFront(elem)
	return entry.target, true
}

// Set binds a sessionKey to a target model, evicting LRU entries if capacity is reached.
func (s *SessionStore) Set(key, target string) {
	if key == "" || target == "" {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()

	if elem, ok := s.entries[key]; ok {
		entry := elem.Value.(*sessionEntry)
		entry.target = target
		entry.expiresAt = now.Add(s.ttl)
		s.lru.MoveToFront(elem)
		return
	}

	// LRU Eviction when at or above capacity
	for s.lru.Len() >= s.maxEntries {
		back := s.lru.Back()
		if back == nil {
			break
		}
		oldEntry := back.Value.(*sessionEntry)
		delete(s.entries, oldEntry.key)
		s.lru.Remove(back)
	}

	newEntry := &sessionEntry{
		key:       key,
		target:    target,
		expiresAt: now.Add(s.ttl),
	}
	elem := s.lru.PushFront(newEntry)
	s.entries[key] = elem
}

// Len returns the current number of active entries in the store.
func (s *SessionStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// FirstInputTextFromSegments extracts the first user segment's text (or falls back
// to the first non-system segment) for deterministic session key hashing.
func FirstInputTextFromSegments(segs []Segment) string {
	for _, s := range segs {
		if s.Tier == TierUser && strings.TrimSpace(s.Text) != "" {
			return strings.TrimSpace(s.Text)
		}
	}
	for _, s := range segs {
		if s.Tier != TierSystem {
			return s.Render()
		}
	}
	if len(segs) > 0 {
		return strings.TrimSpace(segs[0].Text)
	}
	return ""
}

// DeriveSessionKey computes the session key following the precedence order:
// 1. prompt_cache_key (body)
// 2. session_id (header)
// 3. SHA-256 of instructions + text of first input item
func DeriveSessionKey(promptCacheKey, sessionIDHeader, instructions, firstInputText string) string {
	if promptCacheKey != "" {
		return promptCacheKey
	}
	if sessionIDHeader != "" {
		return sessionIDHeader
	}
	h := sha256.Sum256([]byte(instructions + "\x00" + firstInputText))
	return fmt.Sprintf("%x", h)
}

// SelectModelForSession routes a request for an auto alias with session stickiness.
// If the session has an active binding, it returns that binding with reason "session_binding: <target>".
// Otherwise, it classifies across segs, stores the binding if successful, and returns the chosen model.
// If classification fails, no binding is stored and an error is returned.
func (s *DynamicSelector) SelectModelForSession(ctx context.Context, sessionKey string, segs []Segment) (string, string, error) {
	if sessionKey != "" && s.sessionStore != nil {
		if boundTarget, ok := s.sessionStore.Get(sessionKey); ok {
			return boundTarget, fmt.Sprintf("session_binding: %s", boundTarget), nil
		}
	}

	target, reason := s.SelectModelFromSegments(ctx, segs)
	if target == "" {
		return "", reason, fmt.Errorf("dynamic routing failed: %s", reason)
	}

	if sessionKey != "" && s.sessionStore != nil {
		s.sessionStore.Set(sessionKey, target)
	}

	return target, reason, nil
}
