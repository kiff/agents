package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/kiff/agents/tool/show"
)

// The bench's Agree goes through tafs cloud's own check before it's answered here, as a person's app's does: tafs cloud
// draws the notice's rows (when it serves them) and takes the Agree only over the digest drawn, and refuses a blind
// Agree. Without this the bench answered each confirm in its own kiff/agents directly, and those checks never ran.
const (
	testThreadPath = "/v1/test/thread" // the chat read a person's app makes, through the same function: rows, served record
	testAgreePath  = "/v1/test/agree"  // the Agree, through the same checks as a person's answer
)

// threadNotice is a notice as tafs cloud's chat read serves it: its id and type, and its rows' digest when it serves
// KIFF's rows (or why there are none).
type threadNotice struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	RowsDigest string `json:"rows_digest"`
	LinesError string `json:"lines_error"`
}

// agreeVerdict is tafs cloud's answer to an Agree: taken, or refused with its code and words. unchecked says tafs cloud
// has no test-door Agree here (an older deploy), so the Agree was answered without its check, and the run says so.
type agreeVerdict struct {
	Taken     bool
	Code      string
	Words     string
	Unchecked bool
}

// grantsProof is the phone's fresh signed read of its planque grants, as the app sends with an Agree.
func (t *test) grantsProof(ctx context.Context) (string, error) {
	if t.proofFor != nil {
		return t.proofFor(ctx)
	}
	if t.phone == nil {
		return "", fmt.Errorf("no phone to sign the planque read")
	}
	return t.phone.GrantsProof(ctx)
}

// agreeThroughCloud asks tafs cloud to take the owner's Agree on confirm c, in the chat session: it reads the chat as the
// app does (tafs cloud keeps what it served, and draws the notice's rows), then sends the Agree with the drawn digest and
// a fresh planque read proof.
func (t *test) agreeThroughCloud(ctx context.Context, session string, c show.Component) (agreeVerdict, error) {
	proof, err := t.grantsProof(ctx)
	if err != nil {
		return agreeVerdict{}, fmt.Errorf("the Agree's planque read: %w", err)
	}
	cl := t.personCloud()
	h := http.Header{"Planque-Device-Signature": {proof}}
	a, err := cl.DoWith(ctx, http.MethodPost, testThreadPath, map[string]any{"agent": "setup", "session": session}, h)
	if err != nil {
		return agreeVerdict{}, fmt.Errorf("tafs cloud's chat read: not answered: %w", err)
	}
	if a.Status == http.StatusNotFound {
		return agreeVerdict{Unchecked: true}, nil
	}
	if a.Err() != nil {
		return agreeVerdict{}, fmt.Errorf("tafs cloud's chat read: %d", a.Status)
	}
	var thread struct {
		Components []threadNotice `json:"components"`
	}
	if json.Unmarshal([]byte(a.Raw), &thread) != nil {
		return agreeVerdict{}, fmt.Errorf("tafs cloud's chat read: not its shape")
	}
	// The digest of the rows drawn for the notice this confirm agrees to: the last one served with that id.
	digest := ""
	for _, n := range thread.Components {
		if n.ID == c.Agrees && n.Type == "notice" {
			digest = n.RowsDigest
		}
	}
	body := map[string]any{"agent": "setup", "session": session, "card": c.ID, "answer": "agree"}
	if digest != "" {
		body["rows_digest"] = digest
	}
	// A fresh proof for the Agree itself: tafs cloud takes each proof once.
	if proof, err = t.grantsProof(ctx); err != nil {
		return agreeVerdict{}, fmt.Errorf("the Agree's planque read: %w", err)
	}
	b, err := cl.DoWith(ctx, http.MethodPost, testAgreePath, body, http.Header{"Planque-Device-Signature": {proof}})
	if err != nil {
		return agreeVerdict{}, fmt.Errorf("tafs cloud's Agree: not answered: %w", err)
	}
	if b.Status == http.StatusNotFound {
		// The stack serves the test door's chat read, so it has the door: a missing Agree route is a fault, never an
		// Agree answered unchecked. Only a stack with no door at all (the read's 404, above) answers unchecked.
		return agreeVerdict{}, fmt.Errorf("tafs cloud serves %s but not %s: the Agree can't be checked", testThreadPath, testAgreePath)
	}
	if b.Status == http.StatusConflict {
		var r struct {
			Code  string `json:"code"`
			Words string `json:"words"`
		}
		_ = json.Unmarshal([]byte(b.Raw), &r)
		return agreeVerdict{Code: r.Code, Words: strings.TrimSpace(r.Words)}, nil
	}
	if b.Err() != nil {
		return agreeVerdict{}, fmt.Errorf("tafs cloud's Agree: %d", b.Status)
	}
	return agreeVerdict{Taken: true}, nil
}
