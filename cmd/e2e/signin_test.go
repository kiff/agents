package main

import (
	"github.com/kiff/agents/cmd/internal/testaccount"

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
	"time"
)

// claimRoles are the roles the fake's claimed key holds: Setup's, as KIFF mints a key for agent setup.
var claimRoles = []any{"setup_reader"}

// draftConflict makes the fake refuse the setup agent's draft as KIFF does when that agent already holds Cards.
var draftConflict bool

// starts are the bodies the fake's /v1/auth/device/start was sent.
var starts []map[string]string

// meMode, when set, is the approval mode the fake's GET /v1/me shows, whatever the start sent.
// Two values aren't modes: meNoMode leaves approval_mode out of the answer, and meFails answers 500.
var meMode string

const (
	meNoMode = "-"
	meFails  = "500"
)

// fakeApprovalMode is KIFF's approval mode for the latest start, on an account
// that already has a device that approves: the approval key is bound only for
// a phone or a tablet that names its platform; any other session is view-only.
func fakeApprovalMode() string {
	if meMode != "" {
		return meMode
	}
	if len(starts) == 0 {
		return ""
	}
	last := starts[len(starts)-1]
	switch last["platform"] {
	case "ios", "ipados", "android":
		if last["approval_public_key"] != "" {
			return "key"
		}
	}
	return "view"
}

// fakeSignInKIFF is KIFF's device sign-in, approved at once on account, the
// setup agent's draft confirmed on submit, and its key claimed with Setup's role.
func fakeSignInKIFF(t *testing.T, account string) (*httptest.Server, *int, *[]string) {
	t.Helper()
	drafts := 0
	var signedOut []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/auth/device/start":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			starts = append(starts, body)
			_ = json.NewEncoder(w).Encode(map[string]string{"device_code": "dc", "verification_uri_complete": "https://kiff.test/device?c=1"})
		case "/v1/auth/device/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "sess-e2e", "tenant": account})
		case "/v1/me":
			switch meMode {
			case meFails:
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "internal"})
			case meNoMode:
				_ = json.NewEncoder(w).Encode(map[string]string{"tenant": account})
			default:
				_ = json.NewEncoder(w).Encode(map[string]string{"tenant": account, "approval_mode": fakeApprovalMode()})
			}
		case "/v1/me/agent-drafts":
			if draftConflict {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "this agent already holds Cards; a draft with no_tools starts a new agent"})
				return
			}
			drafts++
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "drf_1", "claim_secret": "cs", "status": "confirmed"})
		case "/v1/auth/device/logout":
			signedOut = append(signedOut, r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		case "/v1/agent-drafts/drf_1/claim":
			_ = json.NewEncoder(w).Encode(map[string]any{"plaintext": "setup-key", "roles": claimRoles})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &drafts, &signedOut
}

// The test signs in on its own account with a new phone key: the file gets
// the session, the setup agent's key and the phone key, the screen none.
func TestTheTestSignsInOnItsOwnAccount(t *testing.T) {
	devicePoll = time.Millisecond
	srv, _, signedOut := fakeSignInKIFF(t, "t-test")
	var out, say bytes.Buffer
	if err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, nil, nil, false, srv.Client(), &out, &say); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 3 || lines[0] != "sess-e2e" || lines[1] != "setup-key" {
		t.Fatalf("wrote %q", out.String())
	}
	if _, err := testaccount.ParsePhone(lines[2]); err != nil {
		t.Fatalf("the phone key doesn't parse: %v", err)
	}
	if len(*signedOut) != 0 {
		t.Fatalf("signed out the session it keeps: %v", *signedOut)
	}
	for _, secret := range lines {
		if strings.Contains(say.String(), secret) {
			t.Fatalf("printed a secret: %q", say.String())
		}
	}
}

