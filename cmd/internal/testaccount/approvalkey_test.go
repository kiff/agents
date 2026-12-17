package testaccount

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
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeHeldKIFF is KIFF toward a phone's session held to its approval key, as
// kiff/cloud's route policy is at 8bdd1ae: a route on its approval lists takes
// only the approval key's signature, and every other signed route only the
// device key's; the wrong key gets 403 approval_key_required (or
// critical_key_required, as a handler answers it). It registers an approval key
// once, signed by the device key.
type fakeHeldKIFF struct {
	mu       sync.Mutex
	device   *ecdsa.PrivateKey
	approval *ecdsa.PublicKey // registered; nil before
	// approvalRoutes is KIFF's own list, kept apart from ApprovalRules, so a
	// plant in one is caught by the other.
	approvalRoutes []string
	// refuseAnyway answers this route approval_key_required whoever signed it.
	refuseAnyway string
	calls        []string // "METHOD path signer"
	registerAs   string   // a fingerprint 409 approval_key_set answers with; "" registers
	testKeyOff   bool     // the key isn't on KIFF's test keys
	answerAs     string   // a fingerprint a 200 answers with, not the key's
	registerWith int      // a status registration answers with, whatever is sent
	testKeyRoute bool     // registration is refused as KIFF refuses it to a test key's session
	meMode       string   // GET /v1/me's approval_mode
}

// kiffAt8bdd1ae is kiff/cloud api/internal/auth/policy.go's PhoneApprovalRules,
// PhoneApprovalByBodyRules and PhoneApprovalSoonRules at 8bdd1ae, copied here
// apart from ApprovalRules so the fake KIFF holds a plant in either to KIFF's.
var kiffAt8bdd1ae = []string{
	"POST /v1/me/did-this-happen/{proposal}", "POST /v1/me/mandates", "POST /v1/me/mandates/{id}/extra-room",
	"POST /v1/me/agent-drafts/{id}/confirm", "POST /v1/agents/{id}/resume", "POST /v1/resume", "POST /v1/agents/{id}/grants",
	"POST /v1/me/window", "POST /v1/me/pairings", "POST /v1/me/passkeys", "DELETE /v1/me/passkeys/{id}",
	"POST /v1/me/asks/{id}/decline", "POST /v1/me/devices/{id}/lift-ask-pause",
	"POST /v1/me/agent-drafts",
	"PUT /v1/groups/{id}/members/{subject}",
}

// The list the test signs by is KIFF's, route for route.
func TestTheApprovalRulesAreKIFFsAt8bdd1ae(t *testing.T) {
	if !slices.Equal(slices.Sorted(slices.Values(ApprovalRules)), slices.Sorted(slices.Values(kiffAt8bdd1ae))) {
		t.Fatalf("ApprovalRules %q, KIFF's at 8bdd1ae %q", ApprovalRules, kiffAt8bdd1ae)
	}
}

func newFakeHeldKIFF(t *testing.T) (*fakeHeldKIFF, *httptest.Server) {
	device, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeHeldKIFF{device: device, approvalRoutes: slices.Clone(kiffAt8bdd1ae)}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeHeldKIFF) signer(r *http.Request, body []byte) string {
	var at, sig string
	for _, part := range strings.Split(r.Header.Get("KIFF-Device-Signature"), ",") {
		k, v, _ := strings.Cut(part, "=")
		switch k {
		case "t":
			at = v
		case "v1":
			sig = v
		}
	}
	der, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || sig == "" {
		return "none"
	}
	sum := sha256.Sum256(body)
	path := r.URL.Path
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	msg := strings.Join([]string{"kiff.request.v1", "tnt_e2e", r.Method, path, hex.EncodeToString(sum[:]), at}, "\n")
	digest := sha256.Sum256([]byte(msg))
	switch {
	case ecdsa.VerifyASN1(&f.device.PublicKey, digest[:], der):
		return "device"
	case f.approval != nil && ecdsa.VerifyASN1(f.approval, digest[:], der):
		return "approval"
	}
	return "unknown"
}

func (f *fakeHeldKIFF) approvalRoute(method, path string) bool {
	for _, rule := range f.approvalRoutes {
		m, pattern, _ := strings.Cut(rule, " ")
		if m == method && routeMatches(pattern, path) {
			return true
		}
	}
	return false
}

