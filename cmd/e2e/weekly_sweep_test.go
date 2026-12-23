package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

func TestTheSweepTakesOnlyThisFamilysWeeklyAgents(t *testing.T) {
	for _, c := range []struct {
		agent string
		swept bool
	}{
		{"proof-weekly-key-1118-0500-a1b2c", true},
		{"proof-weekly-own-key-1118-0500-a1b2c", false}, // another family's
		{"proof-pipedrive-1118-0500-a1b2c", false},
		{"pipedrive-refunds-a1b2c", false}, // a person's taf
		{"e2e-setup", false},               // Setup's agent
		{"", false},
	} {
		if got := weeklySwept("key", c.agent, "e2e-setup"); got != c.swept {
			t.Errorf("weeklySwept(%q) = %v; want %v", c.agent, got, c.swept)
		}
	}
	if weeklySwept("key", "proof-weekly-key-x", "proof-weekly-key-x") {
		t.Error("Setup's agent swept")
	}
}

func TestTheAskedGrantsAreReadWithTheSetupKey(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	status := 200
	planque := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer setup-key" || !strings.HasSuffix(r.URL.Path, "/asked-grants") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"grants":[{"id":"grt_1","status":"pending"}]}`))
	}))
	defer planque.Close()
	out := &redacting{w: &strings.Builder{}}
	tt := &test{out: out, cfg: config{planque: planque.URL, setupKey: "setup-key"}, hc: planque.Client(),
		phone: testaccount.NewPhone(key, planque.URL, "tnt", planque.Client())}
	phone := liveWeeklyPhone{t: tt}
	for grant, want := range map[string]bool{"grt_1": true, "grt_2": false} {
		if got, err := phone.Asked(context.Background(), grant); err != nil || got != want {
			t.Errorf("%s: asked %v %v, want %v", grant, got, err, want)
		}
	}
	status = http.StatusInternalServerError
	if _, err := phone.Asked(context.Background(), "grt_1"); err == nil {
		t.Error("a refused read said nothing was asked")
	}
}