// When the account's Setup holds Cards, KIFF refuses its draft with no tools,
// revoked Cards counted too: the sign-in then renews the session alone, with
// the approval key bound as ever. No draft is sent, the second line is empty
// (E2E_SETUP_KEY stays as it is), and the log says so, with no secret in it.
func TestTheSignInKeepsSetupsKeyWhenSetupHoldsCards(t *testing.T) {
	devicePoll = time.Millisecond
	starts = nil
	srv, drafts, signedOut := fakeSignInKIFF(t, "t-test")
	phoneKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	approval, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	var out, say bytes.Buffer
	if err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, phoneKey, approval, true, srv.Client(), &out, &say); err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(phoneKey)
	phone := base64.StdEncoding.EncodeToString(der)
	if want := "sess-e2e\n\n" + phone + "\n"; out.String() != want {
		t.Fatalf("wrote %q, want the session, an empty line and the phone key", out.String())
	}
	if *drafts != 0 || len(*signedOut) != 0 {
		t.Fatalf("drafted %d, signed out %v", *drafts, *signedOut)
	}
	if len(starts) != 1 || starts[0]["approval_public_key"] == "" {
		t.Fatalf("the sign-in didn't carry the approval key: %v", starts)
	}
	if !strings.Contains(say.String(), "no setup agent is made and no key is claimed for it; E2E_SETUP_KEY stays as it is") {
		t.Fatalf("said %q", say.String())
	}
	if strings.Contains(say.String(), "sess-e2e") || strings.Contains(say.String(), phone) {
		t.Fatalf("printed a secret: %q", say.String())
	}
}

// -session-alone is for an account whose Coach the app is to start: it goes with
// -signin and nothing else, and the script passes it on when it's asked to.
func TestASessionAloneGoesWithASignIn(t *testing.T) {
	if err := run(context.Background(), []string{"-session-alone"}, &redacting{w: &bytes.Buffer{}}, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "-session-alone goes with -signin") {
		t.Fatalf("got %v", err)
	}
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "keepSetup || *sessionAlone") {
		t.Fatal("a session alone still makes the account's setup agent")
	}
	sh, err := os.ReadFile("../../infra/e2e-signin.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sh), "${E2E_SESSION_ALONE:+-session-alone}") {
		t.Fatal("the script drops E2E_SESSION_ALONE")
	}
}

// Approved on an account people use, or with no account named, nothing is
// written, no setup agent is made there, and the session KIFF gave is signed
// out, so it isn't left live on that account.
// The same whether the sign-in mints Setup's key or keeps it (keepSetup): the account is checked first either way.
func TestTheTestsSignInOnAnotherAccountWritesNothing(t *testing.T) {
	devicePoll = time.Millisecond
	for _, keepSetup := range []bool{false, true} {
		srv, drafts, signedOut := fakeSignInKIFF(t, "t-people")
		var out, say bytes.Buffer
		err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, nil, nil, keepSetup, srv.Client(), &out, &say)
		if err == nil || !strings.Contains(err.Error(), "another account") || out.Len() != 0 || *drafts != 0 {
			t.Fatalf("keepSetup %v: err %v, wrote %q, drafts %d", keepSetup, err, out.String(), *drafts)
		}
		if want := []string{"Bearer sess-e2e"}; !slices.Equal(*signedOut, want) {
			t.Fatalf("keepSetup %v: signed out %v, want %v", keepSetup, *signedOut, want)
		}
		if err := kiffSignIn(context.Background(), srv.URL, "", setupAgentID, nil, nil, keepSetup, srv.Client(), &out, &say); err == nil || out.Len() != 0 {
			t.Fatalf("keepSetup %v, no account: err %v, wrote %q", keepSetup, err, out.String())
		}
	}
}

// A robot test user's sign-in: the key's fingerprints are printed first (for
// KIFF_PROOF_TEST_KEYS), the file gets only the session and the key, no
// agent is drafted, and nothing secret reaches the screen.
func TestThePilotSignsInWithAKeyItPrintsAndMakesNoAgent(t *testing.T) {
	devicePoll = time.Millisecond
	srv, drafts, signedOut := fakeSignInKIFF(t, "t-pilot")
	var out, say bytes.Buffer
	if err := pilotSignIn(context.Background(), srv.URL, "t-pilot", nil, srv.Client(), &out, &say); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "sess-e2e" {
		t.Fatalf("wrote %q", out.String())
	}
	key, err := testaccount.ParsePhone(lines[1])
	if err != nil {
		t.Fatalf("the phone key doesn't parse: %v", err)
	}
	short, full, err := keyFingerprints(key)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(say.String(), short) || !strings.Contains(say.String(), full) {
		t.Fatalf("the fingerprints of the key it wrote aren't printed: %q", say.String())
	}
	if *drafts != 0 || len(*signedOut) != 0 {
		t.Fatalf("drafted %d agents, signed out %v", *drafts, *signedOut)
	}
	for _, secret := range lines {
		if strings.Contains(say.String(), secret) {
			t.Fatalf("printed a secret: %q", say.String())
		}
	}
}