func (f *fakeHeldKIFF) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	who := f.signer(r, body)
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+" "+who)
	refuse := func(code string) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
	}
	if r.URL.Path == f.refuseAnyway {
		refuse("approval_key_required")
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/v1/me" {
		_ = json.NewEncoder(w).Encode(map[string]string{"tenant_id": "tnt_e2e", "approval_mode": f.meMode})
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/v1/me/devices" {
		_, _ = w.Write([]byte(`{"devices":[{"id":"dev_other"},{"id":"dev_1","this_device":true}]}`))
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == ApprovalKeyPath && f.testKeyRoute {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "test_key_route",
			"message": "this device's key is a test key: it can't delete the account, pay, make or register a key, or change who's on the account"})
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == ApprovalKeyPath && f.registerWith != 0 {
		w.WriteHeader(f.registerWith)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "forbidden"})
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == ApprovalKeyPath {
		if who != "device" {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "device_required"})
			return
		}
		var req struct {
			PublicKey string `json:"public_key"`
		}
		_ = json.Unmarshal(body, &req)
		der, err := base64.StdEncoding.DecodeString(req.PublicKey)
		pub, perr := x509.ParsePKIXPublicKey(der)
		ec, ok := pub.(*ecdsa.PublicKey)
		if err != nil || perr != nil || !ok {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_public_key"})
			return
		}
		fp, _ := KeyFingerprint(ec)
		switch {
		case f.testKeyOff:
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "test_tenant_key", "fingerprint": fp})
		case f.registerAs != "":
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "approval_key_set", "fingerprint": f.registerAs})
		case f.approval != nil:
			held, _ := KeyFingerprint(f.approval)
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "approval_key_set", "fingerprint": held})
		default:
			f.approval = ec
			if f.answerAs != "" {
				fp = f.answerAs
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"fingerprint": fp})
		}
		return
	}
	switch {
	case r.Method == http.MethodGet:
	case f.approval != nil && f.approvalRoute(r.Method, r.URL.Path):
		if who != "approval" {
			refuse("approval_key_required")
			return
		}
	case who != "device":
		// A device-key route signed by anything else, the approval key included.
		refuse("critical_key_required")
		return
	}
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (f *fakeHeldKIFF) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func newApprovalKey(t *testing.T) *ecdsa.PrivateKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// The list is KIFF's at 8bdd1ae: each approval route matches, by its own
// pattern, and none of the device key's routes does.
func TestTheApprovalRoutesAreKIFFsAndNoOther(t *testing.T) {
	for _, call := range []string{
		"POST /v1/me/agent-drafts/dft_1/confirm", "POST /v1/agents/agt_1/grants", "POST /v1/me/agent-drafts",
		"POST /v1/me/mandates", "POST /v1/me/mandates/m_1/extra-room", "POST /v1/me/did-this-happen/p_1",
		"POST /v1/agents/agt_1/resume", "POST /v1/resume", "POST /v1/me/window", "POST /v1/me/pairings",
		"POST /v1/me/passkeys", "DELETE /v1/me/passkeys/pk_1", "POST /v1/me/asks/a_1/decline",
		"POST /v1/me/devices/dev_1/lift-ask-pause", "PUT /v1/groups/g_1/members/u_1",
	} {
		m, p, _ := strings.Cut(call, " ")
		if !ApprovalRoute(m, p) {
			t.Errorf("%s isn't an approval route", call)
		}
	}
	for _, call := range []string{
		"POST /v1/keys", "DELETE /v1/keys/k_1", "POST /v1/me/agents/agt_1/archive", "DELETE /v1/me/agent-drafts/dft_1/trial",
		"DELETE /v1/agents/agt_1/grants", "POST " + ApprovalKeyPath, "GET /v1/me/agent-drafts/dft_1", "POST /v1/me/mandates/m_1/revoke",
		"POST /v1/me/agent-drafts/dft_1/confirm/x", "POST /v1/me/agent-drafts//confirm", "GET /v1/me/mandates",
	} {
		m, p, _ := strings.Cut(call, " ")
		if ApprovalRoute(m, p) {
			t.Errorf("%s is the device key's route, listed as an approval route", call)
		}
	}
}

