package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// -handover is a one-off on the test account: Coach improves one of its tafs
// through tafs cloud's improve route, as an app's "Improve in Coach" does, and
// nothing reads the chat. tafs cloud must make the version Coach's result
// hands over by itself: the person may have closed the app, or their computer
// may not draw the chat again. So the case reads only the taf's versions,
// which make nothing, until a new one is there or the wait is over.
//
// Past the wait it reads the chat once, to tell a result that waited (the
// hand-over never came: a failure) from a chat that ended without one (Coach
// asked instead: not this case's question). That read may itself hand the
// result over, which is the gap this case is about, so the versions are read
// once more and both counts are printed.
//
// The rest of the e2e makes a result's version itself (PutVersion) and answers
// the card in tafs cloud's name (answerResult), so it can't see this.
//
// It prints counts and seconds only, never the chat's words or an id. It needs
// E2E_KIFF_SESSION. Coach's run is paid, one improve chat.

// handoverWait is how long tafs cloud has to make the version, from the
// improve chat's start: Coach's turn and the hand-over together.
const handoverWait = 4 * time.Minute

// handoverEvery is how often the versions are read meanwhile.
const handoverEvery = 10 * time.Second

// handoverAsk is the improve chat's one message: a change Coach can make
// without asking anything, so the chat ends on a result.
func handoverAsk(at time.Time) string {
	return fmt.Sprintf("Change only its summary line to: \"Checked by the hand-over test at %s UTC.\" Change nothing else, and ask me nothing.", at.UTC().Format("15:04"))
}

// handoverVerdict is the case's answer from what it read: whether a version
// came within the wait with no read of the chat, and, past the wait, whether
// the chat held a result still waiting.
type handoverVerdict int

const (
	versionHandedOver  handoverVerdict = iota // tafs cloud made the version by itself
	resultWaitedOnRead                        // a result waited, and nothing made its version
	noResultShown                             // Coach showed no result: not this case's question
)

func verdictOf(before, during int, resultWaited bool) handoverVerdict {
	switch {
	case during > before:
		return versionHandedOver
	case resultWaited:
		return resultWaitedOnRead
	default:
		return noResultShown
	}
}

func (v handoverVerdict) String() string {
	switch v {
	case versionHandedOver:
		return "handed over: tafs cloud made the version with no read of the chat"
	case resultWaitedOnRead:
		return "FAILED: Coach's result waited, and no version came until the chat was read"
	default:
		return "inconclusive: Coach showed no result to hand over"
	}
}

func runHandover(ctx context.Context, apiBase, cloudBase string, cfg config, prefix string, out io.Writer) error {
	if cfg.session == "" {
		return errors.New("-handover: E2E_KIFF_SESSION is required")
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	me, err := testaccount.KIFFSession(apiBase, cfg.session, "", nil, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return errors.New("handover: KIFF didn't take the phone's session")
	}
	cloud := &client{Base: strings.TrimRight(cloudBase, "/"), HTTP: hc, Auth: bearerAuth(cfg.session)}
	coach, err := coachOf(ctx, cloud)
	if err != nil {
		return err
	}
	taf, err := oneTaf(ctx, cloud, prefix, coach)
	if errors.Is(err, errNoTaf) {
		// An account with only Coach gets the one fixture taf the check improves, made here once: later runs find it.
		// KIFF takes a write from the session only signed with its phone key, the same key the other modes sign with.
		if cfg.phone == "" {
			return errors.New("handover: this account has no taf besides Coach, and making its fixture needs E2E_PHONE_KEY")
		}
		k, kerr := fixtureSession(ctx, apiBase, cfg.session, cfg.phone, cfg.approvalKey, hc)
		if kerr != nil {
			return kerr
		}
		taf, err = makeFixture(ctx, k, cloud, out)
	}
	if err != nil {
		return err
	}
	before, err := versionCount(ctx, cloud, taf)
	if err != nil {
		return err
	}
	start := time.Now()
	a, err := cloud.Do(ctx, http.MethodPost, "/v1/tafs/"+url.PathEscape(taf)+"/improve", map[string]any{"text": handoverAsk(start)})
	if err != nil {
		return errors.New("handover: the improve chat: not answered")
	}
	if a.Err() != nil {
		return fmt.Errorf("handover: the improve chat: %d", a.Status)
	}
	session, _ := a.Body["session"].(string)
	if session == "" {
		return errors.New("handover: tafs cloud started no improve chat")
	}
	during := before
	for time.Since(start) < handoverWait && during == before {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(handoverEvery):
		}
		if n, err := versionCount(ctx, cloud, taf); err == nil {
			during = n
		}
	}
	took := time.Since(start).Round(time.Second)
	waited := false
	if during == before {
		if waited, err = resultWaits(ctx, cloud, coach, session); err != nil {
			return err
		}
	}
	after, _ := versionCount(ctx, cloud, taf)
	v := verdictOf(before, during, waited)
	fmt.Fprintf(out, "handover: %s (versions %d before, %d at %s with no read, %d after a read)\n", v, before, during, took, after)
	if v == resultWaitedOnRead {
		return errors.New("handover: Coach's result waited on a read of the chat")
	}
	return nil
}