// Approved on another account, or with none named, the pilot's sign-in
// writes nothing and signs out the session KIFF gave.
func TestThePilotsSignInOnAnotherAccountWritesNothing(t *testing.T) {
	devicePoll = time.Millisecond
	srv, drafts, signedOut := fakeSignInKIFF(t, "t-people")
	var out, say bytes.Buffer
	err := pilotSignIn(context.Background(), srv.URL, "t-pilot", nil, srv.Client(), &out, &say)
	if err == nil || !strings.Contains(err.Error(), "another account") || out.Len() != 0 || *drafts != 0 {
		t.Fatalf("err %v, wrote %q, drafts %d", err, out.String(), *drafts)
	}
	if want := []string{"Bearer sess-e2e"}; !slices.Equal(*signedOut, want) {
		t.Fatalf("signed out %v, want %v", *signedOut, want)
	}
	if err := pilotSignIn(context.Background(), srv.URL, "", nil, srv.Client(), &out, &say); err == nil || out.Len() != 0 {
		t.Fatalf("no account: err %v, wrote %q", err, out.String())
	}
}

// On an account that's already a test account, the key comes first: -phone-key
// writes a key and prints only its fingerprints, and -signin then signs in
// with that same key, writing it back as the phone key.
func TestAKeyMadeFirstIsTheOneSignedInWith(t *testing.T) {
	devicePoll = time.Millisecond
	var keyOut, say bytes.Buffer
	if err := phoneKey(&keyOut, &say); err != nil {
		t.Fatal(err)
	}
	key, err := testaccount.ParsePhone(strings.TrimSpace(keyOut.String()))
	if err != nil {
		t.Fatalf("the key doesn't parse: %v", err)
	}
	short, full, _ := keyFingerprints(key)
	if !strings.Contains(say.String(), short) || !strings.Contains(say.String(), full) || strings.Contains(say.String(), strings.TrimSpace(keyOut.String())) {
		t.Fatalf("printed %q", say.String())
	}
	srv, _, _ := fakeSignInKIFF(t, "t-test")
	var out bytes.Buffer
	if err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, key, nil, false, srv.Client(), &out, &say); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 3 || lines[2] != strings.TrimSpace(keyOut.String()) {
		t.Fatalf("the sign-in didn't keep the key made first: %q", out.String())
	}
	var pilotOut bytes.Buffer
	srv2, _, _ := fakeSignInKIFF(t, "t-pilot")
	if err := pilotSignIn(context.Background(), srv2.URL, "t-pilot", key, srv2.Client(), &pilotOut, &say); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSuffix(pilotOut.String(), "\n"), "\n"); len(lines) != 2 || lines[1] != strings.TrimSpace(keyOut.String()) {
		t.Fatalf("the pilot's sign-in didn't keep the key made first: %q", pilotOut.String())
	}
}

// The account's setup agent already holds Cards (an app's Coach): the test stops and says so, mints no Setup key and
// makes no second agent to work around it. The session the person approved is kept (line 2 empty).
func TestTheTestsSignInStopsWhenTheAccountsSetupHoldsCards(t *testing.T) {
	devicePoll = time.Millisecond
	draftConflict = true
	t.Cleanup(func() { draftConflict = false })
	srv, drafts, _ := fakeSignInKIFF(t, "t-test")
	var out, say bytes.Buffer
	err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, nil, nil, false, srv.Client(), &out, &say)
	if err == nil || !strings.Contains(err.Error(), "already holds Cards") || *drafts != 0 ||
		!strings.HasPrefix(out.String(), "sess-e2e\n\n") {
		t.Fatalf("err %v, wrote %q, drafts %d", err, out.String(), *drafts)
	}
}