// Registered once on the session, by the device key, each route is signed by
// the one key KIFF takes there: a confirm and a share by the approval key, a key
// minted and a taf archived by the device key.
func TestEachRouteIsSignedByTheKeyKIFFTakesThere(t *testing.T) {
	f, srv := newFakeHeldKIFF(t)
	approval := newApprovalKey(t)
	c := KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
	ctx := context.Background()
	me := Answer{Status: 200, Body: map[string]any{"approval_mode": "device_key"}}
	got, said, err := ApprovalKeyReady(ctx, me, c, encodeKey(t, approval), f.device)
	if err != nil || got == nil || !strings.HasPrefix(said, "registered") || !strings.Contains(said, "public fingerprint") {
		t.Fatalf("%q %v", said, err)
	}
	if f.calls[0] != "POST "+ApprovalKeyPath+" device" {
		t.Fatalf("registered as %q", f.calls[0])
	}
	for _, call := range []struct{ method, path, want string }{
		{http.MethodPost, "/v1/me/agent-drafts/dft_1/confirm", "approval"},
		{http.MethodPost, "/v1/agents/agt_1/grants", "approval"},
		{http.MethodPost, "/v1/me/agent-drafts", "approval"},
		{http.MethodPost, "/v1/keys", "device"},
		{http.MethodPost, "/v1/me/agents/agt_1/archive", "device"},
		{http.MethodDelete, "/v1/me/agent-drafts/dft_1/trial", "device"},
	} {
		a, err := c.Do(ctx, call.method, call.path, map[string]string{})
		if err != nil || a.Err() != nil {
			t.Fatalf("%s %s: %v %v", call.method, call.path, err, a.Err())
		}
		if last := f.calls[len(f.calls)-1]; last != call.method+" "+call.path+" "+call.want {
			t.Fatalf("signed as %q, want %s", last, call.want)
		}
	}
	// A run after: 409 with our fingerprint is the key registered already.
	if _, said, err := ApprovalKeyReady(ctx, Answer{Body: map[string]any{"approval_mode": "key"}}, c, encodeKey(t, approval), f.device); err != nil || !strings.Contains(said, "already") {
		t.Fatalf("%q %v", said, err)
	}
}

// A plant: a route left off the list (the confirm) is signed by the
// device key once the session is held to the approval key; KIFF refuses it,
// and the run stops naming the route, signed once, never again.
func TestARouteLeftOffTheListStopsTheRunUnsignedAgain(t *testing.T) {
	saved := ApprovalRules
	t.Cleanup(func() { ApprovalRules = saved })
	ApprovalRules = slices.DeleteFunc(slices.Clone(saved), func(r string) bool { return strings.HasSuffix(r, "/confirm") })
	f, srv := newFakeHeldKIFF(t)
	approval := newApprovalKey(t)
	c := KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
	if _, err := RegisterApprovalKey(context.Background(), c, approval); err != nil {
		t.Fatal(err)
	}
	before := f.count()
	_, err := c.Do(context.Background(), http.MethodPost, "/v1/me/agent-drafts/dft_1/confirm", map[string]string{"version": "v1"})
	var refused *KeyRefused
	if !errors.As(err, &refused) || refused.Path != "/v1/me/agent-drafts/dft_1/confirm" || refused.Code != "approval_key_required" {
		t.Fatalf("not stopped on the route: %v", err)
	}
	if !strings.Contains(err.Error(), "/v1/me/agent-drafts/dft_1/confirm") || !strings.Contains(err.Error(), "8bdd1ae") {
		t.Fatalf("the stop doesn't name the route and the list: %v", err)
	}
	if f.count()-before != 1 {
		t.Fatalf("%d calls for one confirm: signed again", f.count()-before)
	}
}

// A plant: a device-key route signed by the approval key (minting a
// key listed as an approval route) is refused, and the run stops.
func TestADeviceKeyRouteSignedByTheApprovalKeyIsRefused(t *testing.T) {
	saved := ApprovalRules
	t.Cleanup(func() { ApprovalRules = saved })
	ApprovalRules = append(slices.Clone(saved), "POST /v1/keys")
	f, srv := newFakeHeldKIFF(t)
	approval := newApprovalKey(t)
	c := KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
	if _, err := RegisterApprovalKey(context.Background(), c, approval); err != nil {
		t.Fatal(err)
	}
	before := f.count()
	_, err := c.Do(context.Background(), http.MethodPost, "/v1/keys", map[string]string{})
	var refused *KeyRefused
	if !errors.As(err, &refused) || refused.Code != "critical_key_required" || f.count()-before != 1 {
		t.Fatalf("a device-key route signed by the approval key: %v, %d calls", err, f.count()-before)
	}
}

