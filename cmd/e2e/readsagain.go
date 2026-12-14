package main

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// Setup's reads asked again (planque's re-ask, kiff/cloud setup_reads.go):
// a setup read KIFF refuses as closed on Setup's read Card opens only when the
// owner approves those reads again, in the chat, on the card Coach shows for
// the re-ask. That approve re-issues the Card, and it's where the person who
// knows a read only reads says so: kinds, by tool, and kinds_said, the digest
// of the "You said…" lines KIFF's preview of the Card answered with those
// picks, by the Card's id. A first request's approve takes none: its reads
// aren't in KIFF yet, so KIFF has no class to offer a read on.
//
// As on a draft (ownerreads.go), the test owner picks read only where KIFF's
// preview offers it, and KIFF holds every pick to its floor, its digest and the
// money guard. The approve, picks or none, is signed planque.request.v1 by the
// phone's approval key, never the device key and never in a window: KIFF takes
// a re-ask's approve only from the approval key.

// readsAgainBody is the approve of g's re-ask: its digest, and the owner's
// "it only reads" where KIFF's preview of Setup's read Card offers it, with
// that preview's kinds_said. picked are the tools picked.
func (t *test) readsAgainBody(ctx context.Context, g testaccount.Grant) (body map[string]any, picked []string, err error) {
	ask := g.SetupReadsAsk
	if ask == nil || ask.Digest == "" || len(ask.Tools) == 0 {
		return nil, nil, fmt.Errorf("the grant %s's reads asked again have no digest or no reads", g.ID)
	}
	body = map[string]any{"digest": ask.Digest}
	q := url.Values{"grant": {g.ID}}
	for _, tool := range ask.Tools {
		q.Add("tool", tool)
	}
	view, err := t.setupReadsPreview(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	kinds := offeredReads(cardsOf(view))
	for tool := range kinds {
		if !slices.Contains(ask.Tools, tool) {
			delete(kinds, tool)
		}
	}
	if len(kinds) == 0 {
		return body, nil, nil
	}
	picked = slices.Sorted(maps.Keys(kinds))
	for _, tool := range picked {
		q.Add("kind", tool+":read")
	}
	withPicks, err := t.setupReadsPreview(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	card := setupReadsCard(g.ID)
	said := saidFor(withPicks, card)
	if said == "" {
		return nil, nil, fmt.Errorf("KIFF's preview of %s with the owner's picks gave no kinds_said: not approved", card)
	}
	body["kinds"], body["kinds_said"] = kinds, map[string]string{card: said}
	return body, picked, nil
}

// setupReadsPreview is KIFF's preview of Setup's read Card, as the person's
// session reads it; it issues nothing.
func (t *test) setupReadsPreview(ctx context.Context, q url.Values) (map[string]any, error) {
	p, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/setup-reads/preview?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("KIFF's preview of Setup's read Card: %w", err)
	}
	if err := p.Err(); err != nil {
		return nil, fmt.Errorf("KIFF's preview of Setup's read Card: %w", err)
	}
	return p.Body, nil
}

// setupReadsCard is the id KIFF gives Setup's read Card for a grant's reads
// (kiff/cloud SetupReadsCardID).
func setupReadsCard(grant string) string { return "setup-reads-" + grant }

// cardsOf is a preview as a list of Cards: its cards, or the preview itself
// when it is the one Card.
func cardsOf(view map[string]any) map[string]any {
	if _, ok := view["cards"]; ok {
		return view
	}
	return map[string]any{"cards": []any{view}}
}

// saidFor is the kinds_said a preview gives card: on the Card itself, in a
// map by the Card's id, or on the one Card of a list.
func saidFor(view map[string]any, card string) string {
	switch s := view["kinds_said"].(type) {
	case string:
		if id, _ := view["id"].(string); id == "" || id == card {
			return s
		}
	case map[string]any:
		d, _ := s[card].(string)
		return d
	}
	for _, c := range jsonList(view["cards"]) {
		if id, _ := c["id"].(string); id == card {
			d, _ := c["kinds_said"].(string)
			return d
		}
	}
	return ""
}

// approveReadsAgain is the owner's approve of g's re-ask, with the picks
// readsAgainBody makes: it records them once planque takes the approve.
func (t *test) approveReadsAgain(ctx context.Context, g testaccount.Grant) (string, error) {
	body, picked, err := t.readsAgainBody(ctx, g)
	if err != nil {
		return "", err
	}
	status, err := t.phone.ApproveReads(ctx, g.ID, body)
	if err != nil {
		return "", err
	}
	if len(picked) > 0 {
		t.ownerReads = append(t.ownerReads, picked...)
		t.logf("the owner said only reads on Setup's reads asked again, where KIFF offered it: %s", strings.Join(picked, ", "))
	}
	return status, nil
}
