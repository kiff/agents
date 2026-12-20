package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// builtAsk is the built set an approval hands the owner's app to sign (kiff/tafs approval.ts, the built_cards step):
// KIFF's draft route and the body tafs cloud built from the agreed rules, which the app sends as given.
type builtAsk struct {
	Method string
	Path   string
	Body   map[string]any
}

// builtDraftKeys are the only keys a built draft may carry, as the app's own check allows (kiff/tafs SignCheck.draft).
var builtDraftKeys = map[string]bool{"agent_id": true, "label": true, "cards": true}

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

// confirmBuilt does what the owner's app does with a built set: checks it (builtChecked), asks KIFF's own preview
// of exactly that body (previewWorded), and only then creates the draft and confirms it. It answers the draft's id,
// for the report tafs cloud approves on KIFF's record. Nothing is created when a check fails.
func confirmBuilt(ctx context.Context, kiffc *client, ask builtAsk, agent string) (string, error) {
	if err := builtChecked(ask, agent); err != nil {
		return "", err
	}
	cards, _ := ask.Body["cards"].([]any)
	p, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/preview", ask.Body)
	if err != nil || p.Err() != nil {
		return "", fmt.Errorf("KIFF's preview of the built draft: %v %v", err, p.Err())
	}
	if err := previewWorded(p.Body, len(cards)); err != nil {
		return "", err
	}
	d, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", ask.Body)
	if err != nil || d.Err() != nil {
		return "", fmt.Errorf("creating the built draft: %v %v", err, d.Err())
	}
	id, _ := d.Body["id"].(string)
	version, _ := d.Body["version"].(string)
	if id == "" {
		return "", errors.New("KIFF created the built draft with no id")
	}
	c, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/"+url.PathEscape(id)+"/confirm", map[string]any{"version": version})
	if err != nil || c.Err() != nil {
		return "", fmt.Errorf("confirming the built draft: %v %v", err, c.Err())
	}
	return id, nil
}
