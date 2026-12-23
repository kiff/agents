package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// weeklySwept reports whether an agent is one an earlier weekly proof of family left: named proof-weekly-<family>-…,
// never Setup's agent or a person's taf.
func weeklySwept(family, agent, setup string) bool {
	return agent != "" && agent != setup && strings.HasPrefix(agent, "proof-weekly-"+family+"-")
}

// sweepWeekly takes away what weekly proofs of a family made: the grants the
// setup agent asked for proof-weekly-<family>- agents, and those agents, and
// nothing else.
func sweepWeekly(ctx context.Context, t *test, family string) (int, error) {
	if t.cfg.setupKey == "" {
		return 0, errors.New("no setup key to list the asked grants")
	}
	n := 0
	gs, err := t.askedGrants(ctx)
	if err != nil {
		return 0, err
	}
	for _, g := range gs {
		if !weeklySwept(family, g.Agent, "") {
			continue
		}
		t.out.hide(g.ID, "<a grant>")
		if err := t.phone.Disconnect(ctx, g.ID); err != nil {
			return n, fmt.Errorf("disconnecting an earlier proof's grant: %w", err)
		}
		n++
	}
	there, setup, err := testaccount.PhoneAccess(ctx, t.kiff)
	if err != nil {
		return n, err
	}
	var left []string
	for a := range there {
		if weeklySwept(family, a, setup) {
			left = append(left, a)
		}
	}
	if len(left) > 0 {
		c, err := testaccount.Sweep(ctx, t.kiff, left)
		if err != nil {
			return n, err
		}
		n += len(left) - c.Left()
	}
	return n, nil
}
