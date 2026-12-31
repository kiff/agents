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
	"os"
	"path/filepath"
	"slices"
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
		name    string
		agents  string
		roles   []any
		replace bool
		stays   bool   // a revoked key still listed after its revoke
		refused bool   // KIFF refuses the draft, as it does for an agent that holds Cards
		want    string // the error's words, or "" when the key is written
	}{
		{"made", `[{"id":"setup"},{"id":"` + other + `"}]`, []any{"gateway_agent"}, false, false, false, ""},
		{"exists", `[{"id":"setup"},{"id":"` + who.ID + `"}]`, []any{"gateway_agent"}, false, false, false, "exists already"},
		{"wrong role", `[{"id":"setup"}]`, []any{"setup_reader"}, false, false, false, "gateway_agent alone"},
		{"replaced", `[{"id":"setup"},{"id":"` + who.ID + `"}]`, []any{"gateway_agent"}, true, false, false, ""},
		{"a revoke that doesn't hold", `[{"id":"setup"},{"id":"` + who.ID + `"}]`, []any{"gateway_agent"}, true, true, false, "still stand"},
		{"a draft KIFF refuses", `[{"id":"setup"},{"id":"` + who.ID + `"}]`, []any{"gateway_agent"}, true, false, true, "draft"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var drafted map[string]any
			var signed bool
			// The account's keys: two of this agent's, the other agent's one, and the account's own.
			keys := map[string]string{"key-agent-0a11": who.ID, "key-agent-0a22": who.ID, "key-other-0o99": other, "key-acct-0c33": ""}
			var revoked, asked []string
			unsigned, claimed := false, false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				asked = append(asked, r.Method+" "+r.URL.Path)
				switch r.URL.Path {
				case "/v1/me":
					_, _ = w.Write([]byte(`{"tenant_id":"t-test","approval_mode":"key"}`))
				case "/v1/me/device/approval-key":
					// The session holds the approval key already: KIFF answers 409 with its fingerprint.
					w.WriteHeader(http.StatusConflict)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "approval_key_set", "fingerprint": fp})
				case "/v1/me/agents":
					_, _ = w.Write([]byte(`{"agents":` + c.agents + `}`))
				case "/v1/keys":
					var list []map[string]string
					for id, agent := range keys {
						list = append(list, map[string]string{"id": id, "agent_id": agent})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"keys": list})
				case "/v1/me/agent-drafts":
					_ = json.NewDecoder(r.Body).Decode(&drafted)
					signed = r.Header.Get("Authorization") == "Bearer sess-held" && r.Header.Get("KIFF-Device-Signature") != ""
					if c.refused {
						w.WriteHeader(http.StatusConflict)
						_ = json.NewEncoder(w).Encode(map[string]string{"error": "this agent already holds Cards; a draft with no_tools starts a new agent"})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"id": "drf_j", "claim_secret": "cs", "status": "confirmed"})
				case "/v1/agent-drafts/drf_j/claim":
					if r.Header.Get("Authorization") != "Bearer cs" {
						t.Errorf("claimed with %q", r.Header.Get("Authorization"))
					}
					claimed = true
					_ = json.NewEncoder(w).Encode(map[string]any{"plaintext": "judge-key-1", "roles": c.roles})
				default:
					if id, ok := strings.CutPrefix(r.URL.Path, "/v1/keys/"); ok && r.Method == http.MethodDelete {
						if r.Header.Get("KIFF-Device-Signature") == "" {
							unsigned = true
						}
						revoked = append(revoked, id)
						if !c.stays {
							delete(keys, id)
						}
						_, _ = w.Write([]byte(`{}`))
						return
					}
					t.Errorf("asked %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			var out, say bytes.Buffer
			err := mintAgent(context.Background(), who, srv.URL, "sess-held", phone, approval, c.replace, srv.Client(), &out, &say)
			if strings.Contains(say.String(), "judge-key-1") || strings.Contains(say.String(), "sess-held") {
				t.Fatalf("printed a secret: %q", say.String())
			}
			if c.want != "" {
				if err == nil || !strings.Contains(err.Error(), c.want) || out.Len() != 0 {
					t.Fatalf("err %v, wrote %q; want %q and nothing written", err, out.String(), c.want)
				}
				if c.name == "exists" && (drafted != nil || len(revoked) > 0) {
					t.Fatalf("drafted %v, revoked %v, for an account that has its agent, with no replace", drafted, revoked)
				}
				if c.stays && (claimed || !strings.Contains(err.Error(), "…0a11") || strings.Contains(err.Error(), "key-agent")) {
					t.Fatalf("claimed %v, said %v, with a key of the %s still standing; want nothing claimed, and it named by its last four", claimed, err, who.ID)
				}
				if c.refused && (len(revoked) > 0 || claimed) {
					t.Fatalf("revoked %v, claimed %v, on a draft KIFF refused; want the old keys as they were", revoked, claimed)
				}
				return
			}
			// The draft first, then each revoke, then the claim.
			draft, claim := slices.Index(asked, "POST /v1/me/agent-drafts"), slices.Index(asked, "POST /v1/agent-drafts/drf_j/claim")
			for i, a := range asked {
				if strings.HasPrefix(a, "DELETE ") && (i < draft || i > claim) {
					t.Fatalf("asked %v; want the draft, then each revoke, then the claim", asked)
				}
			}
			slices.Sort(revoked)
			if c.replace && (strings.Join(revoked, ",") != "key-agent-0a11,key-agent-0a22" || unsigned) {
				t.Fatalf("revoked %v, unsigned %v; want the %s's two keys alone, each signed", revoked, unsigned, who.ID)
			}
			if !c.replace && len(revoked) > 0 {
				t.Fatalf("revoked %v with no replace", revoked)
			}
			if strings.Contains(say.String(), "key-agent") {
				t.Fatalf("printed a key's whole id: %q", say.String())
			}
			if c.replace && !strings.Contains(say.String(), "…0a11, …0a22") {
				t.Fatalf("said %q; want the revoked keys by their last four", say.String())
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
	if err := mintAgent(context.Background(), who, "http://unused.invalid", "sess", phone, "", false, nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("no approval key: no error")
	}
}

// The key workflow replaces an agent's key only when asked: its replace input is false unless set, reaches the script by
// the environment alone, and passes -replace only when it's true; no input reaches a script but by the environment.
func TestTheKeyWorkflowReplacesOnlyWhenAsked(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/e2e-judge-key.yml")
	if err != nil {
		t.Fatal(err)
	}
	wf := string(b)
	for _, want := range []string{"      replace:\n", "        type: boolean\n        default: false\n", "REPLACE: ${{ inputs.replace }}",
		`replace=(); [ "$REPLACE" = true ] && replace=(-replace)`, `"$RUNNER_TEMP/e2e" "${replace[@]}" "-$AGENT-key"`,
		"  group: test-account-2\n", "    environment: test\n"} {
		if !strings.Contains(wf, want) {
			t.Errorf("e2e-judge-key.yml is missing %q", want)
		}
	}
	for _, line := range strings.Split(wf, "\n") {
		l := strings.TrimSpace(line)
		// The artifact's name takes the agent, a choice of two, outside any script.
		if strings.Contains(l, "inputs.") && !strings.HasPrefix(l, "AGENT: ") && !strings.HasPrefix(l, "REPLACE: ") && l != "name: e2e-${{ inputs.agent }}-key" {
			t.Errorf("an input is used outside the environment: %s", l)
		}
	}
}

// -replace mints nothing alone, and nothing is revoked off the test stack: both refuse before any request.
func TestReplaceRefusesBeforeAnyRequest(t *testing.T) {
	f := filepath.Join(t.TempDir(), "key")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-replace"}, "-replace goes with -judge-key or -seeder-key"},
		{[]string{"-seeder-key", f, "-replace"}, "test stack alone"},
		{[]string{"-judge-key", f, "-replace"}, "test stack alone"},
	} {
		err := run(context.Background(), c.args, &redacting{w: &bytes.Buffer{}}, func(string) string { return "" })
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
}
