package memory

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/kiff/agents/exports"
)

// Exports is an exports.Store held in memory.
type Exports struct {
	mu sync.Mutex
	e  map[[2]string]exports.Export // by tenant, id
}

// NewExports returns an empty exports store.
func NewExports() *Exports { return &Exports{e: map[[2]string]exports.Export{}} }

var (
	_ exports.Store = (*Exports)(nil)
	_ exports.Blobs = (*Blobs)(nil)
)

// Create stores e.
func (s *Exports) Create(_ context.Context, e exports.Export) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.e[[2]string{e.Tenant, e.ID}]; ok {
		return fmt.Errorf("memory: export %s exists", e.ID)
	}
	s.e[[2]string{e.Tenant, e.ID}] = e
	return nil
}

// Get reads one.
func (s *Exports) Get(_ context.Context, tenant, id string) (exports.Export, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.e[[2]string{tenant, id}]
	if !ok {
		return exports.Export{}, exports.ErrNotFound
	}
	return e, nil
}

// List lists the tenant's.
func (s *Exports) List(_ context.Context, tenant string) ([]exports.Export, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []exports.Export
	for k, e := range s.e {
		if k[0] == tenant {
			out = append(out, e)
		}
	}
	return out, nil
}

// Due lists what is due by now, oldest first.
func (s *Exports) Due(_ context.Context, now time.Time, limit int) ([]exports.Export, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []exports.Export
	for _, e := range s.e {
		if !e.Expires.After(now) {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(x, y exports.Export) int { return x.Expires.Compare(y.Expires) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Delete removes one.
func (s *Exports) Delete(_ context.Context, tenant, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.e, [2]string{tenant, id})
	return nil
}
