package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// builtAsk is the built set an approval hands the owner's app to sign (kiff/tafs approval.ts, the built_cards step):
// KIFF's draft route and the body tafs cloud built from the agreed rules, which the app sends as given.
type builtAsk struct {
	Method string
	Path   string
	Body   map[string]any
}

// builtDraftKeys are the only keys a built draft may carry, as the app's own check allows (kiff/tafs SignCheck.draft):
// a draft's, and KIFF's openings digest, which tafs cloud puts beside the Cards (signedDraft) so KIFF refuses at submit
// a set whose openings changed since they were previewed.
var builtDraftKeys = map[string]bool{"agent_id": true, "label": true, "cards": true, "openings_digest": true}

// builtChecked is why the app wouldn't sign ask for the card whose draft is agent's, or nil: KIFF's draft route
// alone, a draft's keys alone, and that agent at the top and on every Card. The app is the last check, so the bench is.
func builtChecked(ask builtAsk, agent string) error {
	if ask.Method != http.MethodPost || ask.Path != "/v1/me/agent-drafts" {
		return fmt.Errorf("the built set asks %s %s, not KIFF's draft route", ask.Method, ask.Path)
	}
	for k := range ask.Body {
		if !builtDraftKeys[k] {
			return fmt.Errorf("the built draft carries %q, which a draft doesn't", k)
		}
	}
	if a, _ := ask.Body["agent_id"].(string); agent == "" || a != agent {
		return fmt.Errorf("the built draft is for agent %q, not the card's", a)
	}
	cards, _ := ask.Body["cards"].([]any)
	if len(cards) == 0 {
		return errors.New("the built draft has no Card")
	}
	for i, c := range cards {
		m, _ := c.(map[string]any)
		if s, _ := m["subject"].(string); s != agent {
			return fmt.Errorf("the built draft's Card %d is for %q, not the card's agent", i, s)
		}
	}
	return nil
}

// previewWorded is why KIFF's own preview of a built draft of n Cards isn't what the app shows, or nil: KIFF's title,
// and every Card with its lines. The app shows nothing else, and signs nothing it can't show.
func previewWorded(p map[string]any, n int) error {
	if t, _ := p["card_title"].(string); strings.TrimSpace(t) == "" {
		return errors.New("KIFF's preview of the built draft has no card_title")
	}
	cards, _ := p["cards"].([]any)
	if len(cards) != n {
		return fmt.Errorf("KIFF's preview words %d Cards of the built draft's %d", len(cards), n)
	}
	for i, c := range cards {
		m, _ := c.(map[string]any)
		if lines, _ := m["lines"].([]any); len(lines) == 0 {
			return fmt.Errorf("KIFF's preview leaves the built draft's Card %d unworded", i)
		}
	}
	return nil
}

// createBuilt does what the owner's app does with a built set before it signs: checks it (builtChecked), asks KIFF's
// own preview of exactly that body (previewWorded), and only then creates the draft. It answers the draft's id and
// KIFF's answer to the create: its id and version, and its status, "confirmed" when KIFF took the set as confirmed at
// once (a body carrying the openings digest KIFF previewed, as tafs cloud signs it), which the caller then confirms no
// second time. Nothing is created when a check fails.
func createBuilt(ctx context.Context, kiffc *client, ask builtAsk, agent string) (map[string]any, error) {
	if err := builtChecked(ask, agent); err != nil {
		return nil, err
	}
	cards, _ := ask.Body["cards"].([]any)
	p, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/preview", ask.Body)
	if err != nil || p.Err() != nil {
		return nil, fmt.Errorf("KIFF's preview of the built draft: %v %v", err, p.Err())
	}
	if err := previewWorded(p.Body, len(cards)); err != nil {
		return nil, err
	}
	d, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", ask.Body)
	if err != nil || d.Err() != nil {
		return nil, fmt.Errorf("creating the built draft: %v %v", err, d.Err())
	}
	// What mints the draft's key is dropped before anything reads the answer: nothing on the bench claims a built
	// draft, so neither its secret nor a seal of it is kept, logged or written (cleanup discards the draft).
	delete(d.Body, "claim_secret")
	delete(d.Body, "sealed_claim")
	if id, _ := d.Body["id"].(string); id == "" {
		return nil, errors.New("KIFF created the built draft with no id")
	}
	return d.Body, nil
}

// builtFrom is the built set a check answered, or nil: a built step (built_cards, or a combined step carrying the
// built set in place of Coach's draft) with KIFF's draft request. Its preview isn't taken: the bench asks KIFF's own.
func builtFrom(body map[string]any) *builtAsk {
	step, _ := body["step"].(string)
	req, _ := body["request"].(map[string]any)
	if req == nil || !strings.HasPrefix(step, "built_") && step != "tools_and_cards" && step != "key_and_cards" {
		return nil
	}
	ask := builtAsk{}
	ask.Method, _ = req["method"].(string)
	ask.Path, _ = req["path"].(string)
	ask.Body, _ = req["body"].(map[string]any)
	return &ask
}

// confirmBuiltSet is what approve does with a built set: creates it (createBuilt) and, as the owner's app does
// (cardsTogether), keeps it when KIFF took it as confirmed at once, a body carrying the openings it previewed, or
// confirms it otherwise. Never a second confirm (bench 50613035915: one answered 409, "already confirmed").
func (t *test) confirmBuiltSet(ctx context.Context, ask builtAsk, agent string) error {
	created, err := createBuilt(ctx, t.kiff, ask, agent)
	if err != nil {
		return fmt.Errorf("the built set: %w", err)
	}
	built, _ := created["id"].(string)
	version, _ := created["version"].(string)
	t.out.hide(built, "<a draft>")
	// Discarded at cleanup, confirmed or not: no confirmed draft is left unclaimed on the test account.
	t.builtDrafts = append(t.builtDrafts, built)
	if created["status"] == "confirmed" {
		t.keepConfirmed(built, created)
		return nil
	}
	return t.confirmDraft(ctx, built, version)
}
