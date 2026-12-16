package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server/reqlog"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool/kiff"
)

type oneKey struct{}

func (oneKey) Key(context.Context, string, string) (string, error) { return "k", nil }

// A continue that asks KIFF for its held calls' answers (kiff.Answerer) asks
// the run's gateway, KIFF's own (AGENTS_GATEWAYS), on the request's trace.
// Plant: Answerer built with a client without reqlog.Onward.
func TestAContinuesAskForAnswersCarriesTheTrace(t *testing.T) {
	var sent string
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = r.Header.Get("traceparent")
		http.Error(w, "no", http.StatusServiceUnavailable)
	}))
	defer gw.Close()
	agents := memory.NewAgents()
	if err := agents.Put(context.Background(), registry.Definition{Tenant: "t1", ID: "rae", Gateway: gw.URL, KeyRef: "k"}); err != nil {
		t.Fatal(err)
	}
	ctx, tr := reqlog.Continue(context.Background(), "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	r := run.Run{Tenant: "t1", Agent: "rae", Requirements: []run.Requirement{{CallID: "c1", Exception: "exc_1"}}}
	_, _ = kiff.Answerer(agents, oneKey{}, runHTTP(time.Second))(ctx, r)
	if sent != tr.Header() {
		t.Fatalf("KIFF's gateway got traceparent %q, want %q", sent, tr.Header())
	}
}

// main builds every client to our own services with runHTTP, Answerer's
// included: none spells out its own transport, and none to KIFF or planque
// is a plain client.
func TestMainBuildsOurServicesClientsWithRunHTTP(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`kiff\.Answerer\([^)]*&http\.Client`).Match(src) {
		t.Error("Answerer is built with a plain client")
	}
	if m := regexp.MustCompile(`&http\.Client\{Timeout: \w+\}, (f\.)?kiffAPI|&http\.Client\{Timeout: \w+\}, planques`).FindAll(src, -1); len(m) > 0 {
		t.Errorf("%d clients to KIFF or planque are plain: %q", len(m), m)
	}
}
