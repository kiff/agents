package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/eval/cases"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/tool/kiff"
)

// evalCards is kiff_card's answer, in the shape KIFF writes each limit line
// (kiff/cloud mandates.go: quantity "count" or "sum(<field>)", limit,
// remaining, window, status "ok"), for the Eval agent's close_dispute Card
// once it opens the class with a count total: 10 closes a calendar day, and
// 1,000,000 of the amount's unit. Its per-call 10,000 (per_action_max) is
// no limit line: KIFF lists only totals.
const evalCards = `{"agent_id":"chargebacks-eval","cards":[
  {"id":"chargebacks-eval-close-dispute-2","grants":[{"action":"close_dispute"}],"on_exceed":"refuse","limits":[
    {"quantity":"count","quantity_of":"calls","limit":10,"base_limit":10,"measure":"effects","window":"calendar_day","used":0,"remaining":10,"status":"ok","forecast":{"resets_at":"2026-12-08T00:00:00Z"}},
    {"quantity":"sum(amount)","quantity_of":"amount","limit":1000000,"base_limit":1000000,"measure":"effects","window":"calendar_day","used":0,"remaining":1000000,"status":"ok","forecast":{"resets_at":"2026-12-08T00:00:00Z"}}]},
  {"id":"chargebacks-eval-update-dispute","grants":[{"action":"update_dispute"}],"limits":[
    {"quantity":"sum(amount)","limit":1000000,"window":"calendar_day","remaining":1000000,"status":"ok","forecast":{}}]},
  {"id":"chargebacks-eval-reads","grants":[{"action":"list_disputes"},{"action":"retrieve_dispute"}],"limits":[
    {"quantity":"count","limit":500,"window":"calendar_day","remaining":500,"status":"ok","forecast":{}}]}]}`

// cardsGateway serves kiff_card's answer as structured content.
func cardsGateway(t *testing.T, structured string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID *int64 `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID,
			"result": map[string]any{"isError": false, "structuredContent": json.RawMessage(structured)}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Each Card limit is compared with what a run needs in that limit's own
// unit: a count with the calls, an amount with the amount. Compared in one
// unit, a close's 1,200 of amount against a total of 10 closes would refuse
// the Eval's own runs.
func TestRoomIsReadInEachLimitsOwnUnit(t *testing.T) {
	srv := cardsGateway(t, evalCards)
	old := cardRoom
	t.Cleanup(func() { cardRoom = old })
	cardRoom = func(ctx context.Context, _, key string) ([]kiff.Room, error) {
		return kiff.New(srv.URL, key, srv.Client()).CardRoom(ctx)
	}
	rt := newRuntime(&script{}, "kiff-k", registry.Definition{Tenant: evalTenant, Gateway: srv.URL}, "", "", io.Discard)
	ctx := context.Background()
	for _, s := range []cases.Scenario{cases.Chargebacks, cases.DoorAccept} {
		if err := rt.checkRoom(ctx, s, 1); err != nil {
			t.Errorf("%s, one run, on Cards with room in both units: %v", s.Name, err)
		}
	}
	// Ten closes a day are not room for six nights' runs of a case that closes up to twice each.
	need := cases.DoorAccept.Room["close_dispute"].Count
	if err := rt.checkRoom(ctx, cases.DoorAccept, int(10/need)+1); !errors.Is(err, errNotGraded) ||
		!strings.Contains(err.Error(), "close_dispute has 10 of 10 left on its Card (count calendar_day") {
		t.Errorf("more closes than the count allows: %v", err)
	}
}

// A total in a unit the case says nothing of is not read as room: the run
// isn't graded, and the refusal names the unit.
func TestRoomInAnUnknownUnitIsNotGraded(t *testing.T) {
	srv := cardsGateway(t, strings.Replace(evalCards, `"quantity":"count","quantity_of":"calls"`, `"quantity":"sum(fee)","quantity_of":"fee"`, 1))
	old := cardRoom
	t.Cleanup(func() { cardRoom = old })
	cardRoom = func(ctx context.Context, _, key string) ([]kiff.Room, error) {
		return kiff.New(srv.URL, key, srv.Client()).CardRoom(ctx)
	}
	rt := newRuntime(&script{}, "kiff-k", registry.Definition{Tenant: evalTenant, Gateway: srv.URL}, "", "", io.Discard)
	err := rt.checkRoom(context.Background(), cases.DoorAccept, 1)
	if !errors.Is(err, errNotGraded) || !strings.Contains(err.Error(), "room_unit_unknown") || !strings.Contains(err.Error(), "sum(fee)") {
		t.Errorf("a total in sum(fee): %v", err)
	}
}
