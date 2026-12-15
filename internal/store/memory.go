package store

import (
	"context"
	"sort"
	"sync"
	"time"
)

// MemoryStore is the in-memory Store for tests and no-DB local runs.
// Data dies with the process; main logs a loud warning when it's used.
type MemoryStore struct {
	mu     sync.Mutex
	keys   map[int64]*APIKey
	byHash map[string]int64
	routes map[string]*Route
	logs   []LogEntry
	cache  map[string]*CacheEntry
	nextID int64
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		keys:   map[int64]*APIKey{},
		byHash: map[string]int64{},
		routes: map[string]*Route{},
		cache:  map[string]*CacheEntry{},
		nextID: 1,
	}
}

func (m *MemoryStore) CreateKey(_ context.Context, k *APIKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *k
	cp.ID = m.nextID
	m.nextID++
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now()
	}
	m.keys[cp.ID] = &cp
	m.byHash[cp.KeyHash] = cp.ID
	*k = cp
	return nil
}

func (m *MemoryStore) GetKeyByHash(_ context.Context, hash string) (*APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byHash[hash]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *m.keys[id]
	return &cp, nil
}

func (m *MemoryStore) ListKeys(_ context.Context) ([]APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]APIKey, 0, len(m.keys))
	for _, k := range m.keys {
		out = append(out, *k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *MemoryStore) RevokeKey(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[id]
	if !ok {
		return ErrNotFound
	}
	now := time.Now()
	k.RevokedAt = &now
	return nil
}

func (m *MemoryStore) GetRoute(_ context.Context, name string) (*Route, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.routes[name]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *r
	return &cp, nil
}

func (m *MemoryStore) ListRoutes(_ context.Context) ([]Route, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Route, 0, len(m.routes))
	for _, r := range m.routes {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MemoryStore) UpsertRoute(_ context.Context, r *Route) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *r
	m.routes[cp.Name] = &cp
	return nil
}

func (m *MemoryStore) WriteLog(_ context.Context, e *LogEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *e
	cp.ID = m.nextID
	m.nextID++
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now()
	}
	m.logs = append(m.logs, cp)
	*e = cp
	return nil
}

func (m *MemoryStore) MonthTokens(_ context.Context, apiKeyID int64, since time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var total int64
	for _, e := range m.logs {
		if e.APIKeyID == apiKeyID && !e.CreatedAt.Before(since) {
			total += int64(e.PromptTokens + e.CompletionTokens)
		}
	}
	return total, nil
}

func (m *MemoryStore) RecentLogs(_ context.Context, limit int) ([]LogEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]LogEntry, 0, len(m.logs))
	for i := len(m.logs) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.logs[i])
	}
	return out, nil
}

func (m *MemoryStore) Dashboard(_ context.Context, dayStart time.Time) (*Dashboard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := &Dashboard{}
	byRoute := map[string]*SpendRow{}
	byProvider := map[string]*SpendRow{}
	add := func(m map[string]*SpendRow, name string, e LogEntry) {
		row, ok := m[name]
		if !ok {
			row = &SpendRow{Name: name}
			m[name] = row
		}
		row.Requests++
		row.Tokens += int64(e.PromptTokens + e.CompletionTokens)
		row.EstSpend += e.EstimatedCostUSD
	}
	for _, e := range m.logs {
		if e.CreatedAt.Before(dayStart) {
			continue
		}
		d.RequestsToday++
		d.TokensToday += int64(e.PromptTokens + e.CompletionTokens)
		d.EstSpendToday += e.EstimatedCostUSD
		if e.Status == "error" {
			d.ErrorsToday++
		}
		if e.CacheHit {
			d.CacheHitsToday++
		}
		add(byRoute, e.Route, e)
		add(byProvider, e.Provider, e)
	}
	for _, r := range byRoute {
		d.SpendByRoute = append(d.SpendByRoute, *r)
	}
	for _, r := range byProvider {
		d.SpendByProvider = append(d.SpendByProvider, *r)
	}
	sortSpend(d.SpendByRoute)
	sortSpend(d.SpendByProvider)
	return d, nil
}

func sortSpend(rows []SpendRow) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].EstSpend > rows[j].EstSpend })
}

func (m *MemoryStore) GetCache(_ context.Context, route, cacheKey string) (*CacheEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.cache[route+"\x00"+cacheKey]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *e
	return &cp, nil
}

func (m *MemoryStore) PutCache(_ context.Context, e *CacheEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *e
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now()
	}
	m.cache[cp.Route+"\x00"+cp.CacheKey] = &cp
	return nil
}