// A plant: KIFF answering approval_key_required on a device-key route
// stops the run there, with no second signature by the other key.
func TestARefusalForTheKeyIsNeverSignedAgain(t *testing.T) {
	f, srv := newFakeHeldKIFF(t)
	f.refuseAnyway = "/v1/me/agents/agt_1/archive"
	approval := newApprovalKey(t)
	c := KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
	_, err := c.Do(context.Background(), http.MethodPost, "/v1/me/agents/agt_1/archive", map[string]string{})
	var refused *KeyRefused
	if !errors.As(err, &refused) || refused.Path != "/v1/me/agents/agt_1/archive" {
		t.Fatalf("not stopped: %v", err)
	}
	if f.count() != 1 {
		t.Fatalf("%d calls: %q", f.count(), f.calls)
	}
}

// Registration stops the run before it spends on anything but our own key:
// another key on the session, a key KIFF's test keys don't hold, a missing
// key (no call at all), and the phone key given as the approval key.
func TestRegistrationTakesOnlyOurKey(t *testing.T) {
	ctx := context.Background()
	approval := newApprovalKey(t)
	me := Answer{Status: 200, Body: map[string]any{"approval_mode": "device_key"}}

	f, srv := newFakeHeldKIFF(t)
	f.registerAs = "aaaa bbbb cccc dddd"
	c := KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
	if _, _, err := ApprovalKeyReady(ctx, me, c, encodeKey(t, approval), f.device); err == nil || !strings.Contains(err.Error(), "another approval key") {
		t.Fatalf("another key on the session: %v", err)
	}

	f, srv = newFakeHeldKIFF(t)
	f.answerAs = "aaaa bbbb cccc dddd"
	c = KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
	if _, _, err := ApprovalKeyReady(ctx, me, c, encodeKey(t, approval), f.device); err == nil || !strings.Contains(err.Error(), "not E2E_APPROVAL_KEY's") {
		t.Fatalf("a key registered under another fingerprint: %v", err)
	}

	f, srv = newFakeHeldKIFF(t)
	f.testKeyOff = true
	c = KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
	if _, _, err := ApprovalKeyReady(ctx, me, c, encodeKey(t, approval), f.device); err == nil || !strings.Contains(err.Error(), "KIFF_PROOF_TEST_KEYS") {
		t.Fatalf("a key off the test keys: %v", err)
	}

	f, srv = newFakeHeldKIFF(t)
	c = KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, nil, srv.Client())
	if _, _, err := ApprovalKeyReady(ctx, me, c, "", f.device); err == nil || !strings.Contains(err.Error(), "E2E_APPROVAL_KEY isn't set") || f.count() != 0 {
		t.Fatalf("no key: %v, %d calls", err, f.count())
	}
	if _, _, err := ApprovalKeyReady(ctx, me, c, encodeKey(t, f.device), f.device); err == nil || !strings.Contains(err.Error(), "phone key") || f.count() != 0 {
		t.Fatalf("the phone key as the approval key: %v, %d calls", err, f.count())
	}
}

// A session that approves with a key needs ours; one that approves another way
// (a passkey, view only, a paired phone) stops the run.
func TestTheSessionsStandingStopsARunItCantSign(t *testing.T) {
	approval := newApprovalKey(t)
	for _, c := range []struct {
		mode string
		key  *ecdsa.PrivateKey
		ok   bool
	}{
		{"", nil, true}, {"device_key", nil, true}, {"device_key", approval, true}, {"key", approval, true},
		{"key", nil, false}, {"passkey", approval, false}, {"view", approval, false}, {"phone", approval, false},
	} {
		err := ApprovalStanding(Answer{Body: map[string]any{"approval_mode": c.mode}}, c.key)
		if (err == nil) != c.ok {
			t.Errorf("mode %q, key %v: %v", c.mode, c.key != nil, err)
		}
	}
}

// The fingerprint is KIFF's: the first eight bytes of the SPKI DER's SHA-256.
func TestTheFingerprintIsKIFFs(t *testing.T) {
	k := newApprovalKey(t)
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	sum := sha256.Sum256(der)
	h := hex.EncodeToString(sum[:8])
	got, err := KeyFingerprint(&k.PublicKey)
	if err != nil || got != h[0:4]+" "+h[4:8]+" "+h[8:12]+" "+h[12:16] {
		t.Fatalf("%q %v", got, err)
	}
}

func encodeKey(t *testing.T, k *ecdsa.PrivateKey) string {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

// Registration stops on any answer but our own key's: a 403 or a 500 is an
// error, after one call, never taken as registered.
func TestRegistrationStopsOnAnyOtherAnswer(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError, http.StatusBadRequest} {
		f, srv := newFakeHeldKIFF(t)
		f.registerWith = status
		approval := newApprovalKey(t)
		c := KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
		if said, err := RegisterApprovalKey(context.Background(), c, approval); err == nil || f.count() != 1 {
			t.Errorf("%d: %q %v after %d calls", status, said, err, f.count())
		}
	}
}

