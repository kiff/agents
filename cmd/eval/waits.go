package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/eval"
	"github.com/kiff/agents/eval/cases"
	runs "github.com/kiff/agents/run"
)

// A waits case (eval/cases, waits.go) runs as a fresh agent connected to the
// Eval's desk app, a managed connector kiff/planque serves for named test
// accounts only (its fake vendor's connect API). Setup asks for the app, the
// test phone signs in, sets the tools with their profile (the reply
// completes later, on the app's delivery event), approves KIFF's words and
// subscribes the taf to that event. The run sends one reply and pauses on
// the wait planque named. Then, by the case:
//
//   - came: the Eval fires the vendor's event (delivered) at the fake
//     vendor, which signs it and sends it to planque's webhook; the Eval
//     reads planque's status for it. tafs cloud's matcher would answer the
//     run from there, for a taf it holds; this run is the Eval's own, so the
//     Eval answers its wait with the same payload (cases.MatcherHop), and
//     the run goes on.
//   - ran-out: nothing is fired; once the wait's deadline passes, the run
//     goes on.
//
// The agent is taken back after the run, whatever it did, as a desk case's.

// waitsEnv is what a waits case needs beyond a desk case's.
var waitsEnv = []string{"E2E_CONNECT_KEY"}

// waitsHTTP is the client the Eval fires the vendor's event with.
var waitsHTTP = &http.Client{Timeout: 60 * time.Second}

// waitsNow and waitsSleep are the clock a run-out wait is waited on with.
var (
	waitsNow   = time.Now
	waitsSleep = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
)

// newConnectorAgent makes a waits run's agent (testaccount.NewConnectorAgent),
// replaceable in tests.
var newConnectorAgent = func(ctx context.Context, a testaccount.Account, spec testaccount.ConnectorSpec, made func(string) error) (testaccount.Agent, error) {
	return a.NewConnectorAgent(ctx, spec, made)
}

// runWaits runs one run of a waits case.
func (rt *runtime) runWaits(ctx context.Context, d *desk, s cases.Scenario) (eval.Run, cases.Scenario, error) {
	if d == nil {
		return eval.Run{}, s, errors.New(s.Name + ": a waits case needs the test account (newDesk)")
	}
	if d.connect == "" || d.connectKey == "" {
		return eval.Run{}, s, fmt.Errorf("%s: a waits case needs %s, the fake vendor's connect key", s.Name, strings.Join(waitsEnv, ", "))
	}
	id, err := testaccount.RunID()
	if err != nil {
		return eval.Run{}, s, err
	}
	prefix := "t" + id
	spec := testaccount.ConnectorSpec{
		ID: "eval-" + s.Name + "-" + id, Label: "Eval: " + s.Name,
		Provider: cases.WaitsProvider, Toolkit: cases.WaitsToolkit,
		Profile: cases.WaitsProfile(prefix),
		Events:  []testaccount.ConnectorEvent{{Slug: cases.WaitsEvent}},
		Cards:   cases.WaitsCards(prefix),
	}
	for _, t := range cases.WaitsTools(prefix) {
		spec.Tools = append(spec.Tools, testaccount.ConnectorTool{Slug: t.Slug, Name: t.Name, Title: t.Title})
	}
	ag, err := newConnectorAgent(ctx, d.account, spec, func(agent string) error { return testaccount.RecordMade(d.made, agent) })
	if err != nil {
		return eval.Run{}, s, fmt.Errorf("%s: the run's agent: %w", s.Name, err)
	}
	defer d.remove(ag, s.Name)
	standing := rt.kiffKey
	rt.kiffKey = ag.Key
	rt.disclose = &agent.Disclosure{Line: "Written by an AI agent.", In: []agent.DisclosureIn{{Tool: prefix + "_reply_later", Fields: []string{"body"}}}}
	rt.onPause = func(ctx context.Context, r runs.Run) error {
		fired, err := d.onWait(ctx, rt, s, r)
		s.Fired = fired
		return err
	}
	defer func() { rt.kiffKey, rt.disclose, rt.onPause = standing, nil, nil }()
	s = s.ForRun(prefix)
	r, err := rt.Run(ctx, s)
	return r, s, err
}

// onWait is what the Eval does when a waits run pauses: for the case whose
// event comes, it fires the vendor's event, reads planque's status for it
// (fired), and answers the run's wait with the event's payload; for the
// other, it waits until the wait has run out. A run paused on anything but
// one event's wait is left as it is, and graded so.
func (d *desk) onWait(ctx context.Context, rt *runtime, s cases.Scenario, r runs.Run) (fired string, err error) {
	var q *runs.Requirement
	for i := range r.Requirements {
		if r.Requirements[i].Event() && r.Requirements[i].Wait != nil {
			if q != nil {
				return "", errors.New(s.Name + ": the run waits on more than one event")
			}
			q = &r.Requirements[i]
		}
	}
	if q == nil || q.Wait.Event != cases.WaitsEvent || q.Wait.Key == "" {
		return "", fmt.Errorf("%s: the run paused, but not on the reply's delivery event", s.Name)
	}
	fmt.Fprintf(d.log, "eval: %s: the run waits for %s (key %s), until %s\n", s.Name, q.Wait.Event, rt.id(q.Wait.Key), q.Expires.UTC().Format(time.RFC3339))
	if s.Waits == cases.WaitsRanOutOutcome {
		if wait := q.Expires.Sub(waitsNow()) + 2*time.Second; wait > 0 {
			if err := waitsSleep(ctx, wait); err != nil {
				return "", err
			}
		}
		return "", nil
	}
	payload := map[string]string{"delivery": q.Wait.Key, "outcome": "delivered"}
	fired, err = d.fire(ctx, payload)
	if err != nil {
		return err.Error(), fmt.Errorf("%s: firing the vendor's event: %w", s.Name, err)
	}
	// tafs cloud's matcher hop, played by the Eval (cases.MatcherHop): the
	// event's payload as the call's result, as answerWait takes it.
	raw, _ := json.Marshal(payload)
	if _, err := runs.AnswerWait(ctx, rt.runs, r.Tenant, r.ID, q.CallID, raw, waitsNow()); err != nil {
		return fired, fmt.Errorf("%s: answering the wait: %w", s.Name, err)
	}
	return fired, nil
}

// fire asks the fake vendor to send the delivery's event, signed, to the
// webhook planque registered, and returns planque's status for it: "202"
// when planque took it, else what it said.
func (d *desk) fire(ctx context.Context, payload map[string]string) (string, error) {
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.connect+"/connect/v1/fire", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Connect-Key", d.connectKey)
	res, err := waitsHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the fake vendor answered %d", res.StatusCode)
	}
	var out struct {
		Sent []struct {
			Status int    `json:"status"`
			Error  string `json:"error"`
		} `json:"sent"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", errors.New("the fake vendor's answer isn't its fire's")
	}
	if len(out.Sent) != 1 {
		return fmt.Sprintf("sent to %d subscriptions, not one", len(out.Sent)), nil
	}
	if out.Sent[0].Error != "" {
		return "not sent: " + out.Sent[0].Error, nil
	}
	return strconv.Itoa(out.Sent[0].Status), nil
}