// oneTaf is the account's one taf whose id starts with prefix, never Coach;
// with "any", its first taf that isn't Coach (the workflow takes no input, so
// its public log never names one).
func oneTaf(ctx context.Context, cloud *client, prefix, coach string) (string, error) {
	if prefix != "any" && len(prefix) < 8 {
		return "", errors.New("-handover: give at least 8 characters of the taf's id, or any")
	}
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs", nil)
	if err != nil || a.Err() != nil {
		return "", errors.New("handover: the tafs: not read")
	}
	var list struct {
		Tafs []struct {
			ID string `json:"id"`
		} `json:"tafs"`
	}
	if json.Unmarshal([]byte(a.Raw), &list) != nil {
		return "", errors.New("handover: the tafs: not the list's shape")
	}
	var found []string
	for _, t := range list.Tafs {
		if t.ID == "" || t.ID == coach {
			continue
		}
		if prefix == "any" {
			return t.ID, nil
		}
		if strings.HasPrefix(t.ID, prefix) {
			found = append(found, t.ID)
		}
	}
	if prefix == "any" {
		return "", errNoTaf
	}
	if len(found) != 1 {
		return "", fmt.Errorf("handover: %d tafs start with that id, want one", len(found))
	}
	return found[0], nil
}

// versionCount reads the taf's versions, as the Versions screen does; the read
// makes none.
func versionCount(ctx context.Context, cloud *client, taf string) (int, error) {
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs/"+url.PathEscape(taf)+"/versions", nil)
	if err != nil || a.Err() != nil {
		return 0, errors.New("handover: the versions: not read")
	}
	var v struct {
		Versions []json.RawMessage `json:"versions"`
	}
	if json.Unmarshal([]byte(a.Raw), &v) != nil {
		return 0, errors.New("handover: the versions: not the list's shape")
	}
	return len(v.Versions), nil
}

// resultWaits reads Coach's chat once: whether a result card in it has no
// answer yet.
func resultWaits(ctx context.Context, cloud *client, coach, session string) (bool, error) {
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs/"+url.PathEscape(coach)+"/conversation/"+url.PathEscape(session), nil)
	if err != nil || a.Err() != nil {
		return false, errors.New("handover: Coach's chat: not read")
	}
	return resultWaitsIn([]byte(a.Raw))
}

