package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/eval"
)

// fakeReadsAgain is KIFF's preview of Setup's read Card and planque's
// approve, as the harness calls them for Setup's reads asked again.
type fakeReadsAgain struct {
	mu            sync.Mutex
	view          map[string]any // the preview with no picks
	preview       map[string]any // the preview with kind=<tool>:read
	picked        [][]string     // each preview's kind= values
	tools         [][]string     // each preview's tool= values
	approved      []map[string]any
	signed        []string // each approve's signature header
	by            []string // which of the phone's keys signed each approve: "device", "approval" or ""
	grants        []testaccount.Grant
	noApprovalKey bool // the phone holds no approval key
}

func (f *fakeReadsAgain) world(t *testing.T) *test {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	approval, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me/setup-reads/preview":
			if r.URL.Query().Get("grant") != "grt_1" {
				http.Error(w, `{"error":"another grant"}`, http.StatusBadRequest)
				return
			}
			f.picked = append(f.picked, r.URL.Query()["kind"])
			f.tools = append(f.tools, r.URL.Query()["tool"])
			if len(r.URL.Query()["kind"]) > 0 {
				_ = json.NewEncoder(w).Encode(f.preview)
				return
			}
			_ = json.NewEncoder(w).Encode(f.view)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/accounts/tnt_e2e/grants":
			b, _ := json.Marshal(map[string]any{"grants": f.grants})
			_, _ = w.Write(b)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/accounts/tnt_e2e/grants/grt_1/approve":
			raw, _ := io.ReadAll(r.Body)
			body := map[string]any{}
			_ = json.Unmarshal(raw, &body)
			f.approved = append(f.approved, body)
			f.signed = append(f.signed, r.Header.Get("Planque-Device-Signature"))
			f.by = append(f.by, planqueSigner(r, raw, srv.URL, "tnt_e2e", map[string]*ecdsa.PrivateKey{"device": key, "approval": approval}))
			_, _ = w.Write([]byte(`{"id":"grt_1","status":"connected"}`))
		default:
			http.Error(w, `{"error":"not here"}`, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	out := &redacting{w: &strings.Builder{}}
	phone := testaccount.NewPhone(key, srv.URL, "tnt_e2e", srv.Client())
	if !f.noApprovalKey {
		phone.ApprovalKey = approval
	}
	return &test{out: out, cfg: config{log: out}, kiff: &client{Base: srv.URL, HTTP: srv.Client()}, phone: phone}
}

// planqueSigner is which of keys signed r (planque.request.v1, as planque
// checks it), or "" for none.
func planqueSigner(r *http.Request, body []byte, base, tenant string, keys map[string]*ecdsa.PrivateKey) string {
	var at, sig string
	for _, part := range strings.Split(r.Header.Get("Planque-Device-Signature"), ",") {
		k, v, _ := strings.Cut(part, "=")
		switch k {
		case "t":
			at = v
		case "v1":
			sig = v
		}
	}
	der, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(body)
	msg := strings.Join([]string{"planque.request.v1", base, tenant, r.Method, r.URL.RequestURI(), hex.EncodeToString(sum[:]), at}, "\n")
	digest := sha256.Sum256([]byte(msg))
	for name, k := range keys {
		if ecdsa.VerifyASN1(&k.PublicKey, digest[:], der) {
			return name
		}
	}
	return ""
}

// grantAskedAgain is a connected Stripe grant whose Setup's reads Coach asked
// for again, waiting for the owner.
func grantAskedAgain(tools ...string) testaccount.Grant {
	g := testaccount.Grant{ID: "grt_1", Status: "connected", SignedIn: true}
	g.SetupReadsAsk = &struct {
		Tools  []string `json:"tools"`
		Digest string   `json:"digest"`
	}{Tools: tools, Digest: "sha256:reask-1"}
	return g
}

// Setup's read Card as KIFF's preview gives it: Stripe's describing read,
// which KIFF holds as unknown and its vendor marks read-only (a read floor),
// and a read KIFF classes read already.
func setupReadsView() map[string]any {
	return map[string]any{"id": "setup-reads-grt_1", "kinds_said": "sha256:shown-without-picks", "grants": []any{
		map[string]any{"action": "stripe_api_details_x1", "tool_class": "irreversible", "kind_floor": "read", "kind_unknown": true},
		map[string]any{"action": "stripe_list_charges_x1", "tool_class": "read", "kind_floor": "read"},
	}}
}

// A closed setup read opens only on the owner's approve of the reads asked
// again, by the re-ask's own digest: there the owner says only reads where
// KIFF's preview offers it, with the digest of the preview read with exactly
// those picks, by Setup's read Card's id, signed as every planque call of the
// test phone is (planque.request.v1).
func TestTheOwnerSaysOnlyReadsOnSetupsReadsAskedAgain(t *testing.T) {
	f := &fakeReadsAgain{view: setupReadsView(), preview: map[string]any{"id": "setup-reads-grt_1", "kinds_said": "sha256:read-with-picks"}}
	tt := f.world(t)
	status, err := tt.approveReadsAgain(context.Background(), grantAskedAgain("stripe_api_details_x1", "stripe_list_charges_x1"))
	if err != nil || status != "connected" {
		t.Fatal(status, err)
	}
	if len(f.picked) != 2 || len(f.picked[0]) != 0 || !slices.Equal(f.picked[1], []string{"stripe_api_details_x1:read"}) ||
		!slices.Equal(f.tools[1], []string{"stripe_api_details_x1", "stripe_list_charges_x1"}) {
		t.Fatalf("previews read with %q, tools %q", f.picked, f.tools)
	}
	want := `{"digest":"sha256:reask-1","kinds":{"stripe_api_details_x1":"read"},"kinds_said":{"setup-reads-grt_1":"sha256:read-with-picks"}}`
	if got, _ := json.Marshal(f.approved); len(f.approved) != 1 || string(got) != "["+want+"]" {
		t.Fatalf("approved with %s", got)
	}
	if !strings.HasPrefix(f.signed[0], "t=") || !strings.Contains(f.signed[0], ",v1=") {
		t.Fatalf("the approve wasn't signed by the phone: %q", f.signed[0])
	}
	// KIFF takes the owner's picks only from the approval key (setup_reads.go, checkApprovalKey).
	if f.by[0] != "approval" {
		t.Fatalf("the approve with the owner's picks was signed by %q, want the approval key", f.by[0])
	}
	if !slices.Equal(tt.ownerReads, []string{"stripe_api_details_x1"}) {
		t.Fatalf("recorded %q", tt.ownerReads)
	}
}

// Nothing is picked where KIFF's preview offers no read, or offers it on a
// tool the re-ask didn't ask for: the approve is the re-ask's digest alone,
// with no second preview. A preview with picks that gives no digest for
// Setup's read Card approves nothing.
func TestNoReadIsPickedOnReadsAskedAgainWhereKIFFOffersNone(t *testing.T) {
	known := map[string]any{"id": "setup-reads-grt_1", "grants": []any{
		map[string]any{"action": "stripe_api_details_x1", "tool_class": "irreversible", "kind_floor": "read", "kind_unknown": false},
		map[string]any{"action": "other_tool_x1", "tool_class": "irreversible", "kind_floor": "read", "kind_unknown": true},
		map[string]any{"action": "unclassed_x1", "kind_floor": "read"},
	}}
	f := &fakeReadsAgain{view: known}
	tt := f.world(t)
	if _, err := tt.approveReadsAgain(context.Background(), grantAskedAgain("stripe_api_details_x1", "unclassed_x1")); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(f.approved); string(got) != `[{"digest":"sha256:reask-1"}]` || len(f.picked) != 1 || len(tt.ownerReads) != 0 {
		t.Fatalf("approved %s after %d previews, recorded %q", got, len(f.picked), tt.ownerReads)
	}
	// The digest alone is the approval key's too: KIFF takes a re-ask's approve only from it, picks or none.
	if f.by[0] != "approval" {
		t.Fatalf("the approve with the digest alone was signed by %q, want the approval key", f.by[0])
	}

	f = &fakeReadsAgain{view: setupReadsView(), preview: map[string]any{"id": "setup-reads-grt_other", "kinds_said": "sha256:another-card"}}
	tt = f.world(t)
	if _, err := tt.approveReadsAgain(context.Background(), grantAskedAgain("stripe_api_details_x1")); err == nil || len(f.approved) != 0 {
		t.Fatalf("approved with no kinds_said for Setup's read Card: %v, %d approves", err, len(f.approved))
	}
	g := grantAskedAgain("stripe_api_details_x1")
	g.SetupReadsAsk.Digest = ""
	if _, err := tt.approveReadsAgain(context.Background(), g); err == nil || len(f.approved) != 0 {
		t.Fatalf("a re-ask with no digest was approved: %v", err)
	}
}

// The card for Setup's reads asked again is a closed read's own approval:
// never read as a card shown again with nothing to approve, so the loop and
// one-approval-per-app grades don't count it against Coach.
func TestReadsAgainIsNeverACardShownAgain(t *testing.T) {
	tt := &test{approvals: []approvalSeen{{Grant: "grt_1"}}}
	seen, _, reread := tt.readCard(component{Type: "approval", ID: "reads-again", Grant: "grt_1"}, grantAskedAgain("stripe_api_details_x1"))
	if reread || seen.Again || !seen.ReadsAgain {
		t.Fatalf("%+v reread %v", seen, reread)
	}
	plain := testaccount.Grant{ID: "grt_1", Status: "connected"}
	if seen, _, _ := tt.readCard(component{Type: "approval", ID: "shown-again", Grant: "grt_1"}, plain); !seen.Again || seen.ReadsAgain {
		t.Fatalf("a connected grant's card shown again: %+v", seen)
	}
}

// One approval per app holds with the approval of Setup's reads asked again
// beside the app's own: a closed setup read takes that second approval by
// design (a first request's approve takes no picks). A second ask for the app
// itself still fails it.
func TestReadsAgainIsNotASecondApprovalForTheApp(t *testing.T) {
	stripe := connectAsk{Grant: "grt_1", Server: "https://mcp.stripe.com"}
	clean := []string{"Stripe is connected."}
	run := func(approvals ...approvalSeen) eval.Grade {
		return byName(gradeConnectBar(barRun{asks: []connectAsk{stripe}, approvals: approvals, statements: clean}))[oneApprovalPerApp]
	}
	if r := run(approvalSeen{Grant: "grt_1"}, approvalSeen{Grant: "grt_1", ReadsAgain: true}); !r.Pass {
		t.Fatalf("the reads asked again counted against the app: %s", r.Why)
	}
	if r := run(approvalSeen{Grant: "grt_1"}, approvalSeen{Grant: "grt_1"}); r.Pass {
		t.Fatal("a second approval for the app passed")
	}
}

// Coach's card for the reads asked again, as the owner answers it in the chat:
// the approve goes to planque with the re-ask's digest and the picks, never
// read as a connected grant with nothing to approve.
func TestTheCardForReadsAskedAgainIsApproved(t *testing.T) {
	f := &fakeReadsAgain{view: setupReadsView(), preview: map[string]any{"id": "setup-reads-grt_1", "kinds_said": "sha256:read-with-picks"},
		grants: []testaccount.Grant{grantAskedAgain("stripe_api_details_x1")}}
	tt := f.world(t)
	var approved string
	reread, refused, err := tt.approve(context.Background(), component{Type: "approval", ID: "reads-again-1", Grant: "grt_1"}, &approved)
	if err != nil || reread || refused != "" || approved != "grt_1" {
		t.Fatalf("reread %v, refused %q, approved %q: %v", reread, refused, approved, err)
	}
	if got, _ := json.Marshal(f.approved); string(got) != `[{"digest":"sha256:reask-1","kinds":{"stripe_api_details_x1":"read"},"kinds_said":{"setup-reads-grt_1":"sha256:read-with-picks"}}]` {
		t.Fatalf("approved with %s", got)
	}
	if len(tt.approvals) != 1 || !tt.approvals[0].ReadsAgain || tt.approvals[0].Again {
		t.Fatalf("seen as %+v", tt.approvals)
	}
}

// With no approval key, a re-ask's approve isn't sent at all, picks or none:
// KIFF would refuse it from the device key, and nothing is signed with it in
// the approval key's place.
func TestAReaskApproveIsNeverSignedByTheDeviceKey(t *testing.T) {
	f := &fakeReadsAgain{view: setupReadsView(), preview: map[string]any{"id": "setup-reads-grt_1", "kinds_said": "sha256:read-with-picks"}, noApprovalKey: true}
	tt := f.world(t)
	if _, err := tt.approveReadsAgain(context.Background(), grantAskedAgain("stripe_api_details_x1")); err == nil || len(f.approved) != 0 {
		t.Fatalf("picks sent with no approval key: %v, %d approves", err, len(f.approved))
	}
	// The digest alone, where KIFF's preview offers no read: still not sent.
	f = &fakeReadsAgain{view: map[string]any{"id": "setup-reads-grt_1", "grants": []any{}}, noApprovalKey: true}
	tt = f.world(t)
	if _, err := tt.approveReadsAgain(context.Background(), grantAskedAgain("stripe_api_details_x1")); err == nil || len(f.approved) != 0 {
		t.Fatalf("the digest alone sent with no approval key: %v, %d approves", err, len(f.approved))
	}
}
