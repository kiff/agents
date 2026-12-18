package main

// -probe-guard asks live KIFF how it reads the browser's pay Card and its fill
// and click Card, each with and without KIFF's safety ceiling (count, 10000,
// calendar_day, origin guard), and says whether its answers are those of KIFF
// with its ceiling on accept (KIFF_GUARD_ON_ACCEPT) off or on. tafs builds both
// Cards (kiff/tafs runtime/src/cloud/cards.ts payCard, browserActCard); once
// the switch is on, KIFF puts the ceiling where its rules want it, refuses it
// where they don't, and tafs's own copy of that rule can go where KIFF still
// takes the Card without it.
//
// Each probe is KIFF's draft preview (POST /v1/me/agent-drafts/preview), which
// stores nothing and confirms nothing, read against a gateway contract of two
// browser tools sent with it (the overlay a first start's batch preview
// sends: kiff/cloud draft_preview_contract.go), with their classes as the
// gateway stores a browser grant's (gateway class.go: a pay is money, a fill
// or click a write KIFF holds irreversible as unknown). So it needs no browser
// connected on the account, and its Cards are held by an agent that holds
// none: nothing it sends touches a Card in force.
//
// The public log gets each probe's status, the number of guards on its Card
// and KIFF's refusal, all of them about the Cards below and nothing of the
// account's: never an id, a digest or a word KIFF read from the account.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// The agent the probes' Cards are held by, and the browser grant mark their
// tools carry: none of the account's, so the overlay's two tools are the only
// ones the Cards name.
const (
	probeAgent = "probe-guard"
	probePay   = "browse_pay_probe"
	probeAct   = "browse_act_probe"
	probeRead  = "list_probe"
)

// probeContract is the gateway contract the probes are read against: the two
// browser tools, each taking the page's URL, nothing else.
const probeContract = `domain: gateway
entity: ToolCall
events: [TOOL_CALL_REQUESTED]
states: [requested]
transitions:
  - on: TOOL_CALL_REQUESTED
    from: ""
    to: requested
actions:
  - name: ` + probePay + `
    allowed_states: [requested]
    required_parameters: [url]
    parameters:
      - name: url
        type: string
        min_length: 1
        max_length: 2000
    required_permissions: [tools.` + probePay + `]
    risk: medium
    approval: never
    executor: cloud.proxy
    requires_authority: true
  - name: ` + probeRead + `
    allowed_states: [requested]
    required_parameters: [url]
    parameters:
      - name: url
        type: string
        min_length: 1
        max_length: 2000
    required_permissions: [tools.` + probeRead + `]
    risk: low
    approval: never
    executor: cloud.proxy
    requires_authority: true
  - name: ` + probeAct + `
    allowed_states: [requested]
    required_parameters: [url]
    parameters:
      - name: url
        type: string
        min_length: 1
        max_length: 2000
    required_permissions: [tools.` + probeAct + `]
    risk: medium
    approval: never
    executor: cloud.proxy
    requires_authority: true
permissions:
  roles:
    gateway_agent: [tools.` + probePay + `, tools.` + probeAct + `, tools.` + probeRead + `]
`

// probeClasses are the two tools' classes as the gateway stores a browser
// grant's: the pay money, the fill and click irreversible as unknown.
var probeClasses = map[string]any{
	probePay:  map[string]any{"class": "money"},
	probeAct:  map[string]any{"class": "irreversible", "unknown": true},
	probeRead: map[string]any{"class": "read"},
}

// kiffGuard is KIFF's safety ceiling (kiff/cloud mandate.KIFFGuard).
func kiffGuard() map[string]any {
	return map[string]any{"quantity": "count", "limit": 10000, "window": "calendar_day", "origin": "guard"}
}

