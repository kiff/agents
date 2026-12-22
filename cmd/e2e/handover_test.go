package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

func TestHandoverVerdict(t *testing.T) {
	for _, c := range []struct {
		name           string
		before, during int
		waited         bool
		want           handoverVerdict
	}{
		{"a version came with no read", 3, 4, false, versionHandedOver},
		{"a version came, and a result still shows as waiting", 3, 4, true, versionHandedOver},
		// The legal desk's v4 on 16 Dec: Coach's result waited 11 minutes, until a computer drew the chat.
		{"the result waited and no version came", 3, 3, true, resultWaitedOnRead},
		{"Coach asked instead of showing a result", 3, 3, false, noResultShown},
	} {
		if got := verdictOf(c.before, c.during, c.waited); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if !strings.HasPrefix(resultWaitedOnRead.String(), "FAILED") {
		t.Errorf("a result that waited reads %q", resultWaitedOnRead)
	}
}

func TestResultWaitsIn(t *testing.T) {
	for _, c := range []struct {
		name, thread string
		want         bool
	}{
		{"an unanswered result", `{"components":[{"component":{"type":"result"}}]}`, true},
		{"a result answered null", `{"components":[{"component":{"type":"result"},"answer":null}]}`, true},
		{"an answered result", `{"components":[{"component":{"type":"result"},"answer":{"outcome":{"version":4}}}]}`, false},
		{"only a question", `{"components":[{"component":{"type":"questions"}}]}`, false},
		{"no cards", `{"components":[]}`, false},
	} {
		got, err := resultWaitsIn([]byte(c.thread))
		if err != nil || got != c.want {
			t.Errorf("%s: %v (%v), want %v", c.name, got, err, c.want)
		}
	}
	if _, err := resultWaitsIn([]byte("not json")); err == nil {
		t.Error("a thread that isn't JSON was read")
	}
}

func TestHandoverAskAsksNothingBack(t *testing.T) {
	ask := handoverAsk(time.Date(2026, 12, 16, 1, 1, 0, 0, time.UTC))
	for _, want := range []string{"only its summary line", "Change nothing else", "ask me nothing", "01:01 UTC"} {
		if !strings.Contains(ask, want) {
			t.Errorf("the ask %q lacks %q", ask, want)
		}
	}
}

// An account whose only taf is Coach is told apart, so -handover makes its fixture.
func TestOneTafTellsAnAccountWithOnlyCoachApart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tafs":[{"id":"taf-coach00000000"}]}`))
	}))
	defer srv.Close()
	cloud := &client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}}
	_, err := oneTaf(context.Background(), cloud, "any", "taf-coach00000000")
	if !errors.Is(err, errNoTaf) {
		t.Fatalf("an account with only Coach gave %v, want errNoTaf (the fixture is made)", err)
	}
}

// The fixture is made with the session alone: a no-tools draft KIFF confirms on
// submit, then a taf at tafs cloud from it, unscheduled. A draft KIFF didn't
// confirm makes no taf (nothing is ever signed here).
func TestMakeFixtureNeedsNoSignature(t *testing.T) {
	for _, confirmed := range []bool{true, false} {
		var draft, taf map[string]any
		kiffSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&draft)
			st := "confirmed"
			if !confirmed {
				st = "pending_approval"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "drf_1", "claim_secret": "cs_1", "status": st})
		}))
		cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&taf)
			_ = json.NewEncoder(w).Encode(map[string]any{"taf": map[string]any{"id": "taf-fixture0001"}, "session": nil})
		}))
		k := &testaccount.Client{Base: kiffSrv.URL, HTTP: kiffSrv.Client(), Auth: func(*http.Request, []byte) {}}
		cloud := &client{Base: cloudSrv.URL, HTTP: cloudSrv.Client(), Auth: func(*http.Request, []byte) {}}
		id, err := makeFixture(context.Background(), k, cloud, io.Discard)
		kiffSrv.Close()
		cloudSrv.Close()
		if draft["no_tools"] != true || len(draft["cards"].([]any)) != 0 {
			t.Errorf("the draft asked for %v, want no tools and no Cards", draft)
		}
		if !confirmed {
			if err == nil || taf != nil {
				t.Errorf("a draft KIFF didn't confirm made taf %v (err %v)", taf, err)
			}
			continue
		}
		if err != nil || id != "taf-fixture0001" {
			t.Fatalf("made %q, %v", id, err)
		}
		if taf["name"] != fixtureName || taf["unscheduled"] != true || taf["draft_id"] != "drf_1" || taf["claim_secret"] != "cs_1" {
			t.Errorf("tafs cloud was asked %v", taf)
		}
	}
}

// A fixture KIFF refuses says why: its status and code reach the run's red line,
// so a refusal is read from the run, not guessed.
func TestMakeFixtureSaysKIFFsRefusal(t *testing.T) {
	kiffSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "approval_key_required"})
	}))
	defer kiffSrv.Close()
	k := &testaccount.Client{Base: kiffSrv.URL, HTTP: kiffSrv.Client(), Auth: func(*http.Request, []byte) {}}
	cloud := &client{Base: "http://127.0.0.1:1", HTTP: http.DefaultClient, Auth: func(*http.Request, []byte) {}}
	_, err := makeFixture(context.Background(), k, cloud, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "approval_key_required") {
		t.Fatalf("a refused draft gave %v, want its status and code", err)
	}
}

