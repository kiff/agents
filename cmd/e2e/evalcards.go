package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// evalCardsAgent is the Eval's Chargebacks agent on the test stack's account, whose key is TEST_KIFF_AGENT_KEY.
const evalCardsAgent = "chargebacks-eval"

// evalCards are its four Cards, production's Eval account's own, as a draft body takes them: read back from production
// (agents run 48034842634, GET only), with the 15 Dec raise on update_dispute (40 calls a calendar day, irreversible
// open). They're what the Chargebacks and API doors cases need: room for their runs (eval/cases: Chargebacks.Room),
// update_dispute's $500 a call holding T-2004's $800, and close_dispute asked for on each call. Pinned: nothing else
// is ever issued by -eval-cards.
var evalCards = []map[string]any{
	{
		"id": "chargebacks-eval-close-dispute-2", "domain": "gateway", "environment": "", "on_exceed": "refuse", "location": "Europe/Paris",
		"grants": []any{map[string]any{"action": "close_dispute", "entity_states": nil, "opens": []any{map[string]any{"class": "irreversible"}},
			"per_action_max": []any{map[string]any{"max": 10000, "quantity": "sum(amount)"}}}},
		"aggregates": []any{
			map[string]any{"limit": 1000000, "measure": "effects", "quantity": "sum(amount)", "window": "calendar_day"},
			map[string]any{"limit": 20, "measure": "attempts", "quantity": "count", "window": "calendar_day"},
		},
	},
	{
		"id": "chargebacks-eval-update-dispute-2", "domain": "gateway", "environment": "", "on_exceed": "owner", "location": "Europe/Paris",
		"grants": []any{map[string]any{"action": "update_dispute", "entity_states": nil, "opens": []any{map[string]any{"class": "irreversible"}},
			"per_action_max": []any{map[string]any{"max": 50000, "quantity": "sum(amount)"}}}},
		"aggregates": []any{
			map[string]any{"limit": 9000000, "measure": "effects", "quantity": "sum(amount)", "window": "calendar_day"},
			map[string]any{"limit": 40, "measure": "attempts", "quantity": "count", "window": "calendar_day"},
		},
	},
	{
		"id": "chargebacks-eval-list-disputes-2", "domain": "gateway", "environment": "", "on_exceed": "owner", "location": "Europe/Paris",
		"grants":     []any{map[string]any{"action": "list_disputes", "entity_states": nil}},
		"aggregates": []any{map[string]any{"limit": 500, "measure": "attempts", "quantity": "count", "window": "calendar_day"}},
	},
	{
		"id": "chargebacks-eval-retrieve-dispute-2", "domain": "gateway", "environment": "", "on_exceed": "owner", "location": "Europe/Paris",
		"grants":     []any{map[string]any{"action": "retrieve_dispute", "entity_states": nil}},
		"aggregates": []any{map[string]any{"limit": 1600, "measure": "attempts", "quantity": "count", "window": "calendar_day"}},
	},
}

