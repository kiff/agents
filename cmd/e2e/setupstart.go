package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kiff/agents/chat"
)

// Setup's start, as tafs cloud makes it: the e2e drives Setup in kiff/agents
// itself, so it asks tafs cloud for the first message and the skills a
// person's first Setup chat would open with (POST /v1/test/setup-start, a
// test account's own, signed in as its person), and sends that. Whatever tafs
// cloud tells Coach at the start (the connections, the app guides, the item
// tools line, the Card's lines line) reaches the e2e as it reaches a person,
// with nothing copied here.

// cardLinesLine opens the line tafs cloud's start carries where the Card's
// lines are on for the account: the person agrees with the approval's own
// tap on the lines they read, with no separate Agree (tafs cloud's
// card-lines.ts CARD_LINES_LINE).
const cardLinesLine = "The Card's lines are on for this account"

// setupStartAnswer is tafs cloud's answer: the first message, and the skills
// as name@version.
type setupStartAnswer struct {
	Text   string   `json:"text"`
	Skills []string `json:"skills"`
}

// setupStart asks tafs cloud how it would start a Setup chat whose first
// words are text. hasTaf says the account has a taf of its own, which tafs
// cloud can't see from here, since the e2e keeps its tafs in kiff/agents.
func (t *test) setupStart(ctx context.Context, text string, hasTaf bool) (setupStartAnswer, error) {
	cloud := &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: bearerAuth(t.cfg.session)}
	a, err := cloud.Do(ctx, http.MethodPost, "/v1/test/setup-start", map[string]any{"text": text, "has_taf": hasTaf, "agent": "setup"})
	if err != nil {
		return setupStartAnswer{}, fmt.Errorf("tafs cloud's Setup start: not answered: %w", err)
	}
	if a.Err() != nil {
		return setupStartAnswer{}, fmt.Errorf("tafs cloud's Setup start: %d (it answers only a test account tafs cloud names, signed in as its person)", a.Status)
	}
	var s setupStartAnswer
	if json.Unmarshal([]byte(a.Raw), &s) != nil || strings.TrimSpace(s.Text) == "" {
		return setupStartAnswer{}, errors.New("tafs cloud's Setup start: not its shape")
	}
	return s, nil
}

// setupChat is a new Setup chat, not started yet: its first message and skills
// come from tafs cloud at its first send (firstWords).
func (t *test) setupChat(hasTaf bool) *chat.Chat {
	ch := &chat.Chat{Runner: t.rn, Tenant: t.tenant, Agent: "setup"}
	if t.unstarted == nil {
		t.unstarted = map[*chat.Chat]bool{}
	}
	t.unstarted[ch] = hasTaf
	return ch
}

// firstWords is what a chat sends for text: for a Setup chat's first message,
// tafs cloud's start of it, its skills set on the chat; otherwise text.
func (t *test) firstWords(ctx context.Context, ch *chat.Chat, text string) (string, error) {
	hasTaf, unstarted := t.unstarted[ch]
	if !unstarted || ch.Session != "" {
		return text, nil
	}
	start, err := t.setupStart(ctx, text, hasTaf)
	if err != nil {
		return "", err
	}
	ch.Skills = start.Skills
	if strings.Contains(start.Text, cardLinesLine) {
		t.cardLines = true
	}
	delete(t.unstarted, ch)
	return start.Text, nil
}
