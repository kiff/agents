package testaccount

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The digests are planque's own (kiff/planque internal/jcs, RFC 8785), so the
// test phone signs the digest KIFF and planque compute.
func TestTheCanonicalDigestIsPlanquesAndKIFFs(t *testing.T) {
	for raw, want := range map[string]string{
		`{"v":"kiff.profile.v1","operations":[{"tool":"reply","completes":{"event":"E","key":"delivery","timeout_s":60}}],"vendor":"Eval desk"}`: "f818f3ee4bbbffa88ed2d561e135f5dc709bd23196ee2b7f46ff97cba09caa24",
		`{"b":"<>&  ","a":"\u0001\u001f\t\"\\/é","ｱ":1,"😀":2,"z":[true,false,null,-0,0,123456789012345]}`:                                        "496c51aae86a90765637dc7358c8ad989e1570a2f84594268f1cdc1d0ba726da",
		`{"lines":[{"text":"Envoie une réponse — « ok »"}],"lang":"fr","v":"kiff.words.v2"}`:                                                     "12803a6e44b6fe37c406513b571b1943b8896ed4d3d56b59b44e1eb659e9bca9",
	} {
		got, err := CanonicalSHA256(json.RawMessage(raw))
		if err != nil || got != want {
			t.Fatalf("%s: %s %v", raw, got, err)
		}
	}
	for _, raw := range []string{`{"a":1.5}`, `{"a":1e3}`, `{"a":1}{}`, `{`} {
		if _, err := CanonicalSHA256(json.RawMessage(raw)); err == nil {
			t.Fatalf("%s taken", raw)
		}
	}
}

// The phone approves a profile only when KIFF's words hold: its answer's
// digests are the profile's and the words'.
func TestKIFFsWordsAreCheckedBeforeTheyAreSigned(t *testing.T) {
	profile := json.RawMessage(`{"vendor":"Eval desk","v":"kiff.profile.v1"}`)
	words := `{"v":"kiff.words.v2","lines":[{"text":"Sends a reply"}]}`
	p, _ := CanonicalSHA256(profile)
	w, _ := CanonicalSHA256(json.RawMessage(words))
	good := `{"words":` + words + `,"profile_sha256":"` + p + `","words_sha256":"` + w + `"}`
	if d, err := checkedWords(profile, []byte(good)); err != nil || d.ProfileSHA256 != p || d.WordsSHA256 != w {
		t.Fatalf("%+v %v", d, err)
	}
	for name, answer := range map[string]string{
		"another profile": strings.Replace(good, p, strings.Repeat("0", 64), 1),
		"other words":     strings.Replace(good, "Sends a reply", "Reads a ticket", 1),
		"words v3":        strings.Replace(good, "kiff.words.v2", "kiff.words.v3", 1),
		"no words":        `{"profile_sha256":"` + p + `","words_sha256":"` + w + `"}`,
	} {
		if _, err := checkedWords(profile, []byte(answer)); err == nil {
			t.Fatalf("%s: signed", name)
		}
	}
}

// fakeConnectorAccount is planque and KIFF as a connector agent's steps meet
// them.
type fakeConnectorAccount struct {
	mu       sync.Mutex
	calls    []string
	ask      map[string]any
	tools    map[string]any
	approved map[string]any
	trigger  map[string]any
	profile  json.RawMessage
	words    string
	digest   string
	// read is the catalog's pages read since the sign-in.
	read int
}