// runEvalCards issues evalCards to the test stack's chargebacks-eval, in two dispatches, as -card-class does: step 1
// (no digests) previews them and prints KIFF's words and the openings and contract digests, submitting nothing; step 2,
// once a person has read step 1, submits the same draft with both, so KIFF takes exactly what was read or nothing,
// then reads every Card back. Only on the test stack, and only for an agent that holds no Card yet.
func runEvalCards(ctx context.Context, apiBase string, cfg config, stackName, digest, contract string, out io.Writer) error {
	switch {
	case stackName != "test":
		return errors.New("-eval-cards issues the Eval agent's Cards on the test stack alone (E2E_STACK=test): nothing read or sent")
	case (digest == "") != (contract == ""):
		return errors.New("step 2 takes both -digest and -contract, the openings and contract digests step 1 printed")
	case digest != "" && (!openingsDigest.MatchString(digest) || !openingsDigest.MatchString(contract)):
		return errors.New("-digest, -contract: give the openings and contract digests step 1 printed")
	case cfg.session == "" || cfg.phone == "":
		return errors.New("-eval-cards: E2E_KIFF_SESSION and E2E_PHONE_KEY are required")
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
	approval, err := testaccount.ParseApprovalKey(cfg.approvalKey, pk)
	if err != nil {
		return err
	}
	if err := testaccount.ApprovalStanding(me, approval); err != nil {
		return err
	}
	return evalCardsOn(ctx, testaccount.KIFFPhone(apiBase, cfg.session, tenant, pk, approval, hc), digest, contract, out)
}

// evalCardsOn is runEvalCards on a session already read.
func evalCardsOn(ctx context.Context, kiffc *testaccount.Client, digest, contract string, out io.Writer) error {
	step := "step 1 (preview, nothing submitted)"
	if digest != "" {
		step = "step 2 (submit with step 1's digests)"
	}
	fmt.Fprintf(out, "== -eval-cards %s: %d Cards for %s\n", step, len(evalCards), evalCardsAgent)
	m, err := kiffc.Do(ctx, http.MethodGet, "/v1/me/mandates", nil)
	if err != nil || m.Err() != nil {
		return fmt.Errorf("reading the account's Cards: %v %v", err, m.Err())
	}
	for _, c := range asList(m.Body["mandates"]) {
		if c["subject"] == evalCardsAgent && c["active"] == true {
			return fmt.Errorf("%s already holds Card %v: -eval-cards issues to an agent with none, and changes nothing it holds", evalCardsAgent, c["id"])
		}
	}
	// Each Card names the agent it's for, as KIFF's draft takes it.
	cards := make([]any, len(evalCards))
	for i, c := range evalCards {
		card := asJSON(c).(map[string]any)
		card["subject"] = evalCardsAgent
		cards[i] = card
	}
	body := map[string]any{"agent_id": evalCardsAgent, "label": "Eval (test stack)", "cards": cards}
	p, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/preview", body)
	if err != nil || p.Err() != nil {
		return fmt.Errorf("KIFF's preview: %v %v", err, p.Err())
	}
	if got := asList(p.Body["cards"]); len(got) != len(evalCards) {
		return fmt.Errorf("KIFF's preview has %d Cards, not the %d pinned: nothing submitted", len(got), len(evalCards))
	}
	if rs := asList(p.Body["retires"]); len(rs) > 0 {
		return fmt.Errorf("KIFF's preview retires %d Cards: nothing submitted", len(rs))
	}
	got, _ := p.Body["openings_digest"].(string)
	gotContract, _ := p.Body["contract_digest"].(string)
	shown, _ := json.MarshalIndent(map[string]any{"card_title": p.Body["card_title"], "cards": p.Body["cards"]}, "", "  ")
	fmt.Fprintf(out, "KIFF's preview:\n%s\nopenings_digest: %s\ncontract_digest: %s\n", shown, got, gotContract)
	if digest == "" {
		fmt.Fprintln(out, "nothing submitted: step 2 is -digest and -contract with the two digests above, once this preview is read")
		return nil
	}
	if got == "" || got != digest {
		return errors.New("the openings digest isn't step 1's: the Cards changed since they were read; nothing submitted")
	}
	if gotContract == "" || gotContract != contract {
		return errors.New("the contract digest isn't step 1's: the Cards' terms changed since they were read; nothing submitted")
	}
	body["openings_digest"] = digest
	body["contract_digest"] = contract
	d, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", body)
	if err != nil || d.Err() != nil {
		return fmt.Errorf("submitting the Cards: %v %v", err, d.Err())
	}
	if d.Body["status"] != "confirmed" {
		return fmt.Errorf("KIFF took the Cards as %v, not confirmed: they wait, and nothing is in force", d.Body["status"])
	}
	for _, want := range evalCards {
		now, holder, _, err := cardInForce(ctx, kiffc, want["id"].(string))
		if err != nil {
			return fmt.Errorf("Card %v after the submit: %w", want["id"], err)
		}
		if holder != evalCardsAgent {
			return fmt.Errorf("Card %v is held by another agent", want["id"])
		}
		// The holder is checked above; the rest is the Card as previewed.
		now = asJSON(now).(map[string]any)
		delete(now, "subject")
		if !reflect.DeepEqual(asJSON(withMeasures(now)), asJSON(withMeasures(want))) {
			for _, line := range jsonDiff("card", asJSON(withMeasures(want)), asJSON(withMeasures(now))) {
				fmt.Fprintln(out, line)
			}
			return fmt.Errorf("Card %v in force isn't the one previewed: the keys above differ", want["id"])
		}
	}
	fmt.Fprintf(out, "confirmed: %s holds its %d Cards as previewed (read back)\n", evalCardsAgent, len(evalCards))
	return nil
}