// A key KIFF claims without Setup's role alone (none, or a taf's) isn't Setup's: the test stops with no Setup key, and
// keeps the session the person approved (line 2 empty), so the claim can be tried again without a second approval.
func TestTheTestsSignInRefusesAKeyWithoutSetupsRole(t *testing.T) {
	devicePoll = time.Millisecond
	for _, roles := range [][]any{{}, {"gateway_agent"}, {"setup_reader", "gateway_agent"}} {
		claimRoles = roles
		srv, _, _ := fakeSignInKIFF(t, "t-test")
		var out, say bytes.Buffer
		err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, nil, nil, false, srv.Client(), &out, &say)
		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if err == nil || !strings.Contains(err.Error(), "setup_reader alone") || !strings.Contains(err.Error(), "-setup-key") ||
			len(lines) != 3 || lines[0] != "sess-e2e" || lines[1] != "" {
			t.Errorf("roles %v: err %v, wrote %q", roles, err, out.String())
		}
		if strings.Contains(out.String(), "setup-key\n") {
			t.Errorf("roles %v: a key without Setup's role was written", roles)
		}
	}
	claimRoles = []any{"setup_reader"}
}

// Before a person is asked to approve -signin, the session it replaces reads where the account's setup agent stands:
// holding Cards, the sign-in goes on keeping Setup's key, and the log names each Card (a grant's id cut to its last 4);
// with none, or with no session to read with, it goes on and mints Setup's key.
func TestTheSignInReadsTheSetupAgentBeforeAskingForApproval(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	phone := base64.StdEncoding.EncodeToString(der)
	for _, c := range []struct {
		mandates string
		keeps    bool
	}{
		{`[{"id":"setup-reads-grt_0123456789abcdef","subject":"setup","active":true,"valid_from":"2026-12-13T14:02:00Z"}]`, true},
		{`[{"subject":"rae"}]`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/me":
				_, _ = w.Write([]byte(`{"tenant_id":"t-test"}`))
			case "/v1/me/agents":
				_, _ = w.Write([]byte(`{"agents":[{"id":"setup"}]}`))
			case "/v1/me/mandates":
				_, _ = w.Write([]byte(`{"mandates":` + c.mandates + `}`))
			default:
				t.Errorf("the sign-in went on to %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		var say bytes.Buffer
		tenant, keep, err := signinStanding(context.Background(), srv.URL, "sess-old", phone, &say)
		srv.Close()
		if err != nil || keep != c.keeps || tenant != "t-test" {
			t.Errorf("%s: account %q, keeps Setup's key %v, err %v, said %q", c.mandates, tenant, keep, err, say.String())
		}
		if c.keeps && (!strings.Contains(say.String(), "holds 1 Cards (setup-reads-…cdef from 2026-12-13T14:02:00Z, in force)") ||
			!strings.Contains(say.String(), "keeps Setup's key") || strings.Contains(say.String(), "0123456789abcdef")) {
			t.Errorf("said %q", say.String())
		}
	}
	var say bytes.Buffer
	if tenant, keep, err := signinStanding(context.Background(), "http://unused.invalid", "", "", &say); err != nil || keep || tenant != "" || !strings.Contains(say.String(), "no session") {
		t.Errorf("with no session: err %v, said %q", err, say.String())
	}
}

// -setup-key mints Setup's key again with the session and phone key the test holds: no device sign-in, the draft signed
// with the phone's key, and the same three lines as -signin (the session and phone key unchanged). Holding Cards, it stops
// before drafting.
func TestTheSetupKeyIsMintedAgainWithTheSessionItHolds(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	phone := base64.StdEncoding.EncodeToString(der)
	for _, c := range []struct {
		mandates string
		stops    bool
	}{
		{`[{"subject":"rae"}]`, false},
		{`[{"subject":"setup"}]`, true},
	} {
		var drafted, signed bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/me":
				_, _ = w.Write([]byte(`{"tenant_id":"t-test"}`))
			case "/v1/me/agents":
				_, _ = w.Write([]byte(`{"agents":[{"id":"setup"}]}`))
			case "/v1/me/mandates":
				_, _ = w.Write([]byte(`{"mandates":` + c.mandates + `}`))
			case "/v1/me/agent-drafts":
				drafted, signed = true, r.Header.Get("Authorization") == "Bearer sess-held" && r.Header.Get("KIFF-Device-Signature") != ""
				_ = json.NewEncoder(w).Encode(map[string]string{"id": "drf_1", "claim_secret": "cs", "status": "confirmed"})
			case "/v1/agent-drafts/drf_1/claim":
				_ = json.NewEncoder(w).Encode(map[string]any{"plaintext": "setup-key-2", "roles": []any{"setup_reader"}})
			default:
				t.Errorf("asked %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		var out, say bytes.Buffer
		err := setupKeyAgain(context.Background(), srv.URL, "sess-held", phone, setupAgentID, srv.Client(), &out, &say)
		srv.Close()
		if c.stops {
			if err == nil || !strings.Contains(err.Error(), "holds 1 Cards") || drafted || out.Len() != 0 {
				t.Errorf("holding Cards: err %v, drafted %v, wrote %q", err, drafted, out.String())
			}
			continue
		}
		if err != nil || !signed {
			t.Fatalf("err %v, draft signed %v", err, signed)
		}
		if want := "sess-held\nsetup-key-2\n" + phone + "\n"; out.String() != want {
			t.Fatalf("wrote %q, want the session, the new key and the phone key", out.String())
		}
		if strings.Contains(say.String(), "setup-key-2") || strings.Contains(say.String(), "sess-held") {
			t.Fatalf("printed a secret: %q", say.String())
		}
	}
	if err := setupKeyAgain(context.Background(), "http://unused.invalid", "", "", setupAgentID, nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("no session: no error")
	}
}

// The approval key is minted alone, like the phone key: one line, the key, to
// the file the workflow seals, and only its fingerprints printed, for
// KIFF_PROOF_TEST_KEYS. Each mint is a new key.
func TestTheApprovalKeyIsWrittenOnceAndOnlyItsFingerprintsPrinted(t *testing.T) {
	var keyOut, say bytes.Buffer
	if err := approvalKey(&keyOut, &say); err != nil {
		t.Fatal(err)
	}
	written := strings.TrimSpace(keyOut.String())
	if strings.Count(keyOut.String(), "\n") != 1 {
		t.Fatalf("wrote %d lines, want the key alone", strings.Count(keyOut.String(), "\n"))
	}
	key, err := testaccount.ParsePhone(written)
	if err != nil {
		t.Fatalf("the key doesn't parse: %v", err)
	}
	short, full, _ := keyFingerprints(key)
	printed := say.String()
	if !strings.Contains(printed, short) || !strings.Contains(printed, full) || !strings.Contains(printed, "approval key") {
		t.Fatalf("printed %q, want the approval key's fingerprints", printed)
	}
	// Nothing of the key itself is printed: neither the line written nor any long part of it.
	for i := 0; i+16 <= len(written); i += 8 {
		if strings.Contains(printed, written[i:i+16]) {
			t.Fatalf("the key's text is printed: %q", printed)
		}
	}
	var again, say2 bytes.Buffer
	if err := approvalKey(&again, &say2); err != nil || strings.TrimSpace(again.String()) == written {
		t.Fatalf("a second mint gave the same key (err %v)", err)
	}
}

// -approval-key writes through to a file that may already exist (the workflow's
// pipe into age), at 0600, and needs nothing else: no session, no phone key.
func TestApprovalKeyModeNeedsNothingElse(t *testing.T) {
	f := filepath.Join(t.TempDir(), "sealed")
	if err := os.WriteFile(f, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"-approval-key", f}, &redacting{w: &out}, func(string) string { return "" }); err != nil {
		t.Fatalf("-approval-key with nothing set: %v", err)
	}
	b, _ := os.ReadFile(f)
	if _, err := testaccount.ParsePhone(strings.TrimSpace(string(b))); err != nil || strings.Contains(string(b), "old") {
		t.Fatalf("the file holds %d bytes that aren't the new key alone", len(b))
	}
	if st, _ := os.Stat(f); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	if strings.Contains(out.String(), strings.TrimSpace(string(b))) {
		t.Fatal("the key is printed")
	}
	// A path that doesn't exist yet is made at 0600 too: whoever runs it by hand gets a key
	// file no one else reads.
	fresh := filepath.Join(t.TempDir(), "approval.key")
	if err := run(context.Background(), []string{"-approval-key", fresh}, &redacting{w: &out}, func(string) string { return "" }); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(fresh); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("a new key file: %v %v", st, err)
	}
}

// With E2E_APPROVAL_KEY, the sign-in carries it as approval_public_key (the
// SPKI DER, base64, as KIFF reads it), beside the phone's own key, so KIFF
// binds it to the session it makes; the screen gets its fingerprint, never the
// key. Without it, the start carries none. The phone key as the approval key
// is refused before anything is sent.
func TestTheTestsSignInCarriesItsApprovalKey(t *testing.T) {
	devicePoll = time.Millisecond
	srv, _, _ := fakeSignInKIFF(t, "t-test")
	phoneKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	approval, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	spki := func(k *ecdsa.PrivateKey) string {
		der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
		return base64.StdEncoding.EncodeToString(der)
	}
	starts = nil
	var out, say bytes.Buffer
	if err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, phoneKey, approval, false, srv.Client(), &out, &say); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 1 || starts[0]["public_key"] != spki(phoneKey) || starts[0]["approval_public_key"] != spki(approval) || starts[0]["platform"] != "android" {
		t.Fatalf("the start carried %v", starts)
	}
	if !strings.Contains(say.String(), `the session's approval_mode: "key"`) {
		t.Fatalf("the approval mode isn't read back: %q", say.String())
	}
	short, _, _ := keyFingerprints(approval)
	der, _ := x509.MarshalPKCS8PrivateKey(approval)
	if !strings.Contains(say.String(), short) || strings.Contains(say.String(), base64.StdEncoding.EncodeToString(der)) {
		t.Fatalf("printed %q", say.String())
	}
	starts = nil
	if err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, phoneKey, nil, false, srv.Client(), &out, &say); err != nil {
		t.Fatal(err)
	}
	if _, ok := starts[0]["approval_public_key"]; len(starts) != 1 || ok || starts[0]["platform"] != "" {
		t.Fatalf("a sign-in with no approval key carried %v", starts)
	}
	starts = nil
	if err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, phoneKey, phoneKey, false, srv.Client(), &out, &say); err == nil || len(starts) != 0 {
		t.Fatalf("the phone key as the approval key: %v, %d starts", err, len(starts))
	}
}