func (f *fakeConnectorAccount) account(t *testing.T) Account {
	var planqueURL string
	planque := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		f.calls = append(f.calls, "planque "+r.Method+" "+r.URL.Path)
		signed := r.Header.Get("Planque-Device-Signature") != ""
		setup := r.Header.Get("Authorization") == "Bearer setup_key"
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/accounts/tnt/catalog/connector:evalconnect:evaldesk/grants" && setup:
			_ = json.Unmarshal(b, &f.ask)
			_, _ = w.Write([]byte(`{"grant":{"id":"grt_c","digest":"d1"},"needs_key":false}`))
		case r.Method == "POST" && r.URL.Path == "/v1/accounts/tnt/grants/grt_c/approve" && signed:
			var body map[string]any
			_ = json.Unmarshal(b, &body)
			if body["digest"] == "d1" {
				_, _ = w.Write([]byte(`{"status":"pending","sign_in_url":"` + planqueURL + `/vendor/link"}`))
				return
			}
			f.approved = body
			_, _ = w.Write([]byte(`{"status":"connected"}`))
		case r.URL.Path == "/vendor/link":
			http.Redirect(w, r, "tafs://planque/signed-in?confirm=c0de", http.StatusFound)
		case r.Method == "POST" && r.URL.Path == "/v1/accounts/tnt/grants/grt_c/confirm" && signed && strings.Contains(string(b), "c0de"):
			_, _ = w.Write([]byte(`{"status":"listed"}`))
		case r.Method == "GET" && r.URL.Path == "/v1/accounts/tnt/grants/grt_c/catalog" && setup:
			// Two pages: the wanted tool is on the second, as planque keeps
			// each tool's definition only as it lists it.
			if r.URL.Query().Get("cursor") == "" {
				f.read = 1
				_, _ = w.Write([]byte(`{"tools":[{"name":"EVALDESK_LIST_TICKETS","slug":"EVALDESK_LIST_TICKETS"}],"unusable":[],"next_cursor":"p2"}`))
				return
			}
			if r.URL.Query().Get("cursor") == "p2" && f.read == 1 {
				f.read = 2
			}
			_, _ = w.Write([]byte(`{"tools":[{"name":"EVALDESK_SEND_REPLY_LATER","slug":"EVALDESK_SEND_REPLY_LATER"}],"unusable":[{"name":"EVALDESK_CLOSE","why":"the sign-in didn't grant close"}],"next_cursor":""}`))
		case r.Method == "POST" && r.URL.Path == "/v1/accounts/tnt/grants/grt_c/tools" && setup:
			if f.read != 2 {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"read the app's tool catalog before selecting this action"}`))
				return
			}
			_ = json.Unmarshal(b, &f.tools)
			f.digest = "d2"
		case r.Method == "GET" && r.URL.Path == "/v1/accounts/tnt/grants" && signed:
			raw, _ := json.Marshal(map[string]any{"grants": []any{map[string]any{"id": "grt_c", "digest": f.digest, "account": "ca_eval", "request": map[string]any{"profile": f.profile}}}})
			_, _ = w.Write(raw)
		case r.Method == "POST" && r.URL.Path == "/v1/accounts/tnt/grants/grt_c/triggers" && signed:
			_ = json.Unmarshal(b, &f.trigger)
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"id":"trg_1"}`))
		case r.Method == "DELETE" && r.URL.Path == "/v1/accounts/tnt/grants/grt_c":
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(404)
		}
	}))
	planqueURL = planque.URL
	kiff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		f.calls = append(f.calls, "kiff "+r.Method+" "+r.URL.Path)
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/profiles/words":
			p, _ := CanonicalSHA256(b)
			w2, _ := CanonicalSHA256(json.RawMessage(f.words))
			_, _ = w.Write([]byte(`{"words":` + f.words + `,"profile_sha256":"` + p + `","words_sha256":"` + w2 + `"}`))
		case r.Method == "POST" && r.URL.Path == "/v1/me/agent-drafts":
			_, _ = w.Write([]byte(`{"id":"drf_1","status":"confirmed","claim_secret":"s"}`))
		case r.Method == "POST" && r.URL.Path == "/v1/agent-drafts/drf_1/claim":
			_, _ = w.Write([]byte(`{"plaintext":"kiff_live_agent"}`))
		case strings.HasSuffix(r.URL.Path, "/archive"):
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(planque.Close)
	t.Cleanup(kiff.Close)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p := NewPhone(key, planque.URL, "tnt", planque.Client())
	signIn := p.SignIn
	p.SignIn = signIn
	return Account{Phone: p, KIFF: KIFFSession(kiff.URL, "session", "tnt", key, kiff.Client()), Setup: SetupClient(planque.URL, "setup_key", planque.Client())}
}

var connectorSpec = ConnectorSpec{ID: "eval-waits-1a2b", Label: "Waits (Eval)", Provider: "evalconnect", Toolkit: "evaldesk",
	Tools:   []ConnectorTool{{Slug: "EVALDESK_SEND_REPLY_LATER", Name: "reply_later", Title: "Send a reply"}},
	Profile: json.RawMessage(`{"v":"kiff.profile.v1","vendor":"evaldesk"}`),
	Events:  []ConnectorEvent{{Slug: "EVALDESK_REPLY_DELIVERED"}},
	Cards:   []map[string]any{{"title": "Replies"}}}

