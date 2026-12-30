// Package planquehand receives planque's signed answers to a hand-over: a
// step a taf handed the person in their own Chrome (planque's browse_hand)
// was done, skipped, or expired. tafs cloud hands the note on as planque
// sent it, bytes and signature unchanged. The handler checks planque's
// signature with a pinned public key, records the answer on the run that
// paused on that hand-over, and names the run once it waits for nothing
// more, so tafs cloud can continue it through the agents API.
//
// The note is
//
//	{"answer":"done","at":"2026-12-09T20:30:00Z","hand":"<hand>","run":"<run>","tenant":"<tenant>"}
//
// exactly so: those five fields and no others, its keys in that order and no
// spaces (RFC 8785, JCS), each value a string. Its signature, in the
// Planque-Signature header, is planque's ECDSA P-256 signature of
// Label ‖ 0x00 ‖ the body's bytes, raw r‖s, base64url without padding: the
// bytes received are the bytes checked, so a body that isn't canonical is
// refused, never canonicalized first. planque signs it with a key of its own
// in KMS, kept for this alone: never its Chrome step key, whose public half
// is never pinned here, and whose labels are never this one.
//
// The run must be paused on exactly the hand-over (its requirement's
// exception "planque:<hand>") in that tenant, and be the run the note
// names. A note answers once: again, it changes nothing. A run waits for a
// hand-over at most half an hour (tool/kiff's HandWait), so an answer that never comes is the run's
// own expiry.
//
// A refusal's body is {"error":"<code>"}, one of the hand_ codes below, so
// tafs cloud passes it on by status and code. An early note's is the words
// kiffalert answers for a hold no run has paused on yet (NotPausedYet).
package planquehand

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server/kiffalert"
)

// Label is what planque signs a hand-over's answer under. A note signed
// under any other label (a Chrome step's, a welcome's) is refused.
const Label = "planque/hand_answered/v1"

// SignatureHeader carries planque's signature of the note.
const SignatureHeader = "Planque-Signature"

// Exception is the requirement's exception a run pauses on for a hand-over
// (run.HandException).
func Exception(hand string) string { return run.HandException(hand) }

// Answers are what a note may say, and what each is recorded as on the run's
// requirement: planque's own words, so the runner never reads a hand-over's
// expiry as a held call the owner refused (runner's NotAgain).
var Answers = map[string]string{
	"done":    "planque:done",
	"skipped": "planque:skipped",
	"expired": "planque:expired",
	"unknown": "planque:unknown",
}

// NotPausedYet is the 404's body for a note no run has paused on yet: the
// words tafs cloud reads as "early, send it again", the same as kiffalert's.
const NotPausedYet = "no run has paused on this hold yet"

// The codes a refusal names.
const (
	CodeSignature = "hand_signature" // 401: no pinned key signed it under Label
	CodeStale     = "hand_stale"     // 401: at is more than Tolerance from now
	CodeShape     = "hand_shape"     // 400: not a note (Read)
	CodeTooLarge  = "hand_too_large" // 413: over MaxBody
	CodeOtherRun  = "hand_other_run" // 409: another run is paused on the hand-over
)

// Tolerance is how far a note's at may be from now.
const Tolerance = 5 * time.Minute

// PauseWindow is how long after its at a note for a hand-over no run has
// paused on yet is 404, so it is sent again: the person may answer in the
// seconds before the run's pause is stored. Past it, 200: the note is
// nobody's here.
const PauseWindow = 2 * time.Minute

// MaxBody bounds a note, as tafs cloud does.
const MaxBody = 2048

// MaxKeys is the most planque public keys pinned at once: the key in use
// and, while it rotates, the next.
const MaxKeys = 2

// maxID bounds each id in a note.
const maxID = 128

// Handler receives planque's notes.
type Handler struct {
	keys []*ecdsa.PublicKey
	Runs run.Runs
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	Log *slog.Logger
}

// New is the handler for runs with planque's pinned public keys: each SPKI
// DER, base64url without padding, as planque's KMS key gives its public
// half. One to MaxKeys keys, each ECDSA P-256, or an error: with none, the
// route stays off.
func New(spkis []string, runs run.Runs, log *slog.Logger) (*Handler, error) {
	if len(spkis) == 0 || len(spkis) > MaxKeys {
		return nil, fmt.Errorf("planquehand: 1 to %d pinned keys, not %d", MaxKeys, len(spkis))
	}
	h := &Handler{Runs: runs, Log: log}
	for _, s := range spkis {
		k, err := parseKey(strings.TrimSpace(s))
		if err != nil {
			return nil, err
		}
		h.keys = append(h.keys, k)
	}
	return h, nil
}

func parseKey(spki string) (*ecdsa.PublicKey, error) {
	der, err := base64.RawURLEncoding.DecodeString(spki)
	if err != nil {
		return nil, errors.New("planquehand: a pinned key that isn't base64url")
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, errors.New("planquehand: a pinned key that isn't SPKI")
	}
	k, ok := pub.(*ecdsa.PublicKey)
	if !ok || k.Curve.Params().Name != "P-256" {
		return nil, errors.New("planquehand: a pinned key that isn't ECDSA P-256")
	}
	return k, nil
}

// Note is a hand-over's answer, as planque signs it.
type Note struct {
	Answer string `json:"answer"`
	At     string `json:"at"`
	Hand   string `json:"hand"`
	Run    string `json:"run"`
	Tenant string `json:"tenant"`
}