func resultWaitsIn(raw []byte) (bool, error) {
	var th struct {
		Components []struct {
			Component struct {
				Type string `json:"type"`
			} `json:"component"`
			Answer json.RawMessage `json:"answer"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &th); err != nil {
		return false, errors.New("handover: Coach's chat: not the thread's shape")
	}
	for _, c := range th.Components {
		if c.Component.Type == "result" && (len(c.Answer) == 0 || string(c.Answer) == "null") {
			return true, nil
		}
	}
	return false, nil
}

// errNoTaf is an account with no taf besides Coach: -handover any makes its
// fixture (makeFixture).
var errNoTaf = errors.New("handover: this account has no taf besides Coach")

// fixtureName names the one taf -handover makes on an account that has none to
// improve. It has no tools, no door and no schedule, and never runs on its own.
const fixtureName = "Hand-over fixture"

// kiffDoer is the part of KIFF's session makeFixture uses.
type kiffDoer interface {
	Do(ctx context.Context, method, path string, body any) (testaccount.Answer, error)
}

// makeFixture makes the test account's fixture taf with the session alone, with no
// device and no approval key. KIFF confirms a draft with no tools on submit (a taf
// with nothing to open widens nothing, so there's nothing to sign), and tafs cloud
// makes a taf from that confirmed draft (POST /v1/tafs with draft_id and
// claim_secret, unscheduled). It answers the new taf's id.
func makeFixture(ctx context.Context, k kiffDoer, cloud *client, out io.Writer) (string, error) {
	d, err := k.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", map[string]any{"agent_id": "handover-fixture", "label": fixtureName, "cards": []any{}, "no_tools": true})
	if err != nil {
		return "", fmt.Errorf("handover: the fixture's draft at KIFF: not sent: %v", err)
	}
	if d.Err() != nil {
		return "", fmt.Errorf("handover: the fixture's draft at KIFF: %v", d.Err())
	}
	id, _ := d.Body["id"].(string)
	secret, _ := d.Body["claim_secret"].(string)
	if st, _ := d.Body["status"].(string); st != "confirmed" || id == "" || secret == "" {
		return "", fmt.Errorf("handover: the fixture's draft is %q, not confirmed on submit", st)
	}
	t, err := cloud.Do(ctx, http.MethodPost, "/v1/tafs", map[string]any{"name": fixtureName, "draft_id": id, "claim_secret": secret,
		"kickoff": "Say hello in one line. This taf exists only for the hand-over check.", "unscheduled": true})
	if err != nil {
		return "", fmt.Errorf("handover: the fixture taf at tafs cloud: not sent: %v", err)
	}
	if t.Err() != nil {
		return "", fmt.Errorf("handover: the fixture taf at tafs cloud: %v", t.Err())
	}
	var made struct {
		Taf struct {
			ID string `json:"id"`
		} `json:"taf"`
	}
	if json.Unmarshal([]byte(t.Raw), &made) != nil || made.Taf.ID == "" {
		return "", errors.New("handover: tafs cloud answered no fixture taf")
	}
	fmt.Fprintf(out, "handover: the account had no taf besides Coach; made %q for the check\n", fixtureName)
	return made.Taf.ID, nil
}

// fixtureSession is the session's KIFF client for the fixture's draft: KIFF's
// signed message names the account (kiff.request.v1, then the tenant), so the
// tenant is read from GET /v1/me first, as -archive does; and a session held to
// an approval key has KIFF take a draft only signed by that key
// (critical_key_required), so it signs as -card-class does: KIFFPhone with
// E2E_APPROVAL_KEY, after ApprovalStanding stops a key session without it before
// anything is sent.
func fixtureSession(ctx context.Context, apiBase, session, phone, approvalKey string, hc *http.Client) (*testaccount.Client, error) {
	pk, err := testaccount.ParsePhone(phone)
	if err != nil {
		return nil, err
	}
	me, err := testaccount.KIFFSession(apiBase, session, "", pk, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return nil, fmt.Errorf("handover: KIFF didn't take the phone's session: %v %v", err, me.Err())
	}
	tenant, _ := me.Body["tenant_id"].(string)
	if tenant == "" {
		return nil, errors.New("handover: KIFF's session names no account")
	}
	approval, err := testaccount.ParseApprovalKey(approvalKey, pk)
	if err != nil {
		return nil, err
	}
	if err := testaccount.ApprovalStanding(me, approval); err != nil {
		return nil, fmt.Errorf("handover: %w", err)
	}
	return testaccount.KIFFPhone(apiBase, session, tenant, pk, approval, hc), nil
}
