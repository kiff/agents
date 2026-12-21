package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kiff/agents/session"
)

// checkRoute is tafs cloud's check of a Card draft before it's signed, the
// route the harness names in its log: the same checks Approve makes on an
// owner's app (kiff/tafs approval.ts checkDraft), with nothing signed.
const checkRoute = "POST /v1/connect/grants/{grant}/check"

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
// whose digest it holds and shows (builtOffered's first bar; the bench's browser is planque's hosted one, never the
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
	conversation, err := t.checkConversation(ctx)
	if err != nil {
		return draftChecked{}, err
	}
	if conversation != nil {
		body["conversation"] = conversation
	}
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

// checkConversation is the conversation a draft check shows tafs cloud: the
// person's own messages, and the cards and answers, of the chat being
// answered (cardSession), in order, so its check reads the rules the owner
// agreed there by its own rule (kiff/tafs rulesAgreement), as the phone's
// read of the chat does (Eval 45028072347: a confirm skipped and a notice
// whose words gave no figures were signed here, where the phone would have
// sent them back to Coach). The person's words are what each tool's line must
// quote (tool_unjustified): without them no line can, and every setup was
// refused (bench runs 50657483799 and task 22's). Nil outside the setup's
// chat: the check then says it didn't check them (rules_unchecked).
func (t *test) checkConversation(ctx context.Context) ([]session.Event, error) {
	// The bench replay (-bench-replay) has no chat: its conversation is the brief and the facts (replayConversation).
	if t.replayConversation != nil {
		return t.replayConversation, nil
	}
	if t.cardSession == "" {
		return nil, nil
	}
	_, events, err := t.sessions.Read(ctx, t.tenant, t.cardSession)
	if err != nil {
		return nil, fmt.Errorf("reading the chat for the draft's check: %w", err)
	}
	shown := []session.Event{}
	for _, e := range events {
		if e.Kind == session.OwnerMessage || e.Kind == session.Component || e.Kind == session.Answered {
			shown = append(shown, e)
		}
	}
	return shown, nil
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

// noAppCheckRoute is tafs cloud's check of a taf with no app's draft (an
// approval with a draft and no grant): Approve's own checks on it (kiff/tafs
// approval.ts checkNoApp, decideNoApp's), with nothing signed.
const noAppCheckRoute = "POST /v1/connect/drafts/{draft}/check"

// checkNoAppDraft asks tafs cloud whether Approve would sign a taf with no
// app's draft, at version. The approval card it checks is the one the chat
// shows for that draft (checkConversation), which must carry no grant; an
// empty conversation is refused as another card's draft would be. planque's
// grants are read with the phone's own signed read: a taf whose agent has a
// connection is never approved with no app.
func (t *test) checkNoAppDraft(ctx context.Context, draft, version string) (draftChecked, error) {
	proof, err := t.phone.GrantsProof(ctx)
	if err != nil {
		return draftChecked{}, err
	}
	conversation, err := t.checkConversation(ctx)
	if err != nil {
		return draftChecked{}, err
	}
	if conversation == nil {
		conversation = []session.Event{}
	}
	cloud := &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: bearerAuth(t.cfg.session)}
	a, err := cloud.DoWith(ctx, http.MethodPost, "/v1/connect/drafts/"+url.PathEscape(draft)+"/check",
		map[string]any{"shown_draft": version, "conversation": conversation}, http.Header{"Planque-Device-Signature": {proof}})
	if err != nil {
		return draftChecked{}, fmt.Errorf("tafs cloud's check of the draft with no app: %w", err)
	}
	if err := a.Err(); err != nil {
		return draftChecked{}, fmt.Errorf("tafs cloud's check of the draft with no app: %w", err)
	}
	return outcomeFrom(a.Body)
}

// grantOf is the grant of this run that agent's Card covers: a version's
// draft is checked against the taf's own connection, as its Card's.
func (t *test) grantOf(ctx context.Context, agent string) (string, error) {
	for _, id := range t.grants {
		g, err := t.phone.Grant(ctx, id)
		if err != nil {
			return "", err
		}
		if g.Request.Agent == agent && g.Status == "connected" {
			return id, nil
		}
	}
	return "", fmt.Errorf("no connected grant of this run is for the draft's taf %q", agent)
}

