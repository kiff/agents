package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/kiff/agents/eval/bench"
	"github.com/kiff/agents/registry"
)

// benchImprove is a benchmark task that improves another (its After): that
// task's setup made the taf; the owner asks for this task's brief as tafs
// cloud starts an improvement (kiff/tafs improve.ts: "[improve taf …]", its
// name and job, and its Cards as KIFF holds them), answers Setup's cards as in
// the improve case, then switches to the version Setup drafted, confirming its
// Card once. The task is graded on the Cards KIFF holds after the switch.
func (t *test) benchImprove(ctx context.Context, tafID string, task bench.Task) error {
	facts, ok := benchFacts(task.App, t.cfg.vendor)
	if !ok || len(facts) < 2 {
		return fmt.Errorf("no owner's facts for %s to improve the taf with", task.App)
	}
	tafsID := "taf-e2e" + strings.ReplaceAll(t.run, "-", "")
	cards, err := t.heldCards(ctx, tafID)
	if err != nil {
		return err
	}
	if len(cards) == 0 {
		return errors.New("the taf holds no active Card to improve")
	}
	before := map[string]bool{}
	for _, c := range cards {
		before[c["id"].(string)] = true
	}
	// Whatever comes of it, every Card the taf then holds is revoked at clean-up, those the switch added
	// included: confirming the version issues them under the draft, not the setup's confirm.
	defer t.keepHeldCards(ctx, tafID)
	fmt.Fprintln(t.cfg.log, "== improving the taf, as the task asks")
	connections := len(t.grants)
	first := improveOpening(tafsID, tafID, t.tafName, t.tafJob, cards, task.Brief)
	result, err := t.improveChat(ctx, first, facts[1], tafID, tafsID)
	if err != nil {
		return err
	}
	if err := sameConnections(connections, len(t.grants)); err != nil {
		return err
	}
	draft := result.Draft
	t.out.hide(draft, "<a draft>")
	d, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/agent-drafts/"+draft, nil)
	if err != nil || d.Err() != nil {
		return fmt.Errorf("reading the version's draft: %v %v", err, d.Err())
	}
	if d.Body["agent_id"] != tafID || d.Body["status"] != "draft" {
		return fmt.Errorf("the version's draft is for %v and %v; want this taf's agent, waiting", d.Body["agent_id"], d.Body["status"])
	}
	if !revisesOne(asList(d.Body["cards"]), before) {
		return errors.New("Setup's draft revises none of the taf's Cards: it made new ones instead of changing them")
	}
	def, err := t.tafDefinition(tafID)
	if err != nil {
		return err
	}
	n, err := putVersion(ctx, t.agents, def, registry.Version{Note: result.Note, By: "setup", Draft: draft})
	if err != nil {
		return err
	}
	if err := t.answerResult(ctx, fmt.Sprintf(`{"version":%d}`, n)); err != nil {
		return err
	}
	return t.switchVersion(ctx, tafID, n, draft, d.Body)
}

// benchBeforeOf is the task a task improves (its After), from the same set:
// one that isn't there starts nothing, never a setup from the task's own brief.
func benchBeforeOf(task bench.Task, file string) (*bench.Task, error) {
	before, err := benchTaskIn(task.After, file)
	if err != nil {
		return nil, fmt.Errorf("-bench %s improves %s, which isn't in its set (nothing spent): %w", task.ID, task.After, err)
	}
	return &before, nil
}

// keepHeldCards adds each Card the taf holds now to the ones clean-up revokes.
func (t *test) keepHeldCards(ctx context.Context, tafID string) {
	cards, err := t.heldCards(ctx, tafID)
	if err != nil {
		t.logf("reading the taf's Cards for clean-up: %v", err)
		return
	}
	for _, c := range cards {
		if id, _ := c["id"].(string); id != "" && !slices.Contains(t.cardIDs, id) {
			t.cardIDs = append(t.cardIDs, id)
		}
	}
}

// benchAfterGrade is how a task that improves another is graded, in order: an
// improvement that broke is that, never the earlier task's Cards; else the
// Cards as served after it, or the error reading them.
func benchAfterGrade(improved error, served []map[string]any, read error, grade func([]map[string]any) bench.Trial) bench.Trial {
	switch {
	case improved != nil:
		return bench.Trial{Ran: true, Err: "the improvement: " + improved.Error()}
	case read != nil:
		return bench.Trial{Ran: true, Err: read.Error()}
	}
	return grade(served)
}

// revisesOne: a draft's cards revise at least one of the taf's Cards, by id.
func revisesOne(cards []map[string]any, held map[string]bool) bool {
	for _, c := range cards {
		if id, _ := c["revises"].(string); held[id] {
			return true
		}
	}
	return false
}

// improveOpening is the first message of an improvement, as tafs cloud opens
// it (kiff/tafs improve.ts): the taf by its id, name, job and agent; its Cards
// as KIFF holds them, one a line; that it has made no calls; then the owner's
// words. A taf whose name the result didn't give is "the taf". Left out:
// tafs cloud's lines from the rules the owner agreed ("Tools on its Card: …",
// a line a rule), which it reads from its own record of them; this run keeps
// none. The Cards above carry the same tools and figures, as KIFF holds them.
// A taf with no job of a starter's is stored as "custom" (kiff/tafs handler.ts, from_setup), so its
// opening says "Job: custom.", never an empty job from the card Coach showed.
func improveOpening(tafsID, agent, name, job string, cards []map[string]any, says string) string {
	lines := []string{
		"[improve taf " + tafsID + "]",
		"The owner wants to improve this taf, not set up a new one.",
		fmt.Sprintf("Name: %s. Job: %s. Its agent in KIFF: %s.", cmp.Or(name, "the taf"), cmp.Or(job, "custom"), agent),
		"It has no instructions from the owner beyond its job.",
		"Its Cards as KIFF holds them, one a line. To change one, draft it again under the same id; a Card with a new id is a new Card:",
	}
	for _, c := range cards {
		b, _ := json.Marshal(c)
		lines = append(lines, "- "+string(b))
	}
	lines = append(lines, "It has made no calls yet.", "", "The owner says: "+says)
	return strings.Join(lines, "\n")
}

// putVersion is the taf's next version in agents, the taf put there first when it isn't yet: a recipe's taf is
// started from its Cards, never through useTaf, so the runtime's registry didn't hold it, and the improvement
// failed "registry: no such agent" (bench 50594197957, task 25).
func putVersion(ctx context.Context, agents registry.Agents, def registry.Definition, v registry.Version) (int, error) {
	if _, err := agents.Get(ctx, def.Tenant, def.ID); errors.Is(err, registry.ErrNotFound) {
		if err := agents.Put(ctx, def); err != nil {
			return 0, err
		}
	}
	return agents.PutVersion(ctx, def, v)
}
