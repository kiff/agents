package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

func TestTheReportIsSignedAsASetupCallKIFFChecks(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"result":"connected","session":"s1"}`)
	req := httptest.NewRequest("POST", "https://cloud.example/v1/tafs/coach/components/c1/approval/a1", nil)
	now := time.Date(2026, 11, 18, 6, 0, 0, 0, time.UTC)
	h := deviceSignature(k, "t1", req, body, now)
	at, sig, ok := strings.Cut(strings.TrimPrefix(h, "t="), ",v1=")
	if !ok || at != "2026-11-18T06:00:00Z" {
		t.Fatalf("header %q", h)
	}
	sum := sha256.Sum256(body)
	msg := "kiff.request.v1\nt1\nPOST\n/v1/tafs/coach/components/c1/approval/a1\n" + hex.EncodeToString(sum[:]) + "\n" + at
	digest := sha256.Sum256([]byte(msg))
	raw, _ := base64.StdEncoding.DecodeString(sig)
	if !ecdsa.VerifyASN1(&k.PublicKey, digest[:], raw) {
		t.Fatal("the signature doesn't verify over kiff.request.v1")
	}
}

func TestAGrantToolIsReadByItsCatalogName(t *testing.T) {
	for name, want := range map[string]string{
		"pipedrive_list_persons_x9k2": "pipedrive_list_persons",
		"pipedrive_list_persons":      "pipedrive_list_persons",
		"pipedrive_list_all":          "pipedrive_list_all",
	} {
		if got := catalogName(testaccount.GrantTool{Name: name}); got != want {
			t.Errorf("catalogName(%q) = %q, want %q", name, got, want)
		}
	}
}

// tafs cloud gives an approval and a report the same card_not_waiting. Before
// anything is signed the chat is read again; after, the run ends, or the card
// shown since would be signed too.
func TestACardThatStoppedWaitingIsReadAgainOnlyBeforeItsSigned(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":"this card isn't waiting for an answer","code":"card_not_waiting"}`)
	}))
	defer srv.Close()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tt := &test{tenant: "t1", pk: k, hc: srv.Client(), cfg: config{cloud: srv.URL, session: "session"},
		out: &redacting{w: io.Discard, ci: true}, phone: testaccount.NewPhone(k, srv.URL, "t1", srv.Client())}
	c := &liveWeeklyCloud{t: tt, coach: "coach"}
	if _, err := c.Approval(context.Background(), "c1", map[string]any{"decision": "approve"}); !errors.Is(err, errNotWaiting) {
		t.Fatalf("an approval nobody signed yet: %v, want errNotWaiting", err)
	}
	if _, err := c.Report(context.Background(), "c1", "a1", map[string]any{"result": "connected"}); err == nil || errors.Is(err, errNotWaiting) {
		t.Fatalf("a report of what was signed: %v, want an error that ends the run", err)
	}
}

// A declined card's Approve is answered with a code of its own, which alone says that the no was kept.
func TestADeclinedCardsApproveSaysThatTheySaidNo(t *testing.T) {
	for code, want := range map[string]bool{"said_no": true, "already_approved": false, "": false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"it can't be approved","code":"`+code+`"}`)
		}))
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tt := &test{tenant: "t1", pk: k, hc: srv.Client(), cfg: config{cloud: srv.URL, session: "session"},
			out: &redacting{w: io.Discard, ci: true}, phone: testaccount.NewPhone(k, srv.URL, "t1", srv.Client())}
		_, err = (&liveWeeklyCloud{t: tt, coach: "coach"}).Approval(context.Background(), "c1", map[string]any{})
		if err == nil || errors.Is(err, errSaidNo) != want {
			t.Errorf("code %q: %v", code, err)
		}
		srv.Close()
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
