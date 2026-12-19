package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
	n, err := t.agents.PutVersion(ctx, def, registry.Version{Note: result.Note, By: "setup", Draft: draft})
	if err != nil {
		return err
	}
	if err := t.answerResult(ctx, fmt.Sprintf(`{"version":%d}`, n)); err != nil {
		return err
	}
	return t.switchVersion(ctx, tafID, n, draft, d.Body)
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
// words. A taf whose name the result didn't give is "the taf".
func improveOpening(tafsID, agent, name, job string, cards []map[string]any, says string) string {
	lines := []string{
		"[improve taf " + tafsID + "]",
		"The owner wants to improve this taf, not set up a new one.",
		fmt.Sprintf("Name: %s. Job: %s. Its agent in KIFF: %s.", cmp.Or(name, "the taf"), job, agent),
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