// probePayCard is tafs's pay Card (cards.ts payCard): its grant opens money
// and carries the purchase rule, held for the owner, KIFF's ceiling its one
// total when guarded and no total at all when not.
func probePayCard(guarded bool) map[string]any {
	c := map[string]any{"id": probeAgent + "-pay-" + probePay, "subject": probeAgent, "domain": "gateway", "on_exceed": "owner",
		"grants": []any{map[string]any{"action": probePay, "opens": []any{map[string]any{"class": "money"}},
			"purchase": map[string]any{"mode": "ask_each_time", "currency": "EUR",
				"categories": []any{"stationery_stores_office_and_school_supply_stores"}, "ways": []any{"card_on_page"}}}}}
	if guarded {
		c["aggregates"] = []any{kiffGuard()}
	}
	return c
}

// probeActCard is tafs's fill and click Card (cards.ts browserActCard): its
// grant opens irreversible, held for the owner on every call by a count of 0
// a day, with KIFF's ceiling beside it when guarded.
func probeActCard(guarded bool) map[string]any {
	aggs := []any{map[string]any{"quantity": "count", "limit": 0, "window": "calendar_day"}}
	if guarded {
		aggs = append(aggs, kiffGuard())
	}
	return map[string]any{"id": probeAgent + "-browser-acts", "subject": probeAgent, "domain": "gateway", "on_exceed": "owner",
		"grants": []any{map[string]any{"action": probeAct, "opens": []any{map[string]any{"class": "irreversible"}}}}, "aggregates": aggs}
}

// probeReadsCard is a Card of reads alone (tafs's reads Card), whose one total
// is KIFF's ceiling's shape with no mark: KIFF would draw it as a limit the
// owner set. With the switch on, KIFF refuses it at the draft
// (unmarkedCeilingRefusal), which is why tafs dropped its own check.
func probeReadsCard() map[string]any {
	return map[string]any{"id": probeAgent + "-reads", "subject": probeAgent, "domain": "gateway", "on_exceed": "refuse",
		"grants":     []any{map[string]any{"action": probeRead}},
		"aggregates": []any{map[string]any{"quantity": "count", "limit": 10000, "window": "calendar_day"}}}
}

// probeAnswer is what KIFF answers a probe: its status, and the guards on the
// Card it would draft (200), or the start of its refusal (any other).
type probeAnswer struct {
	status  int
	guards  int
	refusal string
}

func (a probeAnswer) String() string {
	if a.status == http.StatusOK {
		return fmt.Sprintf("%d, guards on the Card: %d", a.status, a.guards)
	}
	return fmt.Sprintf("%d, %q", a.status, a.refusal)
}

// matches says got is want: the same status and guards, and a refusal that
// starts with want's.
func (want probeAnswer) matches(got probeAnswer) bool {
	return got.status == want.status && got.guards == want.guards && strings.HasPrefix(got.refusal, want.refusal)
}

// The refusals the probes expect, as KIFF words them (kiff/cloud mandate's
// validation, and guard_on_accept.go ceilingNotKIFFs).
const (
	refusedUnbound  = "card 0: mandate: invalid: a mandate with no aggregate bounds nothing"
	refusedCeiling  = "these Cards' safety ceiling isn't the one KIFF's rules give"
	refusedUnmarked = "a count of 10000 calls a calendar_day is KIFF's own safety ceiling"
	probeRefusalMax = 200
)

// probe is one Card sent to the preview, and KIFF's answer with its ceiling on
// accept off and on, as kiff/cloud's handlers answer at 70ea0e7b.
type probe struct {
	name    string
	card    map[string]any
	off, on probeAnswer
}

