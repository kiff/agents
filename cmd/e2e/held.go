package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The owner answers a held call on the phone, as the tafs app does (kiff/tafs
// #31): Face ID signs KIFF's kiff.answer.v1 message over this hold, this
// answer and the hold's accounting version, with the phone's key, and the
// answer goes to KIFF with the signature. A session bound
// to a phone's key can't answer any other way.

// answerMessage is KIFF's signed answer message, kiff.answer.v1, one field per
// line (as kiff/tafs KIFFClient.answerMessage writes it).
// No next step and no note: the owner's answer only. A held purchase's has a
// last line, purchase, which names the case the phone drew; any other has none.
func answerMessage(tenant, exception, answer string, version int64, signedAt, purchase string) []byte {
	lines := []string{"kiff.answer.v1", tenant, exception, answer, "", "", strconv.FormatInt(version, 10), signedAt}
	if purchase != "" {
		lines = append(lines, purchase)
	}
	return []byte(strings.Join(lines, "\n"))
}

// purchaseLine is the line that an answer to a held purchase signs, of the case
// that the held call shows, or "" where it's no purchase.
func purchaseLine(held map[string]any) (string, error) {
	p, ok := held["purchase"].(map[string]any)
	if !ok {
		return "", nil
	}
	id, _ := p["case_id"].(string)
	digest, _ := p["digest"].(string)
	version, ok := p["version"].(float64)
	if id == "" || digest == "" || !ok {
		return "", errors.New("the held purchase names no case to sign")
	}
	return fmt.Sprintf("purchase:%s:%d:%s", id, int64(version), digest), nil
}

// signAnswer is the phone's signature over the answer: base64 DER ECDSA over
// the message's SHA-256, as the app's Secure Enclave key makes it.
func signAnswer(key *ecdsa.PrivateKey, msg []byte) (string, error) {
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// answerKey is the key KIFF checks an answer's kiff.answer.v1 signature
// against (kiff/cloud handlers/mandate_exceptions.go): an answer that grants
// authority, approve-once or change-card, from a phone that holds an approval
// key is that key's, behind Face ID, and KIFF refuses the device key's
// (approval_key_required); a refusal takes authority away, so it's always the
// device key's. With no approval key, the device key signs every answer.
func answerKey(answer string, device, approval *ecdsa.PrivateKey) *ecdsa.PrivateKey {
	if approval != nil && (answer == "approve-once" || answer == "change-card") {
		return approval
	}
	return device
}

// answerHold answers KIFF's hold exception with answer, "approve-once" or
// "reject", signed by the phone (answerKey). It first checks that the same answer,
// unsigned, is refused: the signature is what makes it the owner's.
func (t *test) answerHold(ctx context.Context, exception, answer string) error {
	path := "/v1/me/card-exceptions/" + url.PathEscape(exception)
	e, err := t.kiff.Do(ctx, http.MethodGet, path, nil)
	if err != nil || e.Err() != nil {
		return fmt.Errorf("reading the held call: %v %v", err, e.Err())
	}
	if status, _ := e.Body["status"].(string); status != "held" {
		return fmt.Errorf("the held call is %q, not held", status)
	}
	version, ok := e.Body["accounting_version"].(float64)
	if !ok {
		return fmt.Errorf("the held call has no accounting_version")
	}
	purchase, err := purchaseLine(e.Body)
	if err != nil {
		return err
	}

	unsigned, err := t.kiff.Do(ctx, http.MethodPost, path+"/"+answer, map[string]any{})
	if err != nil {
		return err
	}
	if unsigned.Status != http.StatusForbidden || !strings.Contains(unsigned.Raw, "signature_required") {
		return fmt.Errorf("an unsigned %s was answered %d %s; want 403 signature_required", answer, unsigned.Status, oneLine(unsigned.Raw))
	}

	signedAt := time.Now().UTC().Format(time.RFC3339)
	var approval *ecdsa.PrivateKey
	if t.phone != nil {
		approval = t.phone.ApprovalKey
	}
	sig, err := signAnswer(answerKey(answer, t.pk, approval), answerMessage(t.tenant, exception, answer, int64(version), signedAt, purchase))
	if err != nil {
		return err
	}
	a, err := t.kiff.Do(ctx, http.MethodPost, path+"/"+answer, map[string]any{"signature": map[string]string{"signed_at": signedAt, "value": sig}})
	if err != nil || a.Err() != nil {
		return fmt.Errorf("the phone's signed %s: %v %v", answer, err, a.Err())
	}
	return nil
}

// heldCall is a call KIFF asks its person about, or asked.
type heldCall struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Status  string `json:"status"`
}

// held reads the account's calls KIFF asked its person about, as the app's list of what needs them does.
func (t *test) held(ctx context.Context) ([]heldCall, error) {
	a, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/card-exceptions", nil)
	if err != nil {
		return nil, err
	}
	if err := a.Err(); err != nil {
		return nil, err
	}
	var w struct {
		Exceptions []heldCall `json:"exceptions"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &w); err != nil {
		return nil, fmt.Errorf("KIFF's held calls: %w", err)
	}
	return w.Exceptions, nil
}

// heldCalls is the person who says yes to what a taf's Card asks them.
type heldCalls struct {
	list   func(context.Context) ([]heldCall, error)
	answer func(ctx context.Context, exception, answer string) error
	// goOn tells the waiting run of the answer, and says whether it heard: not yet, where KIFF's answer couldn't be read.
	goOn func(ctx context.Context, exception string) (bool, error)
}

// goOnHeld tells tafs cloud that a held call has its answer, as every app does right after it: the run that waits on it goes
// on then. tafs cloud asks KIFF for the answer itself, so nothing goes on by this word alone. A run that went on already is no
// fault. One that waits still, since KIFF's answer couldn't be read or the run was busy, isn't told: it's asked again.
func (c *liveWeeklyChat) goOnHeld(ctx context.Context, taf, exception string) (bool, error) {
	a, err := c.cloud().Do(ctx, http.MethodPost, "/v1/tafs/"+url.PathEscape(taf)+"/holds/"+url.PathEscape(exception)+"/continue", map[string]any{})
	if err != nil {
		return false, fmt.Errorf("going on after the yes: %w", err)
	}
	if err := a.Err(); err != nil && a.Status != http.StatusConflict {
		return false, fmt.Errorf("going on after the yes: %w", err)
	}
	return a.Body["status"] != "waiting", nil
}

// errNotMade is a call that has its yes, and wasn't made while the run watched.
var errNotMade = errors.New("approved, and not made since")

// errNotHeard is a call that has its yes, and whose run couldn't be told of it while the run watched: nothing was let go, so it
// says nothing of whether the call would be made.
var errNotHeard = errors.New("approved, and its run not told of it yet")

// approve says yes, once, to each call held for taf now, and to no other taf's, then waits until each was made: an
// approval is KIFF's leave for that one call, and the taf goes on with it once it's told. It gives how many it approved.
func (h heldCalls) approve(ctx context.Context, taf string, within time.Duration, wait func(context.Context) error) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	all, err := h.list(ctx)
	if err != nil {
		return 0, err
	}
	open, unheard := map[string]bool{}, map[string]bool{}
	tell := func(id string) error {
		heard, err := h.goOn(ctx, id)
		if heard {
			delete(unheard, id)
		} else {
			unheard[id] = true
		}
		return err
	}
	for _, c := range all {
		if c.Subject != taf || c.Status != "held" {
			continue
		}
		if err := h.answer(ctx, c.ID, "approve-once"); err != nil {
			return len(open), err
		}
		open[c.ID] = true
		if err := tell(c.ID); err != nil {
			return len(open), err
		}
	}
	for {
		waiting := false
		for _, c := range all {
			waiting = waiting || open[c.ID] && (c.Status == "held" || c.Status == "approved")
		}
		if !waiting {
			return len(open), nil
		}
		if err := wait(ctx); err != nil {
			if len(unheard) > 0 {
				return len(open), fmt.Errorf("%w: %w", errNotHeard, err)
			}
			return len(open), fmt.Errorf("%w: %w", errNotMade, err)
		}
		for id := range unheard {
			if err := tell(id); err != nil {
				return len(open), err
			}
		}
		if all, err = h.list(ctx); err != nil {
			return len(open), err
		}
	}
}