// ApprovalKeyReady checks the session's standing before it registers: a
// passkey session stops it, and KIFF sees no registration.
func TestApprovalKeyReadyChecksTheStandingFirst(t *testing.T) {
	f, srv := newFakeHeldKIFF(t)
	approval := newApprovalKey(t)
	c := KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
	for _, mode := range []string{"passkey", "view", "phone"} {
		if _, _, err := ApprovalKeyReady(context.Background(), Answer{Body: map[string]any{"approval_mode": mode}}, c, encodeKey(t, approval), f.device); err == nil {
			t.Errorf("%s: readied", mode)
		}
	}
	if f.count() != 0 {
		t.Fatalf("KIFF was called: %q", f.calls)
	}
}

// The owner's phone, as the e2e and the desk set it up: the approval key is
// registered, by the device key, before any other signed call, and the phone
// it returns carries it, with its device in KIFF.
func TestTheOwnersPhoneRegistersItsApprovalKeyFirstAndCarriesIt(t *testing.T) {
	f, srv := newFakeHeldKIFF(t)
	approval := newApprovalKey(t)
	o, err := SetUpOwnerPhone(context.Background(), srv.URL, "https://planque.test", "tok", encodeKey(t, f.device), encodeKey(t, approval), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if o.Tenant != "tnt_e2e" || o.Phone.Device != "dev_1" || o.Phone.ApprovalKey == nil || !o.Phone.ApprovalKey.PublicKey.Equal(&approval.PublicKey) {
		t.Fatalf("tenant %q, device %q, approval key held %v", o.Tenant, o.Phone.Device, o.Phone.ApprovalKey != nil)
	}
	var signed []string
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "GET ") {
			signed = append(signed, c)
		}
	}
	if len(signed) != 1 || signed[0] != "POST "+ApprovalKeyPath+" device" || !strings.Contains(o.Said, "registered") {
		t.Fatalf("signed calls %q, said %q", signed, o.Said)
	}
	// Its client signs a confirm by the approval key, now registered.
	if _, err := o.KIFF.Do(context.Background(), http.MethodPost, "/v1/me/agent-drafts/dft_1/confirm", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if last := f.calls[len(f.calls)-1]; last != "POST /v1/me/agent-drafts/dft_1/confirm approval" {
		t.Fatalf("confirm signed as %q", last)
	}

	// A passkey session, or no approval key: stopped before any signed call.
	for _, c := range []struct{ mode, key string }{{"passkey", encodeKey(t, approval)}, {"device_key", ""}} {
		f, srv := newFakeHeldKIFF(t)
		f.meMode = c.mode
		if _, err := SetUpOwnerPhone(context.Background(), srv.URL, "https://planque.test", "tok", encodeKey(t, f.device), c.key, srv.Client()); err == nil {
			t.Errorf("mode %q, key %v: set up", c.mode, c.key != "")
		}
		for _, call := range f.calls {
			if !strings.HasPrefix(call, "GET ") {
				t.Errorf("mode %q: a signed call %q", c.mode, call)
			}
		}
	}
}

// Only a 403 is a refusal for the key: the same code on another status isn't
// KIFF's refusal and comes back as an answer.
func TestOnlyA403IsARefusalForTheKey(t *testing.T) {
	if err := keyRefusal("POST", "/v1/x", Answer{Status: 400, Body: map[string]any{"error": "approval_key_required"}}); err != nil {
		t.Fatal(err)
	}
	if err := keyRefusal("POST", "/v1/x", Answer{Status: 403, Body: map[string]any{"error": "approval_key_required"}}); err == nil {
		t.Fatal("a 403 for the key isn't a refusal")
	}
}

