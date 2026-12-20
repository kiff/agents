package main

import (
	"context"
	"errors"
	"testing"

	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/store/memory"
)

// A recipe's taf was never put in the runtime's registry, so its improvement failed "registry: no such agent" (bench
// 50594197957, task 25). putVersion puts it first, and keeps an agent already there as it is.
func TestAnImprovementVersionsATafTheRuntimeDidntHold(t *testing.T) {
	ctx := context.Background()
	agents := memory.NewAgents()
	def := registry.Definition{Tenant: "t1", ID: "refunds-x"}
	if _, err := agents.PutVersion(ctx, def, registry.Version{Note: "raise"}); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("the registry versions an agent it doesn't hold: %v", err)
	}
	n, err := putVersion(ctx, agents, def, registry.Version{Note: "raise", By: "setup"})
	if err != nil || n < 1 {
		t.Fatalf("putVersion: %d %v", n, err)
	}
	if m, err := putVersion(ctx, agents, def, registry.Version{Note: "again", By: "setup"}); err != nil || m != n+1 {
		t.Errorf("a second version: %d %v, want %d", m, err, n+1)
	}
}
