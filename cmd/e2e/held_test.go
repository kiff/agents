package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The owner's answer is signed as the tafs app signs it (kiff/tafs
// KIFFClient.answerMessage) and as KIFF checks it (auth.VerifyAnswer): the
// eight lines of kiff.answer.v1, no next step or note, base64 DER ECDSA over
// their SHA-256 with the phone's P-256 key.
func TestTheOwnersAnswerIsSignedAsTheAppSignsIt(t *testing.T) {
	msg := answerMessage("t_01", "exc_9", "approve-once", 3, "2026-10-18T14:00:00Z", "")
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
	other := sha256.Sum256(answerMessage("t_01", "exc_9", "reject", 3, "2026-10-18T14:00:00Z", ""))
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

// The yes is to this taf's held calls alone, once each, and the run that waits on it is told right after, as an app tells it.
// Then it's watched until KIFF has seen each made.
func TestTheYesIsToThisTafsHeldCallsOnce(t *testing.T) {
	now := func(mine string) []heldCall {
		return []heldCall{{"exc_mine", "deposits", mine}, {"exc_other", "refunds", "held"}, {"exc_old", "deposits", "rejected"}}
	}
	reads, answered := [][]heldCall{now("held"), now("approved"), now("consumed")}, []string{}
	h := heldCalls{
		list: func(context.Context) ([]heldCall, error) {
			r := reads[0]
			reads = reads[1:]
			return r, nil
		},
		answer: func(_ context.Context, id, answer string) error {
			answered = append(answered, id+" "+answer)
			return nil
		},
		goOn: func(_ context.Context, id string) (bool, error) {
			answered = append(answered, id+" goes on")
			return true, nil
		},
	}
	n, err := h.approve(context.Background(), "deposits", time.Minute, noWait)
	if err != nil || n != 1 || !slices.Equal(answered, []string{"exc_mine approve-once", "exc_mine goes on"}) || len(reads) != 0 {
		t.Fatalf("%d, answered %v, %d reads left, %v", n, answered, len(reads), err)
	}
	// One that's approved and never made is said so.
	h.list = func(context.Context) ([]heldCall, error) { return now("held"), nil }
	stop := func(context.Context) error { return context.DeadlineExceeded }
	if n, err := h.approve(context.Background(), "deposits", time.Minute, stop); n != 1 || !errors.Is(err, errNotMade) {
		t.Fatalf("approved %d and never made: %v", n, err)
	}
	// One whose run can't be told is a fault of its own, and not a call that was never made.
	h.goOn = func(context.Context, string) (bool, error) { return false, errors.New("no way through") }
	if n, err := h.approve(context.Background(), "deposits", time.Minute, stop); n != 1 || err == nil || errors.Is(err, errNotMade) {
		t.Fatalf("approved %d and its run not told: %v", n, err)
	}
}

// A run that couldn't hear of the yes yet is told again until it does, and one that never does isn't said as a call never made.
func TestARunThatDidntHearTheYesIsToldAgain(t *testing.T) {
	held := []heldCall{{"exc_1", "deposits", "approved"}}
	told := 0
	h := heldCalls{
		list: func(context.Context) ([]heldCall, error) {
			if told >= 3 {
				return []heldCall{{"exc_1", "deposits", "consumed"}}, nil
			}
			return held, nil
		},
		answer: func(context.Context, string, string) error { held[0].Status = "approved"; return nil },
		goOn:   func(context.Context, string) (bool, error) { told++; return told >= 3, nil },
	}
	held[0].Status = "held"
	rounds := 0 // the watch ends by itself, so a run that's never told fails and doesn't hang
	some := func(context.Context) error {
		if rounds++; rounds > 9 {
			return context.DeadlineExceeded
		}
		return nil
	}
	if n, err := h.approve(context.Background(), "deposits", time.Minute, some); n != 1 || err != nil || told != 3 {
		t.Fatalf("approved %d, told %d times, %v; want it told until it heard, and no more", n, told, err)
	}
	held[0].Status = "held"
	h.goOn = func(context.Context, string) (bool, error) { return false, nil }
	h.list = func(context.Context) ([]heldCall, error) { return held, nil }
	stop := func(context.Context) error { return context.DeadlineExceeded }
	if _, err := h.approve(context.Background(), "deposits", time.Minute, stop); !errors.Is(err, errNotHeard) || errors.Is(err, errNotMade) {
		t.Fatalf("never heard: %v; want errNotHeard alone", err)
	}
}

// After a yes the run is told by the app's own route, as the person. One that went on already is no fault; any other refusal is.
func TestTheRunThatWaitedIsToldOfTheYes(t *testing.T) {
	for name, c := range map[string]struct {
		status       int
		body         string
		heard, fails bool
	}{
		"it goes on":                   {http.StatusOK, `{"status":"running"}`, true, false},
		"KIFF's answer isn't read yet": {http.StatusOK, `{"status":"waiting"}`, false, false},
		"it went on already":           {http.StatusConflict, `{}`, true, false},
		"no run waits on it":           {http.StatusNotFound, `{}`, false, true},
		"it isn't theirs":              {http.StatusForbidden, `{}`, false, true},
	} {
		var asked string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked = r.Method + " " + r.URL.EscapedPath() + " " + r.Header.Get("Authorization")
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		tt := &test{cfg: config{cloud: srv.URL + "/", session: "person"}, hc: srv.Client()}
		heard, err := (&liveWeeklyChat{t: tt}).goOnHeld(context.Background(), "taf_1", "exc/9")
		srv.Close()
		if asked != "POST /v1/tafs/taf_1/holds/exc%2F9/continue Bearer person" || heard != c.heard || (err != nil) != c.fails {
			t.Errorf("%s: asked %q, heard %v, %v", name, asked, heard, err)
		}
	}
}
