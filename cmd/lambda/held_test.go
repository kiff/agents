package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry/registrytest"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/schedule"
	"github.com/kiff/agents/schedule/scheduletest"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool/kiff"
)

// KIFF gives no answer at the hour: the sweep hands the firing to an
// invocation of its own, with the event EventBridge sent, and it runs once
// KIFF answers, once.
func TestTheSweepTriesAFiringKIFFDidntAnswerFor(t *testing.T) {
	inv := &invocations{}
	f, _, agents, runs := newFunctionWith(t, &replies{}, inv)
	_ = agents.Put(ctx, registrytest.Definition("t1", "payouts"))
	helds := memory.NewHelds()
	f.schedules.Helds, f.schedules.Again = helds, again(inv, "agents-fn")
	s := scheduletest.Schedule("t1", "morning")
	if err := f.schedules.Store.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	down := true
	f.runner.(*runner.Runner).Allowance = func(context.Context, string, string, string) (bool, string, model.Plan, error) {
		if down {
			return false, "", model.Plan{}, errors.New("down")
		}
		return true, "", model.Plan{}, nil
	}
	fired := json.RawMessage(`{"tenant":"t1","schedule":"morning","due":"2026-10-19T07:00:00Z"}`)
	key := schedule.Firing{Tenant: "t1", Schedule: "morning", Due: time.Date(2026, 10, 19, 7, 0, 0, 0, time.UTC)}.Key()

	_, _ = f.handle(ctx, fired)
	if held, _ := helds.List(ctx, 10); len(held) != 1 {
		t.Fatalf("held %+v, want the firing", held)
	}
	if _, err := f.handle(ctx, json.RawMessage(`{"sweep":{}}`)); err != nil {
		t.Fatal(err)
	}
	if len(inv.got) != 1 || string(inv.got[0].Payload) != string(fired) {
		t.Fatalf("%d invocations, want one with the firing's own event", len(inv.got))
	}
	if held, _ := helds.List(ctx, 10); len(held) != 0 {
		t.Fatalf("held %+v once it was handed on", held)
	}

	down = false
	for range 2 { // and once more, delivered twice
		if _, err := f.handle(ctx, inv.got[0].Payload); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runs.Get(ctx, "t1", key); err != nil {
		t.Fatalf("no run once KIFF answered: %v", err)
	}
	if held, _ := helds.List(ctx, 10); len(held) != 0 {
		t.Fatalf("held %+v after its run", held)
	}
}

// What nobody of ours answered is told from an answer that says no.
func TestAReadNobodyAnsweredIsTold(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	_, refused := http.Get(srv.URL) //nolint:bodyclose // it never answers
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"no server there":       {fmt.Errorf("kiff: tools/call: %w", refused), true},
		"no answer in time":     {fmt.Errorf("kiff: tools/call: %w", context.DeadlineExceeded), true},
		"cut off":               {fmt.Errorf("kiff: tools/call: %w", io.ErrUnexpectedEOF), true},
		"a server that's down":  {fmt.Errorf("x: %w", &kiff.HTTPError{Method: "tools/list", Status: 503}), true},
		"too many at once":      {&kiff.HTTPError{Method: "tools/call", Status: 429}, true},
		"a key that isn't good": {&kiff.HTTPError{Method: "tools/list", Status: 401}, false},
		"a call that's refused": {&kiff.Error{Method: "tools/call", Code: -32602, Message: "no"}, false},
		"any other fault":       {errors.New("kiff: the gateway's answer isn't JSON"), false},
	} {
		if got := errors.Is(unanswered(tc.err), schedule.ErrUnanswered); got != tc.want {
			t.Errorf("%s: unanswered %v, want %v", name, got, tc.want)
		}
		if !errors.Is(unanswered(tc.err), tc.err) {
			t.Errorf("%s: its own error is gone", name)
		}
	}
}
