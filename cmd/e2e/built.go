package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/stack"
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
var builtDraftKeys = map[string]bool{"agent_id": true, "label": true, "cards": true, "openings_digest": true, "replaces": true}

// replacesChecked is why the app wouldn't sign a built body's replaces, or nil: when it has one, exactly {draft,
// version}, both strings, naming the approval card's own draft at the version the owner was shown. KIFF decides whether
// the replace counts; the app only refuses to sign one that points elsewhere.
func replacesChecked(body map[string]any, draft, version string) error {
	raw, ok := body["replaces"]
	if !ok {
		return nil
	}
	rp, ok := raw.(map[string]any)
	if !ok || len(rp) != 2 {
		return errors.New("replaces isn't {draft, version}")
	}
	d, dok := rp["draft"].(string)
	v, vok := rp["version"].(string)
	switch {
	case !dok || !vok:
		return errors.New("replaces isn't {draft, version}, both text")
	case d != draft:
		return errors.New("replaces names another draft than the card's")
	case v != version:
		return errors.New("replaces names another version than the one the owner was shown")
	}
	return nil
}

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
func (t *test) confirmBuiltSet(ctx context.Context, ask builtAsk, agent string) (string, error) {
	created, err := createBuilt(ctx, t.kiff, ask, agent)
	if err != nil {
		return "", fmt.Errorf("the built set: %w", err)
	}
	built, _ := created["id"].(string)
	version, _ := created["version"].(string)
	t.out.hide(built, "<a draft>")
	// Discarded at cleanup, confirmed or not: no confirmed draft is left unclaimed on the test account.
	t.builtDrafts = append(t.builtDrafts, built)
	if created["status"] == "confirmed" {
		t.keepConfirmed(built, created)
		return built, nil
	}
	return built, t.confirmDraft(ctx, built, version)
}

// testTap is tafs cloud's test-only tap (kiff/tafs: served to the test accounts its config names alone, 404 to any
// other): Approve's ask, with the card's conversation as /check reads it, then the report of what came of it, both
// decided by the same code as the app's tap. The bench's Coach runs in its own runner, so tafs cloud's real tap,
// which reads the card from its own chat, can't hold it.
const testTap = "/v1/test/approval"

// tapDecision is the test tap's answer: Coach's words, the card out of date, or an ask to sign.
type tapDecision struct {
	Outcome string  `json:"outcome"`
	Answer  string  `json:"answer"`
	Note    string  `json:"note"`
	Ask     *tapAsk `json:"ask"`
}

// tapAsk is a built step's ask (kiff/tafs approval.ts Signing): KIFF's draft route and the body tafs cloud built,
// which the app signs (kiff.request.v1) and sends as given, and KIFF's preview of exactly that body, all it shows.
type tapAsk struct {
	ID      string `json:"id"`
	Step    string `json:"step"`
	Scheme  string `json:"scheme"`
	Request *struct {
		ID     string         `json:"id"`
		Method string         `json:"method"`
		Path   string         `json:"path"`
		Body   map[string]any `json:"body"`
	} `json:"request"`
	Preview *struct {
		Cards []json.RawMessage `json:"cards"`
	} `json:"preview"`
}