// The fixture's draft is signed for the session's own account: KIFF's signed
// message names the tenant, read from GET /v1/me, and a draft signed with
// none is refused.
func TestTheFixturesDraftIsSignedForTheAccount(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	signedFor := ""
	kiffSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/me" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tenant_id": "tnt_e2e"})
			return
		}
		body, _ := io.ReadAll(r.Body)
		var at, sig string
		for _, part := range strings.Split(r.Header.Get("KIFF-Device-Signature"), ",") {
			if v, ok := strings.CutPrefix(part, "t="); ok {
				at = v
			} else if v, ok := strings.CutPrefix(part, "v1="); ok {
				sig = v
			}
		}
		raw, _ := base64.StdEncoding.DecodeString(sig)
		sum := sha256.Sum256(body)
		for _, tenant := range []string{"tnt_e2e", ""} {
			digest := sha256.Sum256([]byte(strings.Join([]string{"kiff.request.v1", tenant, r.Method, r.URL.Path, hex.EncodeToString(sum[:]), at}, "\n")))
			if ecdsa.VerifyASN1(&key.PublicKey, digest[:], raw) {
				signedFor = tenant
			}
		}
		if signedFor != "tnt_e2e" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "drf_1", "claim_secret": "cs_1", "status": "confirmed"})
	}))
	defer kiffSrv.Close()
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"taf": map[string]any{"id": "taf-fixture0001"}})
	}))
	defer cloudSrv.Close()
	k, err := fixtureSession(context.Background(), kiffSrv.URL, "sess", base64.StdEncoding.EncodeToString(der), "", kiffSrv.Client())
	if err != nil {
		t.Fatal(err)
	}
	cloud := &client{Base: cloudSrv.URL, HTTP: cloudSrv.Client(), Auth: func(*http.Request, []byte) {}}
	if id, err := makeFixture(context.Background(), k, cloud, io.Discard); err != nil || id != "taf-fixture0001" {
		t.Fatalf("made %q, %v; the draft was signed for %q, want tnt_e2e", id, err, signedFor)
	}
}

// On a session held to an approval key, the fixture's draft is signed by that
// key (KIFF answers critical_key_required to the device key), and without
// E2E_APPROVAL_KEY nothing is sent.
func TestTheFixturesDraftIsSignedByTheApprovalKeyOnAKeySession(t *testing.T) {
	phone, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	approval, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	b64 := func(k *ecdsa.PrivateKey) string {
		der, _ := x509.MarshalPKCS8PrivateKey(k)
		return base64.StdEncoding.EncodeToString(der)
	}
	drafts, signedBy := 0, ""
	kiffSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/me" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tenant_id": "tnt_e2e", "approval_mode": "key"})
			return
		}
		drafts++
		body, _ := io.ReadAll(r.Body)
		var at, sig string
		for _, part := range strings.Split(r.Header.Get("KIFF-Device-Signature"), ",") {
			if v, ok := strings.CutPrefix(part, "t="); ok {
				at = v
			} else if v, ok := strings.CutPrefix(part, "v1="); ok {
				sig = v
			}
		}
		raw, _ := base64.StdEncoding.DecodeString(sig)
		sum := sha256.Sum256(body)
		digest := sha256.Sum256([]byte(strings.Join([]string{"kiff.request.v1", "tnt_e2e", r.Method, r.URL.Path, hex.EncodeToString(sum[:]), at}, "\n")))
		switch {
		case ecdsa.VerifyASN1(&approval.PublicKey, digest[:], raw):
			signedBy = "approval"
		case ecdsa.VerifyASN1(&phone.PublicKey, digest[:], raw):
			signedBy = "phone"
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "critical_key_required"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "drf_1", "claim_secret": "cs_1", "status": "confirmed"})
	}))
	defer kiffSrv.Close()
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"taf": map[string]any{"id": "taf-fixture0001"}})
	}))
	defer cloudSrv.Close()
	cloud := &client{Base: cloudSrv.URL, HTTP: cloudSrv.Client(), Auth: func(*http.Request, []byte) {}}

	if _, err := fixtureSession(context.Background(), kiffSrv.URL, "sess", b64(phone), "", kiffSrv.Client()); err == nil || drafts != 0 {
		t.Fatalf("a key session without E2E_APPROVAL_KEY gave %v after %d drafts, want an error before any", err, drafts)
	}
	k, err := fixtureSession(context.Background(), kiffSrv.URL, "sess", b64(phone), b64(approval), kiffSrv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if id, err := makeFixture(context.Background(), k, cloud, io.Discard); err != nil || id != "taf-fixture0001" || signedBy != "approval" {
		t.Fatalf("made %q, %v; signed by %q, want the approval key", id, err, signedBy)
	}
}
