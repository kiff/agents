package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/kiff/agents/chat"
	"github.com/kiff/agents/skill"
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
	body := map[string]any{"text": text, "has_taf": hasTaf, "agent": "setup"}
	// The skills this run's own Setup definition names (-setup, kiff/tafs' setupdef.ts as JSON): tafs cloud refuses a start
	// when they aren't its own, saying both, so a run never grades Setup with another kiff/tafs's skills.
	named, err := t.definitionSkills()
	if err != nil {
		return setupStartAnswer{}, err
	}
	if named != nil {
		body["definition_skills"] = named
	}
	a, err := t.personCloud().Do(ctx, http.MethodPost, "/v1/test/setup-start", body)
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

// definitionSkills are the skills -setup's definition names, as name and
// version; nil with no -setup (a run with no Setup of kiff/tafs' to check).
func (t *test) definitionSkills() ([]skill.Ref, error) {
	if t.cfg.setupDef == "" {
		return nil, nil
	}
	b, err := os.ReadFile(t.cfg.setupDef)
	if err != nil {
		return nil, fmt.Errorf("-setup: %w", err)
	}
	var d struct {
		Skills []skill.Ref `json:"skills"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("-setup: %w", err)
	}
	named := make([]skill.Ref, 0, len(d.Skills))
	for _, s := range d.Skills {
		named = append(named, skill.Ref{Name: s.Name, Version: s.Version})
	}
	return named, nil
}

// personCloud is tafs cloud as the test person's app calls it: their session,
// and their app's language (the owner's), which tafs cloud says to Coach on
// every message.
func (t *test) personCloud() *client {
	session := t.cfg.session
	lang := t.cfg.owner
	return &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: func(req *http.Request, _ []byte) {
		req.Header.Set("Authorization", "Bearer "+session)
		if lang != "" {
			req.Header.Set("Accept-Language", lang)
		}
	}}
}

// setupMessage asks tafs cloud for a later Setup message as it sends a
// person's on (POST /v1/test/setup-message): the person's language line, then
// their words. A Coach with no such line takes its language from what it
// reads (Setup Eval run 8: an English owner answered in Spanish after the
// connect). The chat's session goes with it, so tafs cloud builds the turn as it
// builds a person's in that chat: its notes (a connection it refused there) and
// a changed Buying line, not only the language line.
func (t *test) setupMessage(ctx context.Context, session, text string) (string, error) {
	body := map[string]any{"text": text}
	if session != "" {
		body["session"] = session
	}
	a, err := t.personCloud().Do(ctx, http.MethodPost, "/v1/test/setup-message", body)
	if err != nil {
		return "", fmt.Errorf("tafs cloud's Setup message: not answered: %w", err)
	}
	if a.Err() != nil {
		return "", fmt.Errorf("tafs cloud's Setup message: %d (it answers only a test account tafs cloud names, signed in as its person)", a.Status)
	}
	var m struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(a.Raw), &m) != nil || strings.TrimSpace(m.Text) == "" {
		return "", errors.New("tafs cloud's Setup message: not its shape")
	}
	return m.Text, nil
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
// tafs cloud's start of it, its skills set on the chat; for its later ones,
// tafs cloud's message with the person's language line; otherwise text.
func (t *test) firstWords(ctx context.Context, ch *chat.Chat, text string) (string, error) {
	if t.started[ch] {
		return t.setupMessage(ctx, ch.Session, text)
	}
	hasTaf, unstarted := t.unstarted[ch]
	if !unstarted || ch.Session != "" {
		return text, nil
	}
	start, err := t.setupStart(ctx, text, hasTaf)
	if err != nil {
		return "", err
	}
	ch.Skills = start.Skills
	// What the start loads, per chat, so a skill missing from the start is read in the log before any grade.
	fmt.Fprintf(t.cfg.log, "setup start skills: %d: %s\n", len(start.Skills), cmp.Or(strings.Join(start.Skills, ", "), "none"))
	// Only tafs cloud's own lines, before the owner's words: never the line quoted in what the person wrote.
	if own, _, _ := strings.Cut(start.Text, "\nThe owner says: "); strings.Contains(own, cardLinesLine) {
		t.cardLines = true
	}
	delete(t.unstarted, ch)
	if t.started == nil {
		t.started = map[*chat.Chat]bool{}
	}
	t.started[ch] = true
	return start.Text, nil
}