// A connector agent is made as the owner connects an app: the ask, the
// approval and the vendor's sign-in, the tools with their profile, KIFF's
// words checked and both digests signed, the event subscribed on the
// connected account, then the Cards and the key.
func TestAConnectorAgentIsMadeAsTheOwnerConnectsAnApp(t *testing.T) {
	f := &fakeConnectorAccount{profile: connectorSpec.Profile, words: `{"v":"kiff.words.v2","lines":[]}`}
	a := f.account(t)
	a.Phone.SignIn = func(ctx context.Context, link string) (string, error) {
		hc := a.Phone.Planque.HTTP
		c := *hc
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		res, err := c.Get(link)
		if err != nil {
			return "", err
		}
		res.Body.Close()
		return strings.TrimPrefix(res.Header.Get("Location"), "tafs://planque/signed-in?confirm="), nil
	}
	ag, err := a.NewConnectorAgent(context.Background(), connectorSpec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ag.ID != "eval-waits-1a2b" || ag.Grant != "grt_c" || ag.Key != "kiff_live_agent" {
		t.Fatalf("%+v", ag)
	}
	if f.ask["agent"] != "eval-waits-1a2b" || f.ask["new_sign_in"] != true {
		t.Fatalf("ask %v", f.ask)
	}
	if tools, _ := f.tools["tools"].([]any); len(tools) != 1 || tools[0].(map[string]any)["tool"] != "EVALDESK_SEND_REPLY_LATER" {
		t.Fatalf("tools %v", f.tools)
	}
	p, _ := CanonicalSHA256(connectorSpec.Profile)
	if kp, _ := f.approved["kiff_profile"].(map[string]any); f.approved["digest"] != "d2" || kp["profile_sha256"] != p {
		t.Fatalf("approved %v", f.approved)
	}
	if f.trigger["account"] != "ca_eval" || f.trigger["slug"] != "EVALDESK_REPLY_DELIVERED" {
		t.Fatalf("trigger %v", f.trigger)
	}
	order := []string{"planque POST /v1/accounts/tnt/catalog/connector:evalconnect:evaldesk/grants", "planque POST /v1/accounts/tnt/grants/grt_c/approve",
		"planque GET /vendor/link", "planque POST /v1/accounts/tnt/grants/grt_c/confirm",
		"planque GET /v1/accounts/tnt/grants/grt_c/catalog", "planque GET /v1/accounts/tnt/grants/grt_c/catalog", "planque POST /v1/accounts/tnt/grants/grt_c/tools",
		"planque GET /v1/accounts/tnt/grants", "kiff POST /v1/profiles/words", "planque POST /v1/accounts/tnt/grants/grt_c/approve",
		"planque GET /v1/accounts/tnt/grants", "planque POST /v1/accounts/tnt/grants/grt_c/triggers", "kiff POST /v1/me/agent-drafts", "kiff POST /v1/agent-drafts/drf_1/claim"}
	if !slices.Equal(f.calls, order) {
		t.Fatalf("calls:\n%s", strings.Join(f.calls, "\n"))
	}
}

// KIFF's words that don't hold stop the agent before anything is approved,
// and what was made is taken back.
func TestAConnectorAgentStopsOnWordsThatDontHold(t *testing.T) {
	f := &fakeConnectorAccount{profile: connectorSpec.Profile, words: `{"v":"kiff.words.v9","lines":[]}`}
	a := f.account(t)
	a.Phone.SignIn = func(context.Context, string) (string, error) { return "c0de", nil }
	if _, err := a.NewConnectorAgent(context.Background(), connectorSpec, nil); err == nil || !strings.Contains(err.Error(), "KIFF's words") {
		t.Fatalf("%v", err)
	}
	if f.approved != nil || f.trigger != nil {
		t.Fatalf("approved %v, trigger %v", f.approved, f.trigger)
	}
	if !slices.Contains(f.calls, "planque DELETE /v1/accounts/tnt/grants/grt_c") || !slices.Contains(f.calls, "kiff POST /v1/me/agents/eval-waits-1a2b/archive") {
		t.Fatalf("not taken back: %v", f.calls)
	}
}

// A tool the app's catalog doesn't offer, or lists as one its sign-in can't
// run, stops the agent before any tool is selected, with planque's why, and
// what came before is taken back.
func TestAConnectorAgentStopsOnAToolItsCatalogDoesntOffer(t *testing.T) {
	for _, c := range []struct{ slug, want string }{
		{"EVALDESK_CLOSE", "can't run EVALDESK_CLOSE: the sign-in didn't grant close"},
		{"EVALDESK_REFUND", "doesn't offer EVALDESK_REFUND"},
	} {
		f := &fakeConnectorAccount{profile: connectorSpec.Profile, words: `{"v":"kiff.words.v2","lines":[]}`}
		a := f.account(t)
		a.Phone.SignIn = func(context.Context, string) (string, error) { return "c0de", nil }
		spec := connectorSpec
		spec.Tools = []ConnectorTool{{Slug: c.slug, Name: "x", Title: "X"}}
		if _, err := a.NewConnectorAgent(context.Background(), spec, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", c.slug, err)
		}
		if f.tools != nil || slices.Contains(f.calls, "planque POST /v1/accounts/tnt/grants/grt_c/tools") {
			t.Fatalf("%s: tools selected: %v", c.slug, f.calls)
		}
		if !slices.Contains(f.calls, "planque DELETE /v1/accounts/tnt/grants/grt_c") {
			t.Fatalf("%s: not taken back: %v", c.slug, f.calls)
		}
	}
}