// tapBuilt is Approve tapped on a card whose Cards tafs cloud built, through its test-only tap: the ask; the app's
// own checks of what it would sign (tapBuiltAsk, then createBuilt's builtChecked); KIFF's create in the phone's place,
// keeping KIFF's "confirmed" (confirmBuiltSet); and the report of KIFF's draft, signed as the app signs it. It returns
// what tafs cloud answers Coach. On the test stack alone, with the test account's own phone key: a run aimed at
// production stops here, before anything is asked or signed.
func (t *test) tapBuilt(ctx context.Context, c component, agent string) (string, error) {
	if t.cfg.stackName != "test" || stack.OnProduction(t.cfg.cloud) {
		return "", errors.New("a built set is tapped on the test stack alone (E2E_STACK=test, tafs cloud off production): nothing asked or signed")
	}
	version, err := t.draftVersion(ctx, c.Draft)
	if err != nil {
		return "", err
	}
	body := map[string]any{"component": c.ID, "grant": c.Grant, "draft": c.Draft, "shown_draft": version, "can": t.canFor(ctx, c.Grant)}
	if g, err := t.phone.Grant(ctx, c.Grant); err == nil && g.Digest != "" {
		body["shown_digest"] = g.Digest
	}
	// The test tap reads the card from the conversation the caller shows, as /check does: with no chat of the card's,
	// there's nothing for it to read, and nothing is asked.
	conversation, err := t.checkConversation(ctx)
	if err != nil {
		return "", err
	}
	if len(conversation) == 0 {
		return "", errors.New("the card's chat isn't read here, so tafs cloud's test tap has no card to read: nothing asked or signed")
	}
	body["conversation"] = conversation
	d, err := t.tap(ctx, testTap, body, false)
	if err != nil {
		return "", fmt.Errorf("tafs cloud's test tap: %w", err)
	}
	switch d.Outcome {
	case "answered":
		return d.Answer, nil
	case "read_again":
		return "", fmt.Errorf("tafs cloud's test tap says the card is out of date: %s", d.Note)
	case "sign":
	default:
		return "", fmt.Errorf("tafs cloud's test tap answered %q", d.Outcome)
	}
	ask, err := tapBuiltAsk(d.Ask)
	if err != nil {
		return "", err
	}
	// The app's own check, before anything is signed, the report included: an ask it wouldn't sign is refused unsigned.
	// A failure after signing (KIFF's) is reported as failed, as the app reports it.
	if err := builtChecked(ask, agent); err != nil {
		return "", fmt.Errorf("the built set: %w: nothing signed", err)
	}
	if err := replacesChecked(ask.Body, c.Draft, version); err != nil {
		return "", fmt.Errorf("the built set: %w: nothing signed", err)
	}
	// The report names the card, which tafs cloud keys the ask by.
	report := map[string]any{"component": c.ID}
	built, made := t.confirmBuiltSet(ctx, ask, agent)
	if made != nil {
		report["result"], report["why"] = "failed", scrubWhy(made.Error())
	} else {
		// KIFF's own draft id, the only thing tafs cloud approves on (it reads KIFF's record of it).
		report["result"], report["draft"] = "confirmed", built
	}
	r, err := t.tap(ctx, testTap+"/"+url.PathEscape(d.Ask.ID), report, true)
	if made != nil || err != nil {
		return "", errors.Join(made, err)
	}
	if r.Outcome != "answered" {
		return "", fmt.Errorf("tafs cloud's test tap answered the report %q", r.Outcome)
	}
	return r.Answer, nil
}

// tapBuiltAsk is the ask's built set, or why the app wouldn't sign it: a built_cards step, KIFF's request scheme, its
// draft request, and KIFF's preview wording every Card it carries. The body is checked further, and sent as given, by
// createBuilt; nothing is added to it or changed.
func tapBuiltAsk(a *tapAsk) (builtAsk, error) {
	switch {
	case a == nil || a.ID == "":
		return builtAsk{}, errors.New("tafs cloud asked for a signature and named no ask: nothing signed")
	case a.Step != "built_cards":
		return builtAsk{}, fmt.Errorf("the ask's step is %q, not a built set's: nothing signed", a.Step)
	case a.Scheme != "kiff.request.v1":
		return builtAsk{}, errors.New("the built set isn't signed as KIFF's request: nothing signed")
	case a.Request == nil || a.Request.ID != "draft":
		return builtAsk{}, errors.New("the ask holds no draft request: nothing signed")
	}
	cards, _ := a.Request.Body["cards"].([]any)
	if a.Preview == nil || len(cards) == 0 || len(a.Preview.Cards) != len(cards) {
		return builtAsk{}, errors.New("KIFF's preview doesn't word every Card of the built set: nothing signed")
	}
	return builtAsk{Method: a.Request.Method, Path: a.Request.Path, Body: a.Request.Body}, nil
}

// tap is one call to the test tap, as the app calls the real one: the owner's session, the phone's signed read of its
// grants, and for a report KIFF's setup-call signature over it with the phone's own key.
func (t *test) tap(ctx context.Context, path string, body map[string]any, report bool) (tapDecision, error) {
	proof, err := t.phone.GrantsProof(ctx)
	if err != nil {
		return tapDecision{}, err
	}
	cl := &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: func(req *http.Request, raw []byte) {
		req.Header.Set("Authorization", "Bearer "+t.cfg.session)
		if report {
			req.Header.Set("KIFF-Device-Signature", deviceSignature(t.pk, t.tenant, req, raw, time.Now()))
		}
	}}
	a, err := cl.DoWith(ctx, http.MethodPost, path, body, http.Header{"Planque-Device-Signature": {proof}})
	if err != nil {
		return tapDecision{}, err
	}
	if err := a.Err(); err != nil {
		return tapDecision{}, err
	}
	var d tapDecision
	if err := json.Unmarshal([]byte(a.Raw), &d); err != nil {
		return tapDecision{}, fmt.Errorf("tafs cloud's answer: %w", err)
	}
	if d.Ask != nil {
		t.out.hide(d.Ask.ID, "<an ask>")
	}
	return d, nil
}