// A test phone's session is refused the registration route by KIFF
// (test_key_route) whatever it sends. One that approves with a key took it at
// its sign-in, so the run goes on with E2E_APPROVAL_KEY; one with no key yet
// stops, saying to sign in again with it, and nothing else is called.
func TestATestPhonesSessionTakesItsApprovalKeyOnlyAtSignIn(t *testing.T) {
	ctx := context.Background()
	f, srv := newFakeHeldKIFF(t)
	f.testKeyRoute = true
	approval := newApprovalKey(t)
	c := KIFFPhone(srv.URL, "tok", "tnt_e2e", f.device, approval, srv.Client())
	got, said, err := ApprovalKeyReady(ctx, Answer{Body: map[string]any{"approval_mode": "key"}}, c, encodeKey(t, approval), f.device)
	short, _ := KeyFingerprint(&approval.PublicKey)
	if err != nil || got == nil || !got.PublicKey.Equal(&approval.PublicKey) || !strings.Contains(said, "sign-in carried") || !strings.Contains(said, "public fingerprint is "+short) {
		t.Fatalf("a session that signed in with its key: %q %v", said, err)
	}
	for _, mode := range []string{"device_key", ""} {
		before := f.count()
		got, said, err := ApprovalKeyReady(ctx, Answer{Body: map[string]any{"approval_mode": mode}}, c, encodeKey(t, approval), f.device)
		if !errors.Is(err, ErrTestKeyRoute) || got != nil || said != "" || !strings.Contains(err.Error(), "signin mode") || !strings.Contains(err.Error(), short) {
			t.Fatalf("%q: a test session with no approval key went on: %v %q %v", mode, got != nil, said, err)
		}
		if f.count()-before != 1 {
			t.Fatalf("%q: %d calls, want the one refused registration", mode, f.count()-before)
		}
	}
}

// fakeWindowPlanque is planque with its approval window required
// (PLANQUE_WINDOW_REQUIRED, kiff/planque keyFits): a call signed by the
// approval key passes on any route; one signed by the device key alone, with
// no window named, is refused window_required.
type fakeWindowPlanque struct {
	device, approval *ecdsa.PublicKey
	base             string
	signedBy         []string
}

func (f *fakeWindowPlanque) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var at, sig, window string
	for _, part := range strings.Split(r.Header.Get("Planque-Device-Signature"), ",") {
		k, v, _ := strings.Cut(part, "=")
		switch k {
		case "t":
			at = v
		case "v1":
			sig = v
		case "w":
			window = v
		}
	}
	sum := sha256.Sum256(body)
	msg := strings.Join([]string{"planque.request.v1", f.base, "tnt_e2e", r.Method, r.URL.RequestURI(), hex.EncodeToString(sum[:]), at}, "\n")
	digest := sha256.Sum256([]byte(msg))
	der, _ := base64.StdEncoding.DecodeString(sig)
	switch {
	case ecdsa.VerifyASN1(f.approval, digest[:], der):
		f.signedBy = append(f.signedBy, "approval")
		_ = json.NewEncoder(w).Encode(map[string]any{"grants": []any{}})
	case ecdsa.VerifyASN1(f.device, digest[:], der) && window == "":
		f.signedBy = append(f.signedBy, "device")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "window_required"})
	default:
		f.signedBy = append(f.signedBy, "unknown")
		w.WriteHeader(http.StatusUnauthorized)
	}
}

// The owner's phone signs its planque calls as the app does once planque
// requires the approval window: by its approval key, never its device key
// alone, so no hold or read it answers meets window_required (b-qk-window-required;
// planque logged 6 "routine call without a window" from the Eval's phone).
func TestTheOwnersPhoneSignsPlanqueByItsApprovalKeyUnderTheWindowRule(t *testing.T) {
	f, srv := newFakeHeldKIFF(t)
	approval := newApprovalKey(t)
	p := &fakeWindowPlanque{device: &f.device.PublicKey, approval: &approval.PublicKey}
	planque := httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(planque.Close)
	p.base = planque.URL
	o, err := SetUpOwnerPhone(context.Background(), srv.URL, planque.URL, "tok", encodeKey(t, f.device), encodeKey(t, approval), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Phone.Grants(context.Background()); err != nil {
		t.Fatalf("planque's grants read under the window rule: %v (signed by %q)", err, p.signedBy)
	}
	// The proof the app hands tafs cloud, for tafs cloud to read planque with, is signed the same way.
	proof, err := o.Phone.GrantsProof(context.Background())
	if err != nil || !strings.Contains(proof, ",d=dev_1") {
		t.Fatalf("proof %q: %v", proof, err)
	}
	req := httptest.NewRequest(http.MethodGet, planque.URL+o.Phone.AccountPath()+"/grants", nil)
	req.Header.Set("Planque-Device-Signature", proof)
	rec := httptest.NewRecorder()
	p.serve(rec, req)
	if rec.Code != http.StatusOK || slices.Contains(p.signedBy, "device") {
		t.Fatalf("the proof answered %d; signed by %q", rec.Code, p.signedBy)
	}
}