// confirmChecked is a version's draft confirmed in KIFF once tafs cloud's
// check passes it (as "trial" when as says so): a refusal fails the step with
// Approve's answer, as there's no card of Coach's here to hand it to.
func (t *test) confirmChecked(ctx context.Context, draft string, d map[string]any, as string) (answer, error) {
	version, _ := d["version"].(string)
	agent, _ := d["agent_id"].(string)
	grant, err := t.grantOf(ctx, agent)
	if err != nil {
		return answer{}, err
	}
	checked, err := t.checkDraft(ctx, grant, draft, version)
	if err != nil {
		return answer{}, err
	}
	if !checked.OK {
		return answer{}, fmt.Errorf("tafs cloud's check (%s) refused the version's Card (%s): %s", checkRoute, checked.Code, checked.Answer)
	}
	t.logf("the version's draft passed tafs cloud's check (%s), then confirmed in KIFF", checkRoute)
	t.keepView(draft, d)
	body, confirmed, err := t.confirmBody(ctx, draft, checked.Version, as == "trial")
	if err != nil {
		return answer{}, err
	}
	if as != "" {
		body["as"] = as
	}
	a, err := t.kiff.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/"+draft+"/confirm", body)
	if err == nil && a.Err() == nil {
		confirmed()
	}
	return a, err
}

// refusedAnswer is the card's answer to Coach for a draft tafs cloud's check
// refused: Approve's own words, as an owner's app hands them to Coach, so
// Coach drafts again on the same "failed: …".
func refusedAnswer(c component, refused string) string {
	return fmt.Sprintf("[%s %s] %s", c.Type, c.ID, refused)
}

// noteRefusal counts a draft tafs cloud's check refused, and ends the run
// when the same refusal comes back after Coach drafted again (I3: a refused
// card is fixed, not repeated): the same reason code for the same tool, the
// first one the refusal names in quotes, or the same code alone when it names
// none. A refusal tells Coach exactly what to draft, so its return is a loop,
// either Coach not doing what it says or the check refusing what it asked
// for, and the run says which code and tool at once rather than spending the
// owner's turns on it (Eval 49720116756's Setup chat: money_cards twice, then
// money_rules twice, then no result after 14 owner messages).
func (t *test) noteRefusal(c draftChecked) error {
	t.draftRefusals = append(t.draftRefusals, c.Code)
	key := c.Code + " " + refusedTool(c.Answer)
	if t.refused == nil {
		t.refused = map[string]bool{}
	}
	if t.refused[key] {
		return fmt.Errorf("the same refusal came back after a redraft (I3): %s on %s, refused twice by tafs cloud's check (%s)", c.Code, cmp.Or(refusedTool(c.Answer), "no tool named"), checkRoute)
	}
	t.refused[key] = true
	return nil
}

// refusedTool is the first name a refusal's answer quotes, its tool, or "".
func refusedTool(answer string) string {
	if _, rest, ok := strings.Cut(answer, `"`); ok {
		if name, _, ok := strings.Cut(rest, `"`); ok && name != "" {
			return `"` + name + `"`
		}
	}
	return ""
}

// refusalsLine is the public log's line for the drafts tafs cloud's check
// refused this setup, with their reason codes in order (codes carry no data):
// a first draft refused and a second confirmed would otherwise read as one
// draft signed.
func refusalsLine(codes []string) string {
	line := fmt.Sprintf("setup drafts refused by tafs cloud's check: %d", len(codes))
	if len(codes) > 0 {
		line += " (" + strings.Join(codes, ", ") + ")"
	}
	return line
}

