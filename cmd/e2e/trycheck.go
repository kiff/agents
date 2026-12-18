package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// A version's trial, as tafs cloud lets an owner start one: the owner's app
// asks tafs cloud's Try first (POST /v1/tafs/{id}/versions/{n}/try), which
// refuses a draft its checks don't pass (a money lookup on the reads Card, a
// pay total, a money write the version closes) before any trial runs. The e2e
// keeps its tafs in kiff/agents, which tafs cloud can't read, so it asks the
// same checks through tafs cloud's test route (POST /v1/test/try, a test
// account's own, signed in as its person), and a refusal fails the stage with
// its code, as it stops a person's Try.

// tryRefusal is tafs cloud's refusal of a version's trial: its code and words.
type tryRefusal struct {
	Code  string `json:"code"`
	Error string `json:"error"`
}

// tryChecked asks tafs cloud whether version n of the taf whose agent is
// agent, under the KIFF draft (its id: tafs cloud reads its Cards from KIFF),
// may be tried: nil when it may, an error naming tafs cloud's code when it
// refuses, and an error when tafs cloud doesn't answer.
func (t *test) tryChecked(ctx context.Context, agent string, n int, draft string) error {
	cloud := &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: bearerAuth(t.cfg.session)}
	a, err := cloud.Do(ctx, http.MethodPost, "/v1/test/try", map[string]any{"agent": agent, "n": n, "draft": draft})
	if err != nil {
		return fmt.Errorf("tafs cloud's Try for version %d: not answered: %w", n, err)
	}
	if a.Status == http.StatusConflict {
		var r tryRefusal
		_ = json.Unmarshal([]byte(a.Raw), &r)
		if r.Code == "" {
			r.Code = "unnamed"
		}
		return fmt.Errorf("tafs cloud's Try refused version %d (%s): %s", n, r.Code, r.Error)
	}
	if a.Err() != nil {
		return fmt.Errorf("tafs cloud's Try for version %d: %d (it answers only a test account tafs cloud names, signed in as its person)", n, a.Status)
	}
	return nil
}
