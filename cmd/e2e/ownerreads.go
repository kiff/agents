package main

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// The owner's "it only reads", in the setup's one approval (the owner's row 7
// B; kiff/cloud draft_kinds.go): KIFF holds a tool no rule knows as
// irreversible, and where its vendor marks it read-only, KIFF's view of the
// draft offers the person a read floor on its grant (kind_floor "read",
// gateway PersonMaySayRead). The app shows that pick, and the person who knows
// the tool only reads signs it on the draft's confirm: kinds, by action, and
// kinds_said, the digest of the "You said…" lines KIFF's preview with those
// picks answered, by Card. Without it, a setup that needs such a tool (Stripe's
// describing read, stripe_api_details) stops at mandate_category_closed on
// every call, and the Eval's test owner, who never said it, could never finish
// a setup the app's person can (Eval 49164030356).
//
// The test owner picks read only where KIFF's view offers it, never on a tool
// KIFF classes read already, and confirms with the digest of the preview read
// with exactly those picks, at the version confirmed. KIFF still holds every
// pick to the floor and the digest, and a call naming an amount or a currency
// is money whatever was signed: the harness lowers nothing KIFF wouldn't let a
// person lower.

// confirmBody is the body every confirm of a draft sends at version: the
// version, and the owner's "it only reads" where KIFF offers it
// (ownerReadPicks). confirmed records the picks once KIFF confirms.
func (t *test) confirmBody(ctx context.Context, draft, version string) (body map[string]any, confirmed func(), err error) {
	body = map[string]any{"version": version}
	kinds, said, err := t.ownerReadPicks(ctx, draft, version)
	if err != nil {
		return nil, nil, err
	}
	if len(kinds) == 0 {
		return body, func() {}, nil
	}
	body["kinds"], body["kinds_said"] = kinds, said
	return body, func() {
		picked := slices.Sorted(maps.Keys(kinds))
		t.ownerReads = append(t.ownerReads, picked...)
		t.logf("the owner said only reads, where KIFF offered it: %s", strings.Join(picked, ", "))
	}, nil
}

// keepView keeps view as KIFF's latest view of draft, for the owner's picks.
func (t *test) keepView(draft string, view map[string]any) {
	if t.draftViews == nil {
		t.draftViews = map[string]map[string]any{}
	}
	t.draftViews[draft] = view
}

// ownerReadPicks are the kinds and kinds_said the owner confirms draft with
// at version: none when KIFF's latest view of the draft offers no read floor
// (then nothing more is asked of KIFF). Where it offers one, KIFF's preview
// with the picks is read for its kinds_said; a preview at another version, or
// one with no digest for the picks, fails the step unconfirmed.
func (t *test) ownerReadPicks(ctx context.Context, draft, version string) (kinds, said map[string]string, err error) {
	kinds = offeredReads(t.draftViews[draft])
	if len(kinds) == 0 {
		return nil, nil, nil
	}
	q := url.Values{}
	for _, action := range slices.Sorted(maps.Keys(kinds)) {
		q.Add("kind", action+":read")
	}
	p, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/agent-drafts/"+url.PathEscape(draft)+"?"+q.Encode(), nil)
	if err != nil || p.Err() != nil {
		return nil, nil, fmt.Errorf("reading the draft %s with the owner's picks: %v %v", draft, err, p.Err())
	}
	if v, _ := p.Body["version"].(string); v != version {
		return nil, nil, fmt.Errorf("the draft %s's preview with the owner's picks is at version %q, not the %q confirmed: not confirmed", draft, v, version)
	}
	said = map[string]string{}
	for _, card := range jsonList(p.Body["cards"]) {
		id, _ := card["id"].(string)
		digest, _ := card["kinds_said"].(string)
		if id != "" && digest != "" {
			said[id] = digest
		}
	}
	if len(said) == 0 {
		return nil, nil, fmt.Errorf("the draft %s's preview with the owner's picks gave no kinds_said: not confirmed", draft)
	}
	return kinds, said, nil
}

// offeredReads are the actions KIFF's view of a draft offers the person a read
// on: a grant whose kind_floor is "read" and whose tool_class isn't read
// already, and, where KIFF marks it, one it says no rule knows (kind_unknown,
// the mark the apps draw "not known" from). Nothing else is ever picked.
func offeredReads(view map[string]any) map[string]string {
	kinds := map[string]string{}
	for _, card := range jsonList(view["cards"]) {
		for _, g := range jsonList(card["grants"]) {
			action, _ := g["action"].(string)
			floor, _ := g["kind_floor"].(string)
			class, _ := g["tool_class"].(string)
			unknown, marked := g["kind_unknown"].(bool)
			if marked && !unknown {
				continue
			}
			if action != "" && floor == "read" && class != "" && class != "read" {
				kinds[action] = "read"
			}
		}
	}
	return kinds
}

// jsonList is v's objects, where v is a JSON array of them: anything else in
// it is skipped.
func jsonList(v any) []map[string]any {
	items, _ := v.([]any)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// draftVersion is the version KIFF shows for draft now: the one an
// approval is asked at, as an app sends the version it read.
func (t *test) draftVersion(ctx context.Context, draft string) (string, error) {
	d, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/agent-drafts/"+url.PathEscape(draft), nil)
	if err != nil || d.Err() != nil {
		return "", fmt.Errorf("reading the draft %s: %v %v", draft, err, d.Err())
	}
	version, _ := d.Body["version"].(string)
	t.keepView(draft, d.Body)
	return version, nil
}