// probes are the five: each Card as tafs builds it, each with the guard
// question the other way, and a Card of reads with the ceiling unmarked.
//   - The pay Card with KIFF's guard (as tafs builds it): taken either way,
//     the guard kept.
//   - The pay Card without it: refused either way, as bounding nothing. KIFF
//     checks a Card before it adds its ceiling, so tafs keeps the guard on a
//     Card whose only total it is.
//   - The fill and click Card with a guard beside its count of 0: taken with
//     the switch off; refused with it on, KIFF putting none there.
//   - The fill and click Card as tafs builds it, with no guard: taken either
//     way, none added.
//   - A Card of reads with KIFF's ceiling's shape unmarked: taken with the
//     switch off; refused with it on (422), KIFF reading it as its own.
var probes = []probe{
	{name: "1. pay Card, KIFF's guard carried (as tafs builds it)", card: probePayCard(true),
		off: probeAnswer{status: http.StatusOK, guards: 1}, on: probeAnswer{status: http.StatusOK, guards: 1}},
	{name: "2. pay Card, no guard", card: probePayCard(false),
		off: probeAnswer{status: http.StatusBadRequest, refusal: refusedUnbound}, on: probeAnswer{status: http.StatusBadRequest, refusal: refusedUnbound}},
	{name: "3. fill and click Card, a guard beside its count of 0", card: probeActCard(true),
		off: probeAnswer{status: http.StatusOK, guards: 1}, on: probeAnswer{status: http.StatusConflict, refusal: refusedCeiling}},
	{name: "4. fill and click Card, no guard (as tafs builds it)", card: probeActCard(false),
		off: probeAnswer{status: http.StatusOK}, on: probeAnswer{status: http.StatusOK}},
	{name: "5. reads Card, KIFF's ceiling unmarked", card: probeReadsCard(),
		off: probeAnswer{status: http.StatusOK}, on: probeAnswer{status: http.StatusUnprocessableEntity, refusal: refusedUnmarked}},
}

// runProbeGuard is -probe-guard, on the test account's session.
func runProbeGuard(ctx context.Context, apiBase string, cfg config, expect string, out io.Writer) error {
	if expect != "off" && expect != "on" {
		return fmt.Errorf("-probe-guard takes off or on, the switch KIFF should read as: not %q", expect)
	}
	if cfg.session == "" || cfg.phone == "" {
		return errors.New("-probe-guard: E2E_KIFF_SESSION and E2E_PHONE_KEY are required")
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
	return probeGuard(ctx, testaccount.KIFFSession(apiBase, cfg.session, tenant, pk, hc), expect, out)
}

// probeGuard is runProbeGuard on a session already read: the five previews,
// each answer printed beside the two KIFF would give, and which of the two
// switch states live KIFF reads as. An error unless it reads as expect.
func probeGuard(ctx context.Context, kiffc *testaccount.Client, expect string, out io.Writer) error {
	fmt.Fprintf(out, "== -probe-guard: five Cards through KIFF's draft preview (stored nowhere, confirmed never), expecting the switch %s\n", expect)
	off, on := true, true
	for _, p := range probes {
		body := map[string]any{"agent_id": probeAgent, "label": "probe", "cards": []any{p.card}, "contract": probeContract, "classes": probeClasses}
		a, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/preview", body)
		if err != nil {
			return fmt.Errorf("%s: %v", p.name, err)
		}
		got := probeAnswerOf(a)
		fmt.Fprintf(out, "%s\n  KIFF: %s\n  off:  %s\n  on:   %s\n", p.name, got, p.off, p.on)
		off = off && p.off.matches(got)
		on = on && p.on.matches(got)
	}
	reads := "neither"
	switch {
	case off:
		reads = "off"
	case on:
		reads = "on"
	}
	fmt.Fprintf(out, "KIFF reads as the switch %s; nothing was sent but the previews\n", reads)
	if reads != expect {
		return fmt.Errorf("KIFF reads as the switch %s, not %s", reads, expect)
	}
	return nil
}

// probeAnswerOf reads KIFF's answer to a preview: the guards on the one Card
// it would draft, or the start of its refusal.
func probeAnswerOf(a testaccount.Answer) probeAnswer {
	got := probeAnswer{status: a.Status}
	if a.Status != http.StatusOK {
		msg, _ := a.Body["error"].(string)
		if r := []rune(msg); len(r) > probeRefusalMax {
			msg = string(r[:probeRefusalMax])
		}
		got.refusal = msg
		return got
	}
	cards, _ := a.Body["cards"].([]any)
	for _, c := range cards {
		card, _ := c.(map[string]any)
		aggs, _ := card["aggregates"].([]any)
		got.guards += len(slices.DeleteFunc(slices.Clone(aggs), func(x any) bool {
			agg, _ := x.(map[string]any)
			return agg["origin"] != "guard"
		}))
	}
	return got
}
