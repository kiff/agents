package main

import (
	"github.com/kiff/agents/cmd/internal/testaccount"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// -card-class is a one-off for the test account's own Cards: one Card in
// force, revised under its own id to open one class on one of its actions
// ({"class": "irreversible"} on close_dispute, say), and nothing else. It
// runs as the owner's phone, in two dispatches:
//
//  1. Without -digest it reads the session's approval mode, builds the
//     revision, and asks KIFF's preview (POST /v1/me/agent-drafts/preview,
//     stored nowhere, confirming nothing) how it reads: the Card as it is now
//     and as it would be, its lines, and the openings digest. It submits
//     nothing. A person reads that before step 2.
//  2. With -digest and -contract, the openings and contract digests step 1
//     printed, it builds and previews again, refuses unless both are the
//     same, then submits the draft with them: KIFF takes exactly what was
//     read, or nothing. It reads the Card back.
//
// It revises only the Cards a yes was asked for, each pinned in
// evalRevisions with its action, class and count total. Another needs a
// change here, reviewed. A pinned raise changes one Card's count total, its
// class already open, from one pinned number to another, and nothing else.
//
// A widening is confirmed only by a signature KIFF counts as the approval
// (kiff/cloud card_widening.go criticallySigned): the phone's approval key,
// on a session held to it (approval_mode "key", with E2E_APPROVAL_KEY, which
// signs the submit: testaccount.ApprovalRules), or its device key alone on a
// session from before approval modes ("device_key"). Any other mode stops
// step 1 before the preview, and a "key" session without E2E_APPROVAL_KEY
// stops before anything is read (testaccount.ApprovalStanding).

// The one revision -card-class makes: the Eval account's close_dispute Card,
// opening its irreversible class, with a count total of 20 calls a day when
// one is added.
const (
	evalCard   = "chargebacks-eval-close-dispute-2"
	evalAction = "close_dispute"
	evalClass  = "irreversible"
)

var evalCount = countTotal{Limit: 20, Window: "calendar_day"}

// evalRaise is the update_dispute Card's count total once raised: a
// Chargebacks run needs 15 of its calls, so a run and a re-run the same day
// need 30, and 40 leaves room for a third attempt.
var evalRaise = countTotal{Limit: 40, Window: "calendar_day"}

// cardRevision is one revision -card-class may make: the Card, the class it
// opens on the action, and the count total beside it (optional: the Card may
// already count, or the revision may add none).
type cardRevision struct {
	card, action, class string
	count               countTotal
	countOptional       bool
	// raiseFrom, above 0, makes it a raise: the Card already opens class on
	// action and holds one count total, of raiseFrom calls a count.Window,
	// and the revision changes that number to count.Limit and nothing else.
	raiseFrom int64
}

// evalRevisions are the revisions a yes was asked for, on the Eval test
// tenant's own Cards only:
//   - 8 Dec: the close_dispute Card opens its irreversible class, with a
//     count total of 20 calls a day when it has none.
//   - 10 Dec: the update_dispute Card opens the irreversible class KIFF gives
//     a write no review proves (kiff/cloud ClassByUnproved), always with the
//     same count total: without one, KIFF asks the owner on each call of an
//     opened unproved write, and an Eval has no owner to answer.
//   - 15 Dec: the update_dispute Card's count total raised from 20 to 40
//     calls a day, its class already open, with nothing else changed.
var evalRevisions = []cardRevision{
	{card: evalCard, action: evalAction, class: evalClass, count: evalCount, countOptional: true},
	{card: "chargebacks-eval-update-dispute-2", action: "update_dispute", class: evalClass, count: evalCount},
	{card: "chargebacks-eval-update-dispute-2", action: "update_dispute", class: evalClass, count: evalRaise, raiseFrom: evalCount.Limit},
}

// pinnedRevision says card, action, class and count are one of
// evalRevisions.
func pinnedRevision(card, action, class string, count countTotal) bool {
	_, ok := pinnedRevisionOf(card, action, class, count)
	return ok
}

// pinnedRevisionOf is the one of evalRevisions that card, action, class and
// count name.
func pinnedRevisionOf(card, action, class string, count countTotal) (cardRevision, bool) {
	for _, r := range evalRevisions {
		if card == r.card && action == r.action && class == r.class && (count == r.count || r.countOptional && count == countTotal{}) {
			return r, true
		}
	}
	return cardRevision{}, false
}

// cardClassModes are what /v1/me says of a session whose signature confirms a
// widening (kiff/cloud auth.ShownApprovalMode): held to an approval key, which
// signs it, or a device key alone.
var cardClassModes = []string{"device_key", "key"}

// draftGrantKeys are the keys of a Card's grant that a draft body takes, as
// KIFF's Card view shows them (kiff/cloud handlers grantsView); the view*
// lists are the keys the Card list adds and a draft never carries: the
// view's own (mandateView, withDraftID), its words (withInForceLines' lines,
// counted, a grant's tool title from withTitles), and each amount's unit
// (withUnits), and each grant's display fields on a Card in force (kiff/cloud
// card_lines.go inForceGrantKeys: its kind, its app and what KIFF does with its
// calls, gate*), none of them signed. A Card's title is kept by KIFF across a
// revision that names none. A key in neither stops the revision: copying a Card it doesn't know
// would change it.
var (
	draftCardKeys      = []string{"id", "domain", "environment", "on_exceed", "valid_from", "valid_until", "location", "grants", "aggregates"}
	draftGrantKeys     = []string{"action", "entity_states", "per_action_max", "resources", "next_steps", "opens", "purchase", "kind", "kind_from"}
	draftAggregateKeys = []string{"quantity", "limit", "window", "per", "measure"}
	viewCardKeys       = []string{"subject", "subjects", "active", "hold_expiry_seconds", "domain_id", "revoked_at", "archived_at", "created_at", "updated_at", "revision", "used", "usage", "title", "draft_id", "lines", "counted", "limits"}
	viewGrantKeys      = []string{"title", "tool_class", "kind_floor", "kind_known", "kind_unknown", "app", "gate", "gate_why", "gate_else", "gate_when", "gate_limit", "gate_from"}
	viewAggregateKeys  = []string{"quantity_of", "room_grants", "origin", "used", "remaining", "unit", "scale"}
	viewPerActionKeys  = []string{"quantity_of", "unit", "scale"}
)

var (
	cardIDShape    = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{2,79}$`)
	actionShape    = regexp.MustCompile(`^[a-z0-9_.:-]{1,80}$`)
	classShape     = regexp.MustCompile(`^[a-z_]{1,40}$`)
	openingsDigest = regexp.MustCompile(`^[A-Za-z0-9_:+/=-]{8,200}$`)
	windowShape    = regexp.MustCompile(`^[a-z_]{1,40}$`)
)

// countTotal is a count total to add beside the opening: KIFF asks the owner
// on each call of an opened irreversible class unless every covering Card
// also holds a count total above 0 over all its calls (kiff/cloud
// mandate.CountedOpening). A limit narrows a Card; it never widens it.
type countTotal struct {
	Limit  int64
	Window string
}

// runCardClass is -card-class, as the owner's phone of the test account.
func runCardClass(ctx context.Context, apiBase string, cfg config, card, action, class string, count countTotal, digest, contract string, readBack bool, out io.Writer) error {
	if !pinnedRevision(card, action, class, count) {
		var named []string
		for _, r := range evalRevisions {
			n := fmt.Sprintf("Card %s, opening %q on %s, with %d calls a %s", r.card, r.class, r.action, r.count.Limit, r.count.Window)
			if r.raiseFrom > 0 {
				n = fmt.Sprintf("Card %s, raising its count total from %d to %d calls a %s (%q already open on %s)", r.card, r.raiseFrom, r.count.Limit, r.count.Window, r.class, r.action)
			}
			if r.countOptional {
				n += " or no count total"
			}
			named = append(named, n)
		}
		return fmt.Errorf("-card-class revises only %s: nothing read or sent", strings.Join(named, "; or "))
	}
	if readBack && (digest != "" || contract != "") {
		return errors.New("-readback reads the Card only: it takes no -digest or -contract")
	}
	if cfg.session == "" || cfg.phone == "" {
		return errors.New("-card-class: E2E_KIFF_SESSION and E2E_PHONE_KEY are required")
	}
	pk, err := testaccount.ParsePhone(cfg.phone)
	if err != nil {
		return err
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	me, err := testaccount.KIFFSession(apiBase, cfg.session, "", pk, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return fmt.Errorf("KIFF didn't take the phone's session: %v %v", err, me.Err())
	}
	tenant, _ := me.Body["tenant_id"].(string)
	// The phone's approval key signs the revision's submit once KIFF holds the session to it; this one-off never
	// registers it (the e2e does), and stops before sending anything if the session needs it and it isn't set.
	approval, err := testaccount.ParseApprovalKey(cfg.approvalKey, pk)
	if err != nil {
		return err
	}
	if err := testaccount.ApprovalStanding(me, approval); err != nil {
		return err
	}
	kiffc := testaccount.KIFFPhone(apiBase, cfg.session, tenant, pk, approval, hc)
	if readBack {
		return cardClassReadBack(ctx, kiffc, card, action, class, count, out)
	}
	return cardClass(ctx, kiffc, card, action, class, count, digest, contract, out)
}

// cardClass is runCardClass on a session already read.
func cardClass(ctx context.Context, kiffc *testaccount.Client, card, action, class string, count countTotal, digest, contract string, out io.Writer) error {
	switch {
	case !cardIDShape.MatchString(card):
		return fmt.Errorf("-card-class: %q isn't a Card id", card)
	case !actionShape.MatchString(action):
		return fmt.Errorf("-tool: %q isn't an action", action)
	case !classShape.MatchString(class):
		return fmt.Errorf("-class: %q isn't a class", class)
	case count.Limit < 0 || count.Limit > 1000 || (count.Limit > 0) != (count.Window != "") || (count.Window != "" && !windowShape.MatchString(count.Window)):
		return errors.New("-count and -window go together: a count of 1 to 1000 calls in a window such as calendar_day")
	case (digest == "") != (contract == ""):
		return errors.New("step 2 takes both -digest and -contract, the openings and contract digests step 1 printed")
	case digest != "" && (!openingsDigest.MatchString(digest) || !openingsDigest.MatchString(contract)):
		return errors.New("-digest, -contract: give the openings and contract digests step 1 printed")
	}
	step := "step 1 (preview, nothing submitted)"
	if digest != "" {
		step = "step 2 (submit with step 1's digests)"
	}
	rev, _ := pinnedRevisionOf(card, action, class, count)
	raise := rev.raiseFrom > 0
	switch {
	case raise:
		fmt.Fprintf(out, "== -card-class %s: %s, raise its count total from %d to %d calls a %s (%q already open on %s)\n", card, step, rev.raiseFrom, count.Limit, count.Window, class, action)
	default:
		fmt.Fprintf(out, "== -card-class %s: %s, open %q on %s\n", card, step, class, action)
		if count.Limit > 0 {
			fmt.Fprintf(out, "and add a count total: %d calls a %s\n", count.Limit, count.Window)
		}
	}

	// Only a session whose device key KIFF counts as the approval goes on.
	me, err := kiffc.Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return fmt.Errorf("reading the session: %v %v", err, me.Err())
	}
	mode, _ := me.Body["approval_mode"].(string)
	fmt.Fprintf(out, "the session's approval_mode: %q\n", mode)
	if !slices.Contains(cardClassModes, mode) {
		return fmt.Errorf("this session can't sign a widening (approval_mode %q, want one of %q): nothing previewed or submitted", mode, cardClassModes)
	}

	before, holder, _, err := cardInForce(ctx, kiffc, card)
	if err != nil {
		return err
	}
	name := shortAgent(holder)
	scrub := func(err error) error {
		if err == nil {
			return nil
		}
		return errors.New(strings.ReplaceAll(err.Error(), holder, name))
	}
	var after map[string]any
	if raise {
		if after, err = withRaisedCount(before, action, class, rev.raiseFrom, count); err != nil {
			return err
		}
		if err := onlyCountRaised(before, after, rev.raiseFrom, count); err != nil {
			return err
		}
	} else {
		if after, err = withOpening(before, action, class, count); err != nil {
			return err
		}
		if err := onlyOpeningAdded(before, after, action, class, count); err != nil {
			return err
		}
	}
	body := map[string]any{"agent_id": holder, "label": "", "cards": []any{after}}
	p, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/preview", body)
	if err != nil || p.Err() != nil {
		return scrub(fmt.Errorf("KIFF's preview: %v %v", err, p.Err()))
	}
	got, _ := p.Body["openings_digest"].(string)
	gotContract, _ := p.Body["contract_digest"].(string)
	if err := previewRevisesOnly(p.Body, card); err != nil {
		return scrub(err)
	}
	shown, _ := json.MarshalIndent(map[string]any{"card_title": p.Body["card_title"], "cards": p.Body["cards"], "revision": p.Body["revision"]}, "", "  ")
	fmt.Fprintf(out, "KIFF's preview of the revision, for taf %s:\n%s\n", name, strings.ReplaceAll(string(shown), holder, name))
	fmt.Fprintf(out, "openings_digest: %s\ncontract_digest: %s\n", got, gotContract)
	if digest == "" {
		fmt.Fprintln(out, "nothing submitted: step 2 is -digest and -contract with the two digests above, once this preview is read")
		return nil
	}
	if got == "" || got != digest {
		return errors.New("the openings digest isn't step 1's: the Card or its openings changed since it was read; nothing submitted")
	}
	if gotContract == "" || gotContract != contract {
		return errors.New("the contract digest isn't step 1's: the Card's terms changed since they were read; nothing submitted")
	}
	body["openings_digest"] = digest
	body["contract_digest"] = contract
	d, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", body)
	if err != nil || d.Err() != nil {
		return scrub(fmt.Errorf("submitting the revision: %v %v", err, d.Err()))
	}
	if d.Body["status"] != "confirmed" {
		return fmt.Errorf("KIFF took the revision as %v, not confirmed: it waits, and nothing is in force", d.Body["status"])
	}
	now, _, _, err := cardInForce(ctx, kiffc, card)
	if err != nil {
		return scrub(fmt.Errorf("the Card after the revision: %w", err))
	}
	if !reflect.DeepEqual(asJSON(withMeasures(now)), asJSON(withMeasures(after))) {
		for _, d := range jsonDiff("card", asJSON(withMeasures(after)), asJSON(withMeasures(now))) {
			fmt.Fprintln(out, strings.ReplaceAll(d, holder, name))
		}
		return fmt.Errorf("the Card in force after the revision isn't the one previewed: the keys above differ")
	}
	if raise {
		fmt.Fprintf(out, "confirmed: Card %s now counts %d calls a %s, raised from %d, and nothing else changed (read back)\n", card, count.Limit, count.Window, rev.raiseFrom)
		return nil
	}
	fmt.Fprintf(out, "confirmed: Card %s now opens %q on %s, and nothing else changed (read back)\n", card, class, action)
	if count.Limit > 0 {
		fmt.Fprintf(out, "with its new count total: %d calls a %s\n", count.Limit, count.Window)
	}
	return nil
}

// cardInForce is the account's Card card, in force and held by one agent, as
// a draft body takes it, its holder, and the Card as KIFF's list shows it.
func cardInForce(ctx context.Context, kiffc *testaccount.Client, card string) (map[string]any, string, map[string]any, error) {
	m, err := kiffc.Do(ctx, http.MethodGet, "/v1/me/mandates", nil)
	if err != nil || m.Err() != nil {
		return nil, "", nil, fmt.Errorf("reading the account's Cards: %v %v", err, m.Err())
	}
	var found []map[string]any
	for _, c := range asList(m.Body["mandates"]) {
		if c["id"] == card {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		return nil, "", nil, fmt.Errorf("the account has %d Cards %s: want one", len(found), card)
	}
	c := found[0]
	holder, _ := c["subject"].(string)
	if holders := asStrings(c["subjects"]); holder == "" || len(holders) > 1 || (len(holders) == 1 && holders[0] != holder) {
		return nil, "", nil, fmt.Errorf("Card %s isn't held by one agent", card)
	}
	if c["active"] != true {
		return nil, "", nil, fmt.Errorf("Card %s isn't in force", card)
	}
	body, err := draftOfCard(c)
	if err != nil {
		return nil, "", nil, fmt.Errorf("Card %s: %w", card, err)
	}
	body["subject"] = holder
	return body, holder, c, nil
}

// draftOfCard is a Card as KIFF's view shows it, as a draft body takes it:
// every key a draft carries, none the view adds. A key it knows neither way
// is refused, so a Card is never copied short.
func draftOfCard(c map[string]any) (map[string]any, error) {
	if k := unknownKey(c, draftCardKeys, viewCardKeys); k != "" {
		return nil, fmt.Errorf("its view has \"%s\", which this copy doesn't know", k)
	}
	card := only(c, "id", "domain", "environment", "on_exceed", "valid_from", "valid_until", "location")
	grants := []any{}
	for _, g := range asList(c["grants"]) {
		if k := unknownKey(g, draftGrantKeys, viewGrantKeys); k != "" {
			return nil, fmt.Errorf("a grant has \"%s\", which this copy doesn't know", k)
		}
		gv := only(g, draftGrantKeys...)
		if caps := asList(g["per_action_max"]); len(caps) > 0 {
			var out []any
			for _, cap := range caps {
				if k := unknownKey(cap, []string{"quantity", "max"}, viewPerActionKeys); k != "" {
					return nil, fmt.Errorf("a per-action limit has \"%s\", which this copy doesn't know", k)
				}
				out = append(out, only(cap, "quantity", "max"))
			}
			gv["per_action_max"] = out
		}
		grants = append(grants, gv)
	}
	aggs := []any{}
	for _, a := range asList(c["aggregates"]) {
		if k := unknownKey(a, draftAggregateKeys, viewAggregateKeys); k != "" {
			return nil, fmt.Errorf("a limit has \"%s\", which this copy doesn't know", k)
		}
		if a["origin"] != nil {
			return nil, errors.New("a limit is KIFF's own safety ceiling: KIFF sets it, a draft doesn't carry it")
		}
		aggs = append(aggs, only(a, draftAggregateKeys...))
	}
	card["grants"], card["aggregates"] = grants, aggs
	return card, nil
}

// unknownKey is every key of m in neither list, in order and joined, or "": a
// stop names them all at once.
func unknownKey(m map[string]any, draft, view []string) string {
	var keys []string
	for k := range m {
		if !slices.Contains(draft, k) && !slices.Contains(view, k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, `", "`)
}

// withOpening is card with {"class": class} added on its one grant for
// action, and count's total added when it has one. No such grant, two of
// them, the class already open there, or a count total already on the Card
// sends nothing.
func withOpening(card map[string]any, action, class string, count countTotal) (map[string]any, error) {
	next := asJSON(card).(map[string]any)
	n := 0
	for _, g := range asList(next["grants"]) {
		if g["action"] != action {
			continue
		}
		n++
		for _, o := range asList(g["opens"]) {
			if o["class"] == class && o["argument"] == nil {
				return nil, fmt.Errorf("Card %v already opens %q on %s: nothing to revise", card["id"], class, action)
			}
		}
		opens, _ := g["opens"].([]any)
		g["opens"] = append(opens, map[string]any{"class": class})
	}
	if n != 1 {
		return nil, fmt.Errorf("Card %v has %d grants for %s: want one", card["id"], n, action)
	}
	if count.Limit > 0 {
		for _, a := range asList(next["aggregates"]) {
			if a["quantity"] == "count" && a["per"] == nil {
				return nil, fmt.Errorf("Card %v already has a count total: nothing to add", card["id"])
			}
		}
		aggs, _ := next["aggregates"].([]any)
		next["aggregates"] = append(aggs, map[string]any{"quantity": "count", "limit": float64(count.Limit), "window": count.Window})
	}
	return next, nil
}

// onlyOpeningAdded checks that after is before with one opening added on
// action's grant, and count's total when it has one, and nothing else: no
// other opening, limit, resource, grant, window or holder.
func onlyOpeningAdded(before, after map[string]any, action, class string, count countTotal) error {
	back := asJSON(after).(map[string]any)
	removed := 0
	for _, g := range asList(back["grants"]) {
		if g["action"] != action {
			continue
		}
		opens, _ := g["opens"].([]any)
		for i, o := range opens {
			if om, _ := o.(map[string]any); len(om) == 1 && om["class"] == class {
				opens = append(opens[:i], opens[i+1:]...)
				removed++
				break
			}
		}
		if len(opens) == 0 {
			delete(g, "opens")
		} else {
			g["opens"] = opens
		}
	}
	if count.Limit > 0 {
		aggs, _ := back["aggregates"].([]any)
		want := asJSON(map[string]any{"quantity": "count", "limit": count.Limit, "window": count.Window})
		if len(aggs) == 0 || !reflect.DeepEqual(aggs[len(aggs)-1], want) {
			return errors.New("the revision's count total isn't the one asked: nothing previewed or submitted")
		}
		back["aggregates"] = aggs[:len(aggs)-1]
	}
	if removed != 1 || !reflect.DeepEqual(back, asJSON(before)) {
		return errors.New("the revision changes more than the one opening: nothing previewed or submitted")
	}
	return nil
}

// withRaisedCount is card with its one count total raised from from to
// count's number. The Card must already open class on its one grant for
// action, and hold exactly one count total over all its calls (no per), of
// from calls a count.Window; anything else sends nothing.
func withRaisedCount(card map[string]any, action, class string, from int64, count countTotal) (map[string]any, error) {
	next := asJSON(card).(map[string]any)
	n, open := 0, false
	for _, g := range asList(next["grants"]) {
		if g["action"] != action {
			continue
		}
		n++
		for _, o := range asList(g["opens"]) {
			if o["class"] == class && o["argument"] == nil {
				open = true
			}
		}
	}
	if n != 1 {
		return nil, fmt.Errorf("Card %v has %d grants for %s: want one", card["id"], n, action)
	}
	if !open {
		return nil, fmt.Errorf("Card %v doesn't open %q on %s: a raise changes only the count total beside an opening already there", card["id"], class, action)
	}
	var counts []map[string]any
	for _, a := range asList(next["aggregates"]) {
		if a["quantity"] == "count" && a["per"] == nil {
			counts = append(counts, a)
		}
	}
	if len(counts) != 1 {
		return nil, fmt.Errorf("Card %v has %d count totals: a raise changes exactly one", card["id"], len(counts))
	}
	c := counts[0]
	if c["window"] != count.Window || c["limit"] != float64(from) {
		return nil, fmt.Errorf("Card %v counts %v calls a %v, not %d a %s: nothing to raise", card["id"], c["limit"], c["window"], from, count.Window)
	}
	c["limit"] = float64(count.Limit)
	return next, nil
}

// onlyCountRaised checks that after is before with one count total's number
// changed from from to count's, in the same window, and nothing else: no
// other limit, opening, grant, resource, window or holder.
func onlyCountRaised(before, after map[string]any, from int64, count countTotal) error {
	back := asJSON(after).(map[string]any)
	was, _ := asJSON(before).(map[string]any)["aggregates"].([]any)
	now, _ := back["aggregates"].([]any)
	changed := 0
	if len(was) == len(now) {
		for i := range now {
			if reflect.DeepEqual(was[i], now[i]) {
				continue
			}
			changed++
			a, _ := now[i].(map[string]any)
			if a == nil || a["quantity"] != "count" || a["per"] != nil || a["window"] != count.Window || a["limit"] != float64(count.Limit) {
				return errors.New("the revision's count total isn't the one asked: nothing previewed or submitted")
			}
			a["limit"] = float64(from)
		}
	}
	if changed != 1 || !reflect.DeepEqual(back, asJSON(before)) {
		return errors.New("the revision changes more than the one count total: nothing previewed or submitted")
	}
	return nil
}

// previewRevisesOnly checks KIFF's preview is a revision of card alone: one
// Card, revising card under its own id, retiring nothing.
func previewRevisesOnly(p map[string]any, card string) error {
	cards := asList(p["cards"])
	if len(cards) != 1 || cards[0]["revises"] != card {
		return fmt.Errorf("KIFF's preview isn't a revision of Card %s alone: %d Cards", card, len(cards))
	}
	if r := p["retires"]; r != nil {
		if rs, _ := r.([]any); len(rs) > 0 {
			return fmt.Errorf("KIFF's preview retires %d Cards", len(rs))
		}
	}
	return nil
}

// asJSON is v through JSON: a deep copy, with numbers as JSON reads them.
func asJSON(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// asStrings is a JSON array's strings.
func asStrings(v any) []string {
	items, _ := v.([]any)
	var out []string
	for _, it := range items {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// cardViewReadBack are the keys of KIFF's Card view a read-back prints beside
// the Card as a draft takes it: its words, its hold, and when and how it was
// revised.
var cardViewReadBack = []string{"lines", "hold_expiry_seconds", "revision", "valid_from", "valid_until", "created_at", "updated_at", "draft_id"}

// cardClassReadBack is -card-class -readback: the Card in force, read and
// printed, and nothing sent. It reads the Card as KIFF's list shows it and
// prints it as a draft body takes it, with its words and hold beside it, so
// a person can set it against step 1's preview. It never previews or
// submits: its only calls are GET /v1/me and GET /v1/me/mandates.
func cardClassReadBack(ctx context.Context, kiffc *testaccount.Client, card, action, class string, count countTotal, out io.Writer) error {
	if !cardIDShape.MatchString(card) {
		return fmt.Errorf("-card-class: %q isn't a Card id", card)
	}
	fmt.Fprintf(out, "== -card-class %s: read-back (nothing previewed or submitted)\n", card)
	me, err := kiffc.Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return fmt.Errorf("reading the session: %v %v", err, me.Err())
	}
	mode, _ := me.Body["approval_mode"].(string)
	fmt.Fprintf(out, "the session's approval_mode: %q\n", mode)
	now, holder, view, err := cardInForce(ctx, kiffc, card)
	if err != nil {
		return err
	}
	name := shortAgent(holder)
	shown, _ := json.MarshalIndent(now, "", "  ")
	fmt.Fprintf(out, "the Card in force, as a draft body takes it, held by taf %s:\n%s\n", name, strings.ReplaceAll(string(shown), holder, name))
	words, _ := json.MarshalIndent(only(view, cardViewReadBack...), "", "  ")
	fmt.Fprintf(out, "beside it, as KIFF's list shows it:\n%s\n", strings.ReplaceAll(string(words), holder, name))
	opens, counts := false, false
	for _, g := range asList(now["grants"]) {
		for _, o := range asList(g["opens"]) {
			if g["action"] == action && o["class"] == class {
				opens = true
			}
		}
	}
	for _, a := range asList(now["aggregates"]) {
		if a["quantity"] == "count" && a["per"] == nil {
			counts = true
			fmt.Fprintf(out, "its count total: %v calls a %v\n", a["limit"], a["window"])
		}
	}
	fmt.Fprintf(out, "opens %q on %s: %v; has a count total: %v\n", class, action, opens, counts)
	if count.Limit > 0 && !counts {
		fmt.Fprintln(out, "the count total asked isn't on it")
	}
	if err := otherCardsOf(ctx, kiffc, card, holder, out); err != nil {
		return err
	}
	fmt.Fprintln(out, "nothing sent: only GET /v1/me and GET /v1/me/mandates")
	return nil
}

// otherCardViewKeys are the keys of each other Card a read-back prints: its
// terms and KIFF's lines for them, never its holder's whole id.
var otherCardViewKeys = []string{"id", "active", "domain", "environment", "grants", "aggregates", "on_exceed", "hold_expiry_seconds", "lines"}

// otherCardsOf prints every other Card held by the same agent, in force or
// not, by its id, terms and KIFF's lines: which of them covers an action the
// Eval saw KIFF hold (an Eval, 8 Dec: update_dispute) is then read in the
// same dispatch, with no id to guess. A GET only, like the rest.
func otherCardsOf(ctx context.Context, kiffc *testaccount.Client, card, holder string, out io.Writer) error {
	m, err := kiffc.Do(ctx, http.MethodGet, "/v1/me/mandates", nil)
	if err != nil || m.Err() != nil {
		return fmt.Errorf("reading the account's Cards: %v %v", err, m.Err())
	}
	name := shortAgent(holder)
	n := 0
	for _, c := range asList(m.Body["mandates"]) {
		if c["id"] == card || c["subject"] != holder {
			continue
		}
		n++
		shown, _ := json.MarshalIndent(only(c, otherCardViewKeys...), "", "  ")
		fmt.Fprintf(out, "another Card held by taf %s:\n%s\n", name, strings.ReplaceAll(string(shown), holder, name))
	}
	fmt.Fprintf(out, "other Cards held by taf %s: %d\n", name, n)
	return nil
}

// jsonDiff is where got differs from want, key by key, one line each: the
// path, then both values as JSON ("absent" when a side lacks the key).
func jsonDiff(path string, want, got any) []string {
	shown := func(v any, ok bool) string {
		if !ok {
			return "absent"
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	wm, wIsMap := want.(map[string]any)
	gm, gIsMap := got.(map[string]any)
	if wIsMap && gIsMap {
		keys := map[string]bool{}
		for k := range wm {
			keys[k] = true
		}
		for k := range gm {
			keys[k] = true
		}
		var sorted []string
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		var out []string
		for _, k := range sorted {
			wv, wok := wm[k]
			gv, gok := gm[k]
			if !wok || !gok {
				out = append(out, fmt.Sprintf("%s.%s: previewed %s, in force %s", path, k, shown(wv, wok), shown(gv, gok)))
				continue
			}
			out = append(out, jsonDiff(path+"."+k, wv, gv)...)
		}
		return out
	}
	wl, wIsList := want.([]any)
	gl, gIsList := got.([]any)
	if wIsList && gIsList {
		var out []string
		for i := 0; i < max(len(wl), len(gl)); i++ {
			p := path + "[" + strconv.Itoa(i) + "]"
			if i >= len(wl) || i >= len(gl) {
				var wv, gv any
				if i < len(wl) {
					wv = wl[i]
				}
				if i < len(gl) {
					gv = gl[i]
				}
				out = append(out, fmt.Sprintf("%s: previewed %s, in force %s", p, shown(wv, i < len(wl)), shown(gv, i < len(gl))))
				continue
			}
			out = append(out, jsonDiff(p, wl[i], gl[i])...)
		}
		return out
	}
	if !reflect.DeepEqual(want, got) {
		return []string{fmt.Sprintf("%s: previewed %s, in force %s", path, shown(want, true), shown(got, true))}
	}
	return nil
}

// withMeasures is card with each limit's measure as KIFF takes it: a limit
// that names none counts attempts when it counts calls, and effects
// otherwise (kiff/cloud mandate.Aggregate.EffectiveMeasure), and KIFF writes
// that default into every new revision (resolvedMeasures). So a previewed
// count total with no measure and the stored one with "attempts" are the
// same term. Any other measure is compared as it is.
func withMeasures(card map[string]any) map[string]any {
	next := asJSON(card).(map[string]any)
	for _, a := range asList(next["aggregates"]) {
		if m, _ := a["measure"].(string); m != "" {
			continue
		}
		if a["quantity"] == "count" {
			a["measure"] = "attempts"
		} else {
			a["measure"] = "effects"
		}
	}
	return next
}