// resultsLast is the cards in the order they're answered: a result after the
// others, so an approval shown beside it is answered, and its draft
// confirmed, before the result is read.
func resultsLast(shown []component) []component {
	out := slices.Clone(shown)
	slices.SortStableFunc(out, func(a, b component) int {
		return cmp.Compare(boolInt(a.Type == "result"), boolInt(b.Type == "result"))
	})
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// unconfirmedAnswer is tafs cloud's answer to a result over a draft the owner
// never confirmed, in its words (kiff/tafs handler.ts cardNeverApproved).
func unconfirmedAnswer(c component) string {
	name := "the taf"
	if c.Taf != nil && strings.TrimSpace(c.Taf.Name) != "" {
		name = strings.TrimSpace(c.Taf.Name)
	}
	out, _ := json.Marshal(map[string]string{"failed": fmt.Sprintf("The Card for %s was never approved, so %s isn't set up yet: approve its Card to finish", name, name)})
	return fmt.Sprintf("[%s %s] %s", c.Type, c.ID, out)
}

// unconfirmedLine is the public log's line for the results answered back to
// Coach over a draft this setup never confirmed.
func unconfirmedLine(n int) string {
	return fmt.Sprintf("setup results answered back, their draft not confirmed: %d", n)
}

// noteRead prints in the transcript what a notice or a confirm card says, as
// the owner reads it: Coach's rules notice above its confirm is where a limit
// the owner never gave first shows (Eval 14's Refunds: the transcript had
// the owner's "agree" and nothing of what was agreed). Once per card, and
// again only when its words change. The transcript only: never the public
// log, since a notice can carry the owner's limits.
func (t *test) noteRead(c component) {
	if c.Type != "notice" && c.Type != "confirm" {
		return
	}
	said := readWords(c)
	rules := rulesData(c)
	if t.noticesRead == nil {
		t.noticesRead = map[string]string{}
	}
	// Unchanged, or no words at all (the map's zero value): nothing to print. Its rules count too: the
	// same words over other rules are another notice.
	if t.noticesRead[c.ID] == said+rules {
		return
	}
	t.noticesRead[c.ID] = said + rules
	t.logf("the owner reads the %s %s: %s", c.Type, c.ID, said)
	if rules != "" {
		// What the notice's rules hold, as data: what tafs cloud's checks and the Cards are held to, beside
		// the words the owner read, so a run whose two differ shows it.
		t.logf("  its rules, as data: %s", rules)
	}
}

// rulesData is a notice's rules as data on one line (each tool, its over and its
// limits), or "" when it has none.
func rulesData(c component) string {
	if len(c.Rules) == 0 {
		return ""
	}
	b, err := json.Marshal(c.Rules)
	if err != nil {
		return ""
	}
	return string(b)
}

// readWords is a card's title and text on one line, whole, as the owner reads
// them: a notice's last line may be the limit that matters.
func readWords(c component) string {
	title, text := flat(c.Title), flat(c.Text)
	switch {
	case title != "" && text != "":
		return title + ": " + text
	case title != "":
		return title
	}
	return text
}

// checkSplit asks tafs cloud's check about an approval card that carries no
// draft, as the owner's app reads the chat before drawing it: after
// other_app_first, the waiting app's approval shown without the waiting Card
// draft is refused (kiff/tafs approval.ts splitApproval), so its key is never
// approved apart from the Card (Eval 20b, intros run 1). It returns that
// refusal's answer for Coach, or "" when the card may be drawn. A tafs cloud
// that doesn't take a draftless check yet answers its own 400 for a missing
// draft (notTakenYet): the card is drawn as before, the log says so, and the
// closing lines count it. Any other refusal (a proof planque won't take, a
// grant that isn't the account's) fails the step: it's never read as "not
// taken yet".
func (t *test) checkSplit(ctx context.Context, grant string) (string, error) {
	proof, err := t.phone.GrantsProof(ctx)
	if err != nil {
		return "", err
	}
	cloud := &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: bearerAuth(t.cfg.session)}
	a, err := cloud.DoWith(ctx, http.MethodPost, "/v1/connect/grants/"+url.PathEscape(grant)+"/check",
		map[string]any{"draft": "", "can": appCan}, http.Header{"Planque-Device-Signature": {proof}})
	if err != nil {
		return "", fmt.Errorf("tafs cloud's check of a draftless approval: %w", err)
	}
	if notTakenYet(a.Status, a.Body) {
		t.splitUnchecked++
		t.logf("tafs cloud's check takes no draftless approval yet: the card is drawn as before")
		return "", nil
	}
	if err := a.Err(); err != nil {
		return "", fmt.Errorf("tafs cloud's check of a draftless approval: %w", err)
	}
	// Only a refusal tafs cloud hands Coach on the read counts; anything else
	// (no waiting draft for this app) draws the card, as before.
	outcome, _ := a.Body["outcome"].(string)
	answer, _ := a.Body["answer"].(string)
	onRead, _ := a.Body["checked_on_read"].(bool)
	redraft, _ := a.Body["redraft"].(bool)
	if outcome == "answered" && onRead && redraft && strings.HasPrefix(answer, "failed: ") {
		return answer, nil
	}
	return "", nil
}

// notTakenYet is tafs cloud's answer, before kiff/tafs#1187, to a check sent
// with no draft: its 400 asking for the Card draft. Only that one.
func notTakenYet(status int, body map[string]any) bool {
	msg, _ := body["error"].(string)
	if m, _ := body["message"].(string); m != "" {
		msg = m
	}
	return status == http.StatusBadRequest && strings.Contains(msg, "its Card draft")
}

// draftAgent is the agent KIFF holds draft for: the built set must be that agent's, on top and on every Card.
func (t *test) draftAgent(ctx context.Context, draft string) (string, error) {
	d, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/agent-drafts/"+url.PathEscape(draft), nil)
	if err != nil || d.Err() != nil {
		return "", fmt.Errorf("reading the draft's agent: %v %v", err, d.Err())
	}
	a, _ := d.Body["agent_id"].(string)
	if a == "" {
		return "", errors.New("the draft names no agent")
	}
	return a, nil
}
