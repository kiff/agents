package planquehand_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"io"
	"log/slog"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server/planquehand"
	"github.com/kiff/agents/store/memory"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

// The shared vector: planque's own stepkey.SignBody made sig over body with
// the test key whose private half is sha256("planque hand_answered test
// vector, not a real key"), in no account.
const (
	vectorSPKI = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEBNzCZc0R6NX53aF2_I5TP5M5gH3j7cVHBcNfB7Z2H218oszSqOzC-_HQ-OKr60bFTKjL5nt49bh7k3E-PZW4sg"
	vectorBody = `{"answer":"done","at":"2026-12-09T20:30:00Z","hand":"hnd_4kq7","run":"run_9f2c","tenant":"t1"}`
	vectorSig  = "JdvHiR03rOFwgl_lRUvRsVCZs7-6QG1LTpxN_Cwa8F4wiJV1D39iLrHqczwtVwtB54bfCw7aViqlkmskewDT9Q"
)

func spki(t *testing.T, k *ecdsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(der)
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// sign is planque's signature of label ‖ 0x00 ‖ body with k: raw r‖s, base64url.
func sign(t *testing.T, k *ecdsa.PrivateKey, label string, body []byte) string {
	t.Helper()
	sum := sha256.Sum256(append(append([]byte(label), 0), body...))
	r, s, err := ecdsa.Sign(rand.Reader, k, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 64)
	r.FillBytes(out[:32])
	s.FillBytes(out[32:])
	return base64.RawURLEncoding.EncodeToString(out)
}

type env struct {
	h    *planquehand.Handler
	runs *memory.Runs
	key  *ecdsa.PrivateKey
	now  time.Time
	run  run.Run
}

// setup is a handler pinning one planque key, on a memory store holding t1's
// run paused on one hand-over, hnd_1.
func setup(t *testing.T) *env {
	t.Helper()
	e := &env{runs: memory.NewRuns(), key: newKey(t), now: time.Now().UTC().Truncate(time.Second)}
	e.run = paused(t, e, "t1", "hnd_1")
	h, err := planquehand.New([]string{spki(t, e.key)}, e.runs, quiet)
	if err != nil {
		t.Fatal(err)
	}
	h.Now = func() time.Time { return e.now }
	e.h = h
	return e
}

func paused(t *testing.T, e *env, tenant string, hands ...string) run.Run {
	t.Helper()
	r := run.New(tenant, "rae", "s1", run.ByOwner, "Order the parts.", e.now)
	if err := e.runs.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	r, err := run.Claim(ctx, e.runs, tenant, r.ID, "i1", e.now.Add(time.Minute), e.now)
	if err != nil {
		t.Fatal(err)
	}
	r, err = run.Save(ctx, e.runs, r, e.now, func(n *run.Run) error {
		n.Status = run.Paused
		for _, hand := range hands {
			n.Requirements = append(n.Requirements, run.Requirement{CallID: "c-" + hand, Tool: "browse_hand_result",
				Operation: "op-" + hand, Exception: planquehand.Exception(hand), Expires: e.now.Add(30 * time.Minute)})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) note(answer, hand string, r run.Run, at time.Time) []byte {
	return planquehand.Note{Answer: answer, At: at.UTC().Format(time.RFC3339), Hand: hand, Run: r.ID, Tenant: r.Tenant}.Canonical()
}

func (e *env) post(body []byte, sig string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/planque/hands", strings.NewReader(string(body)))
	if sig != "" {
		req.Header.Set(planquehand.SignatureHeader, sig)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w
}

func (e *env) signed(t *testing.T, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	return e.post(body, sign(t, e.key, planquehand.Label, body))
}

func (e *env) stored(t *testing.T, tenant, id string) run.Run {
	t.Helper()
	r, err := e.runs.Get(ctx, tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func code(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct{ Error string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("a refusal's body %q isn't {\"error\":…}", w.Body.String())
	}
	return out.Error
}

func TestTheSharedVectorChecks(t *testing.T) {
	h, err := planquehand.New([]string{vectorSPKI}, memory.NewRuns(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	n, err := planquehand.Read([]byte(vectorBody))
	if err != nil {
		t.Fatal(err)
	}
	if n.Hand != "hnd_4kq7" || n.Run != "run_9f2c" || n.Tenant != "t1" || n.Answer != "done" {
		t.Fatalf("read %+v", n)
	}
	if len(vectorSig) != 86 {
		t.Fatalf("planque's signature is 86 characters, not %d", len(vectorSig))
	}
	// Through the handler: the signature checks, so the note reaches the
	// store, where no run has paused on it (404, early).
	h.Now = func() time.Time { return time.Date(2026, 12, 9, 20, 30, 30, 0, time.UTC) }
	req := httptest.NewRequest(http.MethodPost, "/planque/hands", strings.NewReader(vectorBody))
	req.Header.Set(planquehand.SignatureHeader, vectorSig)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), planquehand.NotPausedYet) {
		t.Fatalf("the vector: %d %q, want 404 early", w.Code, w.Body.String())
	}
	// One byte changed, and it doesn't.
	bad := strings.Replace(vectorBody, "done", "skipped", 1)
	req = httptest.NewRequest(http.MethodPost, "/planque/hands", strings.NewReader(bad))
	req.Header.Set(planquehand.SignatureHeader, vectorSig)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("the vector with its answer changed: %d, want 401", w.Code)
	}
}

func TestADoneNoteLeavesTheRunReadyAndNamesItsTenant(t *testing.T) {
	e := setup(t)
	// Signed ten seconds ago: recorded at the time it came, never the note's.
	w := e.signed(t, e.note("done", "hnd_1", e.run, e.now.Add(-10*time.Second)))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var got struct {
		Run struct{ ID, Agent, Tenant string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Run.ID != e.run.ID || got.Run.Agent != "rae" || got.Run.Tenant != "t1" {
		t.Fatalf("named %+v", got.Run)
	}
	q := e.stored(t, "t1", e.run.ID).Requirements[0]
	if q.Answer != "planque:done" || !q.Answered.Equal(e.now) {
		t.Fatalf("recorded %+v", q)
	}
}

func TestEachAnswerIsRecordedInPlanquesWords(t *testing.T) {
	for answer, want := range map[string]string{"done": "planque:done", "skipped": "planque:skipped", "expired": "planque:expired", "unknown": "planque:unknown"} {
		e := setup(t)
		if w := e.signed(t, e.note(answer, "hnd_1", e.run, e.now)); w.Code != http.StatusOK {
			t.Fatalf("%s: %d", answer, w.Code)
		}
		if got := e.stored(t, "t1", e.run.ID).Requirements[0].Answer; got != want {
			t.Fatalf("%s recorded as %q, want %q", answer, got, want)
		}
	}
}

func TestARunStillWaitingIsNotNamed(t *testing.T) {
	e := setup(t)
	two := paused(t, e, "t1", "hnd_a", "hnd_b")
	w := e.signed(t, e.note("done", "hnd_a", two, e.now))
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("one of two answered: %d %q, want 200 and no body", w.Code, w.Body)
	}
}

func TestASecondAnswerChangesNothing(t *testing.T) {
	e := setup(t)
	if w := e.signed(t, e.note("done", "hnd_1", e.run, e.now)); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	first := e.stored(t, "t1", e.run.ID)
	e.now = e.now.Add(10 * time.Second)
	// The same note again (a replay), and a different answer: neither moves it.
	for _, answer := range []string{"done", "skipped"} {
		w := e.signed(t, e.note(answer, "hnd_1", e.run, e.now))
		if w.Code != http.StatusOK {
			t.Fatalf("%s again: %d", answer, w.Code)
		}
	}
	again := e.stored(t, "t1", e.run.ID)
	if again.Requirements[0].Answer != "planque:done" || !again.Requirements[0].Answered.Equal(first.Requirements[0].Answered) {
		t.Fatalf("a second answer changed the pause: %+v", again.Requirements[0])
	}
}

func TestEveryRefusalRecordsNothing(t *testing.T) {
	e := setup(t)
	other := newKey(t)
	good := e.note("done", "hnd_1", e.run, e.now)
	cases := []struct {
		name   string
		body   []byte
		sig    string
		status int
		code   string
	}{
		{"unsigned", good, "", 401, planquehand.CodeSignature},
		{"signed by a key not pinned (the Chrome step key)", good, sign(t, other, planquehand.Label, good), 401, planquehand.CodeSignature},
		{"the pinned key under a Chrome label", good, sign(t, e.key, "planque/describe/v1", good), 401, planquehand.CodeSignature},
		{"the pinned key under checkout's label", good, sign(t, e.key, "planque/checkout/v2", good), 401, planquehand.CodeSignature},
		{"the signature in DER", good, derSig(t, e.key, good), 401, planquehand.CodeSignature},
		{"the signature padded", good, sign(t, e.key, planquehand.Label, good) + "==", 401, planquehand.CodeSignature},
		{"an unknown field", []byte(`{"answer":"done","at":"` + e.now.Format(time.RFC3339) + `","hand":"hnd_1","note":"x","run":"` + e.run.ID + `","tenant":"t1"}`), "", 400, planquehand.CodeShape},
		{"keys out of order", []byte(`{"at":"` + e.now.Format(time.RFC3339) + `","answer":"done","hand":"hnd_1","run":"` + e.run.ID + `","tenant":"t1"}`), "", 400, planquehand.CodeShape},
		{"a space", []byte(`{"answer": "done","at":"` + e.now.Format(time.RFC3339) + `","hand":"hnd_1","run":"` + e.run.ID + `","tenant":"t1"}`), "", 400, planquehand.CodeShape},
		{"a trailing newline", append(append([]byte{}, good...), '\n'), "", 400, planquehand.CodeShape},
		{"an answer outside the three", e.note("declined", "hnd_1", e.run, e.now), "", 400, planquehand.CodeShape},
		{"the runner's refused", e.note("refused", "hnd_1", e.run, e.now), "", 400, planquehand.CodeShape},
		{"a hand with a quote", []byte(`{"answer":"done","at":"` + e.now.Format(time.RFC3339) + `","hand":"h\"1","run":"` + e.run.ID + `","tenant":"t1"}`), "", 400, planquehand.CodeShape},
		{"at not in UTC", []byte(`{"answer":"done","at":"` + e.now.In(time.FixedZone("x", 3600)).Format(time.RFC3339) + `","hand":"hnd_1","run":"` + e.run.ID + `","tenant":"t1"}`), "", 400, planquehand.CodeShape},
		{"a missing field", []byte(`{"answer":"done","at":"` + e.now.Format(time.RFC3339) + `","hand":"hnd_1","run":"` + e.run.ID + `"}`), "", 400, planquehand.CodeShape},
		{"six minutes old", e.note("done", "hnd_1", e.run, e.now.Add(-6*time.Minute)), "", 401, planquehand.CodeStale},
		{"six minutes ahead", e.note("done", "hnd_1", e.run, e.now.Add(6*time.Minute)), "", 401, planquehand.CodeStale},
		{"too large", []byte(strings.Repeat("x", planquehand.MaxBody+1)), "", 413, planquehand.CodeTooLarge},
	}
	for _, c := range cases {
		sig := c.sig
		if sig == "" && c.status != 401 || c.code == planquehand.CodeStale {
			sig = sign(t, e.key, planquehand.Label, c.body)
		}
		w := e.post(c.body, sig)
		if w.Code != c.status || code(t, w) != c.code {
			t.Errorf("%s: %d %q, want %d %s", c.name, w.Code, w.Body, c.status, c.code)
		}
		if q := e.stored(t, "t1", e.run.ID).Requirements[0]; !q.Answered.IsZero() {
			t.Fatalf("%s recorded %+v", c.name, q)
		}
	}
}

func derSig(t *testing.T, k *ecdsa.PrivateKey, body []byte) string {
	t.Helper()
	sum := sha256.Sum256(append(append([]byte(planquehand.Label), 0), body...))
	der, err := ecdsa.SignASN1(rand.Reader, k, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(der)
}

func TestTheSignatureIsCheckedBeforeAnyPauseIsLookedUp(t *testing.T) {
	e := setup(t)
	theirs := paused(t, e, "t2", "hnd_9")
	other := newKey(t)
	// Unsigned, each of early, another run's, and a paused one answers the
	// same: an unsigned post learns nothing of what is paused.
	for _, body := range [][]byte{
		e.note("done", "hnd_none", e.run, e.now),
		e.note("done", "hnd_9", e.run, e.now),
		e.note("done", "hnd_1", e.run, e.now),
		e.note("done", "hnd_9", theirs, e.now),
	} {
		w := e.post(body, sign(t, other, planquehand.Label, body))
		if w.Code != 401 || code(t, w) != planquehand.CodeSignature {
			t.Fatalf("unsigned %s: %d %q", body, w.Code, w.Body)
		}
	}
}

func TestANoteForAnotherTenantsPauseIsNotFound(t *testing.T) {
	e := setup(t)
	theirs := paused(t, e, "t2", "hnd_9")
	// t1 names t2's run and hand-over: t1 has no pause on it.
	n := planquehand.Note{Answer: "done", At: e.now.Format(time.RFC3339), Hand: "hnd_9", Run: theirs.ID, Tenant: "t1"}.Canonical()
	if w := e.signed(t, n); w.Code != http.StatusNotFound {
		t.Fatalf("another tenant's: %d", w.Code)
	}
	if q := e.stored(t, "t2", theirs.ID).Requirements[0]; !q.Answered.IsZero() {
		t.Fatalf("t2's pause answered from t1: %+v", q)
	}
}

func TestANoteNamingAnotherRunIsRefused(t *testing.T) {
	e := setup(t)
	mine := paused(t, e, "t1", "hnd_2")
	// The note names mine, but e.run is the one paused on hnd_1.
	w := e.signed(t, e.note("done", "hnd_1", mine, e.now))
	if w.Code != http.StatusConflict || code(t, w) != planquehand.CodeOtherRun {
		t.Fatalf("another run's hand-over: %d %q", w.Code, w.Body)
	}
	for _, r := range []run.Run{e.run, mine} {
		for _, q := range e.stored(t, "t1", r.ID).Requirements {
			if !q.Answered.IsZero() {
				t.Fatalf("recorded on %s: %+v", r.ID, q)
			}
		}
	}
}

func TestAnEarlyNoteIsSentAgainAndALateOneIsNobodys(t *testing.T) {
	e := setup(t)
	early := e.note("done", "hnd_later", e.run, e.now)
	w := e.signed(t, early)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "no run has paused on this hold yet") {
		t.Fatalf("early: %d %q", w.Code, w.Body)
	}
	late := e.note("done", "hnd_later", e.run, e.now.Add(-planquehand.PauseWindow-time.Second))
	if w := e.signed(t, late); w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("past the pause window: %d %q", w.Code, w.Body)
	}
}

func TestARunNoLongerPausedIsNotNamed(t *testing.T) {
	e := setup(t)
	_, err := run.Change(ctx, e.runs, e.stored(t, "t1", e.run.ID), e.now, func(n *run.Run) error {
		n.Status = run.Cancelled
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if w := e.signed(t, e.note("done", "hnd_1", e.run, e.now)); w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("a run that went on: %d %q", w.Code, w.Body)
	}
}

func TestOnlyPostIsTaken(t *testing.T) {
	e := setup(t)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/planque/hands", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatal(w.Code)
	}
}

func TestPinnedKeys(t *testing.T) {
	runs := memory.NewRuns()
	a, b := spki(t, newKey(t)), spki(t, newKey(t))
	rsa := "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA"
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	for name, keys := range map[string][]string{
		"none":         nil,
		"three":        {a, b, a},
		"not base64":   {"not a key!"},
		"not SPKI":     {rsa},
		"P-384":        {spki(t, p384)},
		"from env, ''": planquehand.Keys(""),
	} {
		if _, err := planquehand.New(keys, runs, nil); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if _, err := planquehand.New(planquehand.Keys(a+", "+b), runs, nil); err != nil {
		t.Fatalf("two keys, rotating: %v", err)
	}
}

func TestEitherOfTwoPinnedKeysSigns(t *testing.T) {
	e := setup(t)
	next := newKey(t)
	h, err := planquehand.New([]string{spki(t, e.key), spki(t, next)}, e.runs, quiet)
	if err != nil {
		t.Fatal(err)
	}
	h.Now = func() time.Time { return e.now }
	e.h = h
	body := e.note("done", "hnd_1", e.run, e.now)
	if w := e.post(body, sign(t, next, planquehand.Label, body)); w.Code != http.StatusOK {
		t.Fatalf("the next key: %d %q", w.Code, w.Body)
	}
}
