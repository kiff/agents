package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// draftChecked is what tafs cloud's check answered: OK with the version it
// checked, or Approve's own answer (the "failed: …" Coach hears from an
// owner's app) and its reason code.
type draftChecked struct {
	OK      bool
	Version string
	Answer  string
	Code    string
	// Redraft: a refusal a new draft mends, which tafs cloud hands Coach as
	// the phone reads the chat, before the card is drawn (kiff/tafs
	// handler.ts precheck): tafs cloud's own list, marked on its answer.
	Redraft bool
	// CheckedOnRead: whether tafs cloud checks this card's draft as the
	// owner's app reads the chat, before drawing it (kiff/tafs
	// checkedOnReadFor, the rule markSigns uses), for an app that can sign
	// what appCan says. tafs cloud's word, never a copy of its rule here.
	CheckedOnRead bool
	// Built is the Card set tafs cloud built from the agreed rules, when the check answers the built step for a
	// phone that can sign it (appCan): the owner's app signs that set, never Coach's draft.
	Built *builtAsk
	// Step is the step the check took for the card (tafs cloud's stepFor: tools_and_cards, built_cards…), on
	// every outcome, so the log says which path a refusal came from: Coach's draft or the built set.
	Step string
}

// appCan is what the owner's app says it can sign as it reads the chat
// (kiff/tafs: the Android and iOS apps with an approval key send these), so
// the check answers checked_on_read for the card that app would draw.
var appCan = []string{"tools_and_cards", "key_and_cards", "signs"}

// appCanBuilt is what the app adds when the chat's read offers the built set for the grant (kiff/tafs Android
// AppModel.builtOffered): the Cards tafs cloud built from the agreed rules, alone or with the tools or the key.
var appCanBuilt = []string{"built_cards", "built_combined"}

// canFor is what the app says it can sign for grant: appCan, plus the built set where the app offers it, on a grant
// whose digest it holds and shows (builtOffered's first bar; the harness's browser is planque's hosted one, never the
// owner's Chrome, the other bar). A grant it can't read is never offered: the card keeps today's step.
func (t *test) canFor(ctx context.Context, grant string) []string {
	g, err := t.phone.Grant(ctx, grant)
	if err != nil || g.Digest == "" {
		return appCan
	}
	return append(slices.Clone(appCan), appCanBuilt...)
}

// checkDraft asks tafs cloud whether Approve would sign draft, at version, for
// grant: the harness confirms drafts in KIFF itself, so without it none of
// Approve's checks ran on an Eval's draft (Eval 43681227913, whose Card named
// another connection's tool and was signed). The grant is read with the
// phone's own signed read of its grants, as the app hands it over.
func (t *test) checkDraft(ctx context.Context, grant, draft, version string) (draftChecked, error) {
	proof, err := t.phone.GrantsProof(ctx)
	if err != nil {
		return draftChecked{}, err
	}
	cloud := &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: bearerAuth(t.cfg.session)}
	body := map[string]any{"draft": draft, "shown_draft": version, "can": t.canFor(ctx, grant)}
	a, err := cloud.DoWith(ctx, http.MethodPost, "/v1/connect/grants/"+url.PathEscape(grant)+"/check",
		body, http.Header{"Planque-Device-Signature": {proof}})
	if err != nil {
		return draftChecked{}, fmt.Errorf("tafs cloud's check of the draft: %w", err)
	}
	if err := a.Err(); err != nil {
		return draftChecked{}, fmt.Errorf("tafs cloud's check of the draft: %w", err)
	}
	checked, err := checkedFrom(a.Body)
	if err == nil {
		t.logf("%s", checkLine(checked))
	}
	return checked, err
}

// checkLine is the log's line for one check: the step it took and its outcome, names and codes only.
func checkLine(c draftChecked) string {
	step := c.Step
	if step == "" {
		step = "not said"
	}
	if c.OK {
		return "check: step " + step + ", ok"
	}
	return "check: step " + step + ", refused " + cmp.Or(c.Code, "with no code")
}

// draftVersion is the version KIFF shows for draft now: the one the check is
// asked at, as an app sends the version it read.
func (t *test) draftVersion(ctx context.Context, draft string) (string, error) {
	d, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/agent-drafts/"+url.PathEscape(draft), nil)
	if err != nil || d.Err() != nil {
		return "", fmt.Errorf("reading the draft %s: %v %v", draft, err, d.Err())
	}
	version, _ := d.Body["version"].(string)
	t.keepView(draft, d.Body)
	return version, nil
}

// checkedFrom reads the check's answer. A read again (its Cards or the Cards
// in force unread, another version than read) isn't a refusal to hand Coach:
// the app would read again, and the harness read the draft just before, so
// it fails the step, with the code.
func checkedFrom(body map[string]any) (draftChecked, error) {
	str := func(k string) string { s, _ := body[k].(string); return s }
	// A tafs cloud that doesn't say it (before kiff/tafs#1095) would leave
	// the harness guessing which cards the read checks: it stops instead.
	onRead, said := body["checked_on_read"].(bool)
	if !said && str("outcome") != "read_again" {
		return draftChecked{}, errors.New("tafs cloud's check didn't say checked_on_read: it needs kiff/tafs#1095 deployed")
	}
	checked, err := outcomeFrom(body)
	checked.CheckedOnRead = onRead
	checked.Step = str("step")
	if checked.OK {
		checked.Built = builtFrom(body)
	}
	return checked, err
}

// outcomeFrom reads a check's outcome, the same on both check routes: ok with
// the version checked, a refusal with Approve's answer and code, or a read
// again, which fails the step with its code.
func outcomeFrom(body map[string]any) (draftChecked, error) {
	str := func(k string) string { s, _ := body[k].(string); return s }
	switch str("outcome") {
	case "ok":
		if str("version") == "" {
			return draftChecked{}, errors.New("tafs cloud's check said ok with no version")
		}
		return draftChecked{OK: true, Version: str("version")}, nil
	case "answered":
		if !strings.HasPrefix(str("answer"), "failed: ") && !strings.HasPrefix(str("answer"), "already approved") {
			return draftChecked{}, fmt.Errorf("tafs cloud's check answered %q, not a refusal", str("answer"))
		}
		redraft, _ := body["redraft"].(bool)
		return draftChecked{Answer: str("answer"), Code: str("code"), Redraft: redraft}, nil
	case "read_again":
		return draftChecked{}, fmt.Errorf("tafs cloud's check said to read the draft again (%s)", str("code"))
	}
	return draftChecked{}, fmt.Errorf("tafs cloud's check answered outcome %q", str("outcome"))
}
