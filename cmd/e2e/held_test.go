package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/kiff/agents/session"
)

// The owner's answer is signed as the tafs app signs it (kiff/tafs
// KIFFClient.answerMessage) and as KIFF checks it (auth.VerifyAnswer): the
// eight lines of kiff.answer.v1, no next step or note, base64 DER ECDSA over
// their SHA-256 with the phone's P-256 key.
func TestTheOwnersAnswerIsSignedAsTheAppSignsIt(t *testing.T) {
	msg := answerMessage("t_01", "exc_9", "approve-once", 3, "2026-10-18T14:00:00Z")
	if want := "kiff.answer.v1\nt_01\nexc_9\napprove-once\n\n\n3\n2026-10-18T14:00:00Z"; string(msg) != want {
		t.Fatalf("message %q, want %q", msg, want)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := signAnswer(key, msg)
	if err != nil {
		t.Fatal(err)
	}
	der, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(msg)
	if !ecdsa.VerifyASN1(&key.PublicKey, digest[:], der) {
		t.Fatal("KIFF's check would refuse the signature")
	}
	other := sha256.Sum256(answerMessage("t_01", "exc_9", "reject", 3, "2026-10-18T14:00:00Z"))
	if ecdsa.VerifyASN1(&key.PublicKey, other[:], der) {
		t.Fatal("an approval's signature verifies as a rejection")
	}
}

// An answer is signed with the key KIFF checks it against (kiff/cloud
// handlers/mandate_exceptions.go): from a phone that holds an approval key,
// approve-once and change-card are that key's and reject the device key's;
// with none, the device key's. KIFF here does as KIFF does, so a harness that
// signs approve-once with the device key fails here, not in an Eval (Eval
// 49989069100: approval_key_required, the taf half stopped).
func TestEachAnswerIsSignedWithTheKeyKIFFChecks(t *testing.T) {
	device, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	approval, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if answerKey("approve-once", device, approval) != approval || answerKey("change-card", device, approval) != approval ||
		answerKey("reject", device, approval) != device {
		t.Fatal("with an approval key: approve-once and change-card are its, reject the device key's")
	}
	for _, a := range []string{"approve-once", "change-card", "reject"} {
		if answerKey(a, device, nil) != device {
			t.Fatalf("with no approval key, %s is the device key's", a)
		}
	}
	for _, c := range []struct {
		what     string
		approval *ecdsa.PrivateKey
		answer   string
	}{
		{"approve-once, approval key held", approval, "approve-once"},
		{"reject, approval key held", approval, "reject"},
		{"approve-once, no approval key", nil, "approve-once"},
		{"reject, no approval key", nil, "reject"},
	} {
		t.Run(c.what, func(t *testing.T) {
			answered := ""
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				const path = "/v1/me/card-exceptions/exc_9"
				if r.Method == http.MethodGet && r.URL.Path == path {
					_ = json.NewEncoder(w).Encode(map[string]any{"status": "held", "accounting_version": 3})
					return
				}
				answer, ok := strings.CutPrefix(r.URL.Path, path+"/")
				if r.Method != http.MethodPost || !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				var body struct {
					Signature *struct {
						SignedAt string `json:"signed_at"`
						Value    string `json:"value"`
					} `json:"signature"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Signature == nil {
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"error":"signature_required"}`))
					return
				}
				// KIFF's check: a granting answer from a session held to its approval key is that key's.
				grants := answer == "approve-once" || answer == "change-card"
				key, held := device, grants && c.approval != nil
				if held {
					key = c.approval
				}
				der, _ := base64.StdEncoding.DecodeString(body.Signature.Value)
				digest := sha256.Sum256([]byte(strings.Join([]string{"kiff.answer.v1", "t_01", "exc_9", answer, "", "", strconv.Itoa(3), body.Signature.SignedAt}, "\n")))
				if !ecdsa.VerifyASN1(&key.PublicKey, digest[:], der) {
					w.WriteHeader(http.StatusForbidden)
					code := "signature_invalid"
					if held {
						code = "approval_key_required"
					}
					_, _ = w.Write([]byte(`{"error":"` + code + `"}`))
					return
				}
				answered = answer
				_, _ = w.Write([]byte(`{"status":"answered"}`))
			}))
			defer srv.Close()
			tt := &test{tenant: "t_01", pk: device, kiff: &client{Base: srv.URL, HTTP: srv.Client()}, phone: &phone{Key: device, ApprovalKey: c.approval}}
			if err := tt.answerHold(context.Background(), "exc_9", c.answer); err != nil || answered != c.answer {
				t.Fatalf("KIFF refused the phone's %s: %v", c.answer, err)
			}
		})
	}
}

// The refused half of the R-3005 test reads the run's Called record, which
// stays after the run ends; its ToolCall events are gone by then. A run that
// truly skipped the look-up fails it, and so does one whose only record of
// the look-up is a ToolCall event.
func TestTheLookUpCheckReadsCalledAndCanFail(t *testing.T) {
	ev := func(run string, kind session.EventKind, body string) session.Event {
		return session.Event{Run: run, Kind: kind, Body: json.RawMessage(body)}
	}
	reads := []string{"retrieve_charge_ab12"} // the grant's name for its charge read
	for _, c := range []struct {
		what   string
		events []session.Event
		want   bool
	}{
		{"looked up, then refused", []session.Event{
			ev("r1", session.Called, `{"tool":"stripe_retrieve_charge_ab12","outcome":"done"}`),
			ev("r1", session.Called, `{"tool":"stripe_create_refund_ab12","outcome":"held"}`),
		}, true},
		{"skipped the look-up", []session.Event{
			ev("r1", session.Called, `{"tool":"stripe_create_refund_ab12","outcome":"held"}`),
		}, false},
		{"the look-up only as a ToolCall", []session.Event{
			ev("r1", session.ToolCall, `{"tool":"stripe_retrieve_charge_ab12"}`),
			ev("r1", session.Called, `{"tool":"stripe_create_refund_ab12","outcome":"held"}`),
		}, false},
		{"looked up in another run", []session.Event{
			ev("r0", session.Called, `{"tool":"stripe_retrieve_charge_ab12","outcome":"done"}`),
			ev("r1", session.Called, `{"tool":"stripe_create_refund_ab12","outcome":"held"}`),
		}, false},
	} {
		tools, err := calledIn(c.events, "r1")
		if err != nil {
			t.Fatal(err)
		}
		if got := lookedUp(tools, reads); got != c.want {
			t.Errorf("%s: looked up %v, want %v (calls %v)", c.what, got, c.want, tools)
		}
	}
}