// KIFF decides the approval mode, not the start: when it makes the session
// anything but "key" (view-only, as on 14 Dec when the start named no
// platform and the account already had a device that approves), or GET /v1/me
// fails or names no mode, the sign-in writes nothing, signs the session out,
// and says why. Setup's key is kept or not, the same.
func TestASignInKIFFMakesViewOnlyWritesNothing(t *testing.T) {
	devicePoll = time.Millisecond
	t.Cleanup(func() { meMode = "" })
	for _, c := range []struct{ mode, says string }{
		{"view", `approve as "view"`},
		{meNoMode, `approve as ""`},
		{meFails, "reading the session"},
	} {
		for _, keepSetup := range []bool{false, true} {
			meMode = c.mode
			starts = nil
			srv, drafts, signedOut := fakeSignInKIFF(t, "t-test")
			phoneKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			approval, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			var out, say bytes.Buffer
			err := kiffSignIn(context.Background(), srv.URL, "t-test", setupAgentID, phoneKey, approval, keepSetup, srv.Client(), &out, &say)
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("/v1/me %q, keepSetup %v: %v", c.mode, keepSetup, err)
			}
			if out.Len() != 0 || *drafts != 0 || len(*signedOut) != 1 || !strings.Contains((*signedOut)[0], "sess-e2e") {
				t.Fatalf("/v1/me %q, keepSetup %v: wrote %q, %d drafts, signed out %v", c.mode, keepSetup, out.String(), *drafts, *signedOut)
			}
		}
	}
}
