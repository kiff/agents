package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

func testKeyB64(t *testing.T) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

// The judge, and the seeder the same way, is a new agent with no Card, drafted on the session the test holds and signed
// by the approval key, and its key claimed: two lines written, nothing printed. An account where that agent exists is
// left as it is, the other agent of the two doesn't stand for it, and a key that isn't an agent's alone is never written.
func TestTheJudgeIsMadeWithNoCardAndItsKeyWrittenAlone(t *testing.T) {
	for _, who := range []minted{judgeAgent, seederAgent} {
		t.Run(who.ID, func(t *testing.T) { madeWithNoCard(t, who) })
	}
}

func madeWithNoCard(t *testing.T, who minted) {
	other := map[string]string{judgeAgentID: seederAgentID, seederAgentID: judgeAgentID}[who.ID]
	phone, approval := testKeyB64(t), testKeyB64(t)
	der, _ := base64.StdEncoding.DecodeString(approval)
	ak, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := testaccount.KeyFingerprint(&ak.(*ecdsa.PrivateKey).PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		agents string
		roles  []any
		want   string // the error's words, or "" when the key is written
	}{
		{"made", `[{"id":"setup"},{"id":"` + other + `"}]`, []any{"gateway_agent"}, ""},
		{"exists", `[{"id":"setup"},{"id":"` + who.ID + `"}]`, []any{"gateway_agent"}, "exists already"},
		{"wrong role", `[{"id":"setup"}]`, []any{"setup_reader"}, "gateway_agent alone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var drafted map[string]any
			var signed bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/me":
					_, _ = w.Write([]byte(`{"tenant_id":"t-test","approval_mode":"key"}`))
				case "/v1/me/device/approval-key":
					// The session holds the approval key already: KIFF answers 409 with its fingerprint.
					w.WriteHeader(http.StatusConflict)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "approval_key_set", "fingerprint": fp})
				case "/v1/me/agents":
					_, _ = w.Write([]byte(`{"agents":` + c.agents + `}`))
				case "/v1/me/agent-drafts":
					_ = json.NewDecoder(r.Body).Decode(&drafted)
					signed = r.Header.Get("Authorization") == "Bearer sess-held" && r.Header.Get("KIFF-Device-Signature") != ""
					_ = json.NewEncoder(w).Encode(map[string]string{"id": "drf_j", "claim_secret": "cs", "status": "confirmed"})
				case "/v1/agent-drafts/drf_j/claim":
					if r.Header.Get("Authorization") != "Bearer cs" {
						t.Errorf("claimed with %q", r.Header.Get("Authorization"))
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"plaintext": "judge-key-1", "roles": c.roles})
				default:
					t.Errorf("asked %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			var out, say bytes.Buffer
			err := mintAgent(context.Background(), who, srv.URL, "sess-held", phone, approval, srv.Client(), &out, &say)
			if strings.Contains(say.String(), "judge-key-1") || strings.Contains(say.String(), "sess-held") {
				t.Fatalf("printed a secret: %q", say.String())
			}
			if c.want != "" {
				if err == nil || !strings.Contains(err.Error(), c.want) || out.Len() != 0 {
					t.Fatalf("err %v, wrote %q; want %q and nothing written", err, out.String(), c.want)
				}
				if c.name == "exists" && drafted != nil {
					t.Fatalf("drafted %v for an account that has its judge", drafted)
				}
				return
			}
			if err != nil || !signed {
				t.Fatalf("err %v, draft signed %v", err, signed)
			}
			if drafted["agent_id"] != who.ID || drafted["label"] != who.Label || drafted["no_tools"] != true || len(drafted["cards"].([]any)) != 0 {
				t.Fatalf("drafted %v; want the %s, no tools, no Cards", drafted, who.ID)
			}
			if want := who.ID + "\njudge-key-1\n"; out.String() != want {
				t.Fatalf("wrote %q, want the agent and its key", out.String())
			}
		})
	}
	if err := mintAgent(context.Background(), who, "http://unused.invalid", "sess", phone, "", nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("no approval key: no error")
	}
}