// Canonical is n's JCS bytes: its keys in order, no spaces. Every value is
// checked first (Read) to hold no character JSON escapes, so each string is
// written as it is.
func (n Note) Canonical() []byte {
	return []byte(`{"answer":"` + n.Answer + `","at":"` + n.At + `","hand":"` + n.Hand + `","run":"` + n.Run + `","tenant":"` + n.Tenant + `"}`)
}

// Read is the note body holds, or an error: exactly the five fields, each a
// string of the characters its field takes, the answer one of Answers, and
// body its canonical bytes.
func Read(body []byte) (Note, error) {
	var n Note
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&n); err != nil {
		return Note{}, errors.New("not a hand-over's answer")
	}
	if dec.More() {
		return Note{}, errors.New("more than one value")
	}
	for name, v := range map[string]string{"hand": n.Hand, "run": n.Run, "tenant": n.Tenant} {
		if !validID(v) {
			return Note{}, fmt.Errorf("%s: 1 to %d of a-z, A-Z, 0-9, '.', '_' and '-'", name, maxID)
		}
	}
	if _, ok := Answers[n.Answer]; !ok {
		return Note{}, errors.New("answer: done, skipped or expired")
	}
	if _, err := time.Parse(time.RFC3339, n.At); err != nil || !strings.HasSuffix(n.At, "Z") || len(n.At) > 40 || !validTime(n.At) {
		return Note{}, errors.New("at: RFC 3339, in UTC")
	}
	if !bytes.Equal(body, n.Canonical()) {
		return Note{}, errors.New("not canonical: the keys in order, no spaces, nothing else")
	}
	return n, nil
}

func validID(id string) bool {
	if id == "" || len(id) > maxID {
		return false
	}
	for _, c := range []byte(id) {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func validTime(at string) bool {
	for _, c := range []byte(at) {
		if !('0' <= c && c <= '9' || c == '-' || c == ':' || c == 'T' || c == 'Z' || c == '.') {
			return false
		}
	}
	return true
}

// Signed is the message planque's signature covers: Label ‖ 0x00 ‖ body.
func Signed(body []byte) []byte {
	out := append([]byte(Label), 0)
	return append(out, body...)
}

// Verify reports whether sig (raw r‖s, base64url) is one of keys' signature
// of body under Label.
func Verify(keys []*ecdsa.PublicKey, body []byte, sig string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || len(raw) != 64 {
		return false
	}
	sum := sha256.Sum256(Signed(body))
	r, s := new(big.Int).SetBytes(raw[:32]), new(big.Int).SetBytes(raw[32:])
	for _, k := range keys {
		if ecdsa.Verify(k, sum[:], r, s) {
			return true
		}
	}
	return false
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handler) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

// ServeHTTP answers 200 with kiffalert.Ready once the run waits for nothing
// more, and 200 with no body when the answer is recorded but the run still
// waits, or there's nothing to record it on (answered already, or a run that
// went on). 404 while no run has paused on the hand-over and the note is
// recent (PauseWindow), so it's sent again; 401 for a note whose signature,
// or time, doesn't check; 409 when another run is paused on the hand-over;
// 400 for a body that isn't a note; 503 when the store failed.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		refuse(w, http.StatusRequestEntityTooLarge, CodeTooLarge)
		return
	}
	// The signature first: an unsigned post learns nothing, not even which
	// bodies would be taken.
	if !Verify(h.keys, body, r.Header.Get(SignatureHeader)) {
		h.log().Info("planquehand: a note whose signature doesn't check")
		refuse(w, http.StatusUnauthorized, CodeSignature)
		return
	}
	n, err := Read(body)
	if err != nil {
		refuse(w, http.StatusBadRequest, CodeShape)
		return
	}
	at, _ := time.Parse(time.RFC3339, n.At)
	now := h.now()
	if d := now.Sub(at); d > Tolerance || d < -Tolerance {
		h.log().Info("planquehand: a note out of its time", "tenant", n.Tenant)
		refuse(w, http.StatusUnauthorized, CodeStale)
		return
	}
	rn, err := run.AnswerOn(r.Context(), h.Runs, n.Tenant, n.Run, Exception(n.Hand), Answers[n.Answer], now)
	switch {
	case errors.Is(err, run.ErrNotFound) && now.Sub(at) < PauseWindow:
		http.Error(w, NotPausedYet, http.StatusNotFound)
		return
	case errors.Is(err, run.ErrNotFound):
		h.log().Info("planquehand: no run paused on the hand-over", "tenant", n.Tenant)
		w.WriteHeader(http.StatusOK)
		return
	case errors.Is(err, run.ErrOtherRun):
		h.log().Info("planquehand: the hand-over is another run's", "tenant", n.Tenant)
		refuse(w, http.StatusConflict, CodeOtherRun)
		return
	case err != nil:
		h.log().Error("planquehand: recording the answer", logsafe.Attr(err))
		http.Error(w, "try again", http.StatusServiceUnavailable)
		return
	}
	if !kiffalert.IsReady(rn, now) {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(kiffalert.ReadyOf(rn))
}

// refuse answers status with {"error":code}.
func refuse(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"error":"`+code+`"}`+"\n")
}

// Keys reads the pinned keys from v, comma-separated: none is "", the route off.
func Keys(v string) []string {
	var out []string
	for _, k := range strings.Split(v, ",") {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}
