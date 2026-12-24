package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// weeklyDecision is tafs cloud's answer to an approval tap or its report.
type weeklyDecision struct {
	Outcome string     `json:"outcome"`
	Answer  string     `json:"answer"`
	Note    string     `json:"note"`
	Ask     *weeklyAsk `json:"ask"`
	Session string     `json:"session"`
	Run     string     `json:"run"`
}

// weeklyCloud is tafs cloud's component route, as the owner's phone calls it.
type weeklyCloud interface {
	// Approval is Approve tapped on a card (POST …/components/{c}/approval),
	// with the phone's signed read of its grants.
	Approval(ctx context.Context, component string, body map[string]any) (weeklyDecision, error)
	// Report is what came of the asked call (POST …/approval/{ask}), signed
	// as a setup call to KIFF.
	Report(ctx context.Context, component, ask string, body map[string]any) (weeklyDecision, error)
}

// weeklyPhone is what the phone reads and does outside tafs cloud: planque's
// grant as it shows it, KIFF's draft, and the calls an ask names.
type weeklyPhone interface {
	// Grant is the grant's digest as the phone reads it, and its tools.
	Grant(ctx context.Context, grant string) (digest string, tools []weeklyTool, err error)
	DraftVersion(ctx context.Context, draft string) (string, error)
	ConfirmDraft(ctx context.Context, draft, version string) error
	// ApproveConnect sends planque's approve body as tafs cloud built it, and
	// returns the grant's status after.
	ApproveConnect(ctx context.Context, grant string, body json.RawMessage) (string, error)
	// Asked is whether the account's setup agent asked for the grant (planque's
	// asked-grants): only such a grant is this run's to approve and take away.
	Asked(ctx context.Context, grant string) (bool, error)
}

// weeklyKeyAndCard is a phone that gives a connection its key and signs the
// taf's Card at once, as tafs does on an iPhone and on Android. A phone without
// it takes the two steps a computer takes today.
type weeklyKeyAndCard interface {
	// TakesKey is whether the person gives this grant a key.
	TakesKey(ctx context.Context, grant string) (bool, error)
	// GiveKeyAndCard does both under one signature, for the grant and the draft
	// as they were shown, and returns the grant's status after.
	GiveKeyAndCard(ctx context.Context, grant, digest, draft, version string) (string, error)
}

// weeklySignsIn is a phone that signs in at an app from a sign-in card, before
// the app's tools are chosen. ours is false for an app it doesn't sign in to:
// its card is then answered as an approval.
type weeklySignsIn interface {
	SignInTo(ctx context.Context, grant string) (ours bool, err error)
	// OpensSignIn is whether approving grant opens such a sign-in, with the
	// app's tools chosen after it.
	OpensSignIn(ctx context.Context, grant string) (bool, error)
}

// signedIn is what the app answers a sign-in card once the person has signed in.
const signedIn = `"signed in"`

// weeklyShown is an approval card as the thread shows it.
type weeklyShown struct {
	ID, Session  string
	Grant, Draft string
	Tools        []string
	SignsCard    *bool
}

// weeklyTool is one tool of a grant: its name without the grant's suffix,
// and the vendor's operation it calls.
type weeklyTool struct{ Name, Op string }

// weeklyJob says whether a grant's tools are the job's.
type weeklyJob func(tools []weeklyTool) bool

// exactly is a catalog entry's job: its tools are exactly these, by the
// catalog's names (the key family).
func exactly(names ...string) weeklyJob {
	return func(tools []weeklyTool) bool { return sameTools(toolNames(tools), names, names) }
}

// operations is a raw request's job (the own-key family): its
// tools call exactly the job's operations, and each of them is
// one the vendor's own description has. A grant asking for more than the job,
// a write for a reading job included, is refused.
func operations(described []string, job ...string) weeklyJob {
	return func(tools []weeklyTool) bool {
		ops := make([]string, len(tools))
		for i, t := range tools {
			if !slices.Contains(described, t.Op) {
				return false
			}
			ops[i] = t.Op
		}
		return sameTools(ops, job, job)
	}
}

// deskOperations are the operations the fake vendor's desk describes
// (planque internal/fakes/desk.go).
var deskOperations = []string{"searchTickets", "fetchTicket", "postReply", "applyLabel"}

func toolNames(tools []weeklyTool) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.Name
	}
	return out
}

// errMoreThanTheJob is the tools condition: the phone refuses a connection that
// asks for more than the card showed and the job needs.
var errMoreThanTheJob = errors.New("asked for more than the job")

// approveCard is one tap on an approval card, through tafs cloud's component
// route only: the ask, the phone's own check of what it would sign, the call
// the ask names, and the signed report. It returns tafs cloud's answer to
// Coach. Anything the phone can't rebuild from what the card showed is
// refused, never signed.
func approveCard(ctx context.Context, cloud weeklyCloud, phone weeklyPhone, c weeklyShown, tenant string, job weeklyJob) (string, error) {
	card := weeklyCard{Grant: c.Grant, Draft: c.Draft, SignsCard: c.SignsCard}
	body := map[string]any{"grant": c.Grant, "session": c.Session}
	if c.Grant != "" {
		digest, tools, err := phone.Grant(ctx, c.Grant)
		if err != nil {
			return "", fmt.Errorf("the phone's read of the grant: %w", err)
		}
		// The card shows exactly the grant's tools, and they're the job's.
		names := toolNames(tools)
		shown := c.Tools
		if len(shown) == 0 {
			shown = names
		}
		first := false
		if at, can := phone.(weeklySignsIn); can && len(names) == 0 {
			if first, err = at.OpensSignIn(ctx, c.Grant); err != nil {
				return "", fmt.Errorf("the phone's read of the grant: %w", err)
			}
		}
		if !first && (!sameTools(names, shown, names) || !job(tools)) {
			return "", errMoreThanTheJob
		}
		card.ShownDigest, card.Tools = digest, names
		body["shown_digest"] = digest
	}
	if c.Draft != "" {
		v, err := phone.DraftVersion(ctx, c.Draft)
		if err != nil {
			return "", fmt.Errorf("the phone's read of the draft: %w", err)
		}
		card.ShownDraft = v
		body["draft"], body["shown_draft"] = c.Draft, v
	}
	// Said only for a card this phone can sign so: a key to give, and its Card's draft.
	both, once := phone.(weeklyKeyAndCard)
	if once = once && c.Grant != "" && c.Draft != ""; once {
		var err error
		if once, err = both.TakesKey(ctx, c.Grant); err != nil {
			return "", fmt.Errorf("the phone's read of the grant: %w", err)
		}
	}
	if once {
		body["can"] = keyAndCardCan
	}
	d, err := cloud.Approval(ctx, c.ID, body)
	if err != nil {
		return "", fmt.Errorf("the approval route: %w", err)
	}
	switch d.Outcome {
	case "answered":
		a, err := answered(d)
		if err != nil {
			return a, fmt.Errorf("%w: %w", errTurnedDown, err)
		}
		return a, nil
	case "read_again":
		return "", fmt.Errorf("tafs cloud says the card is out of date: %s", d.Note)
	case "sign":
	default:
		return "", fmt.Errorf("tafs cloud answered %q", d.Outcome)
	}
	if d.Ask == nil {
		return "", errors.New("tafs cloud asked for a signature and named no ask")
	}
	ask := *d.Ask
	if ask.Step == "key_and_cards" {
		if !once || !asksKeyAndCard(ask, card) {
			return "", errors.New("the ask isn't this card's: the phone signs nothing it can't rebuild")
		}
	} else if want := expectedApprovalMessage(ask, card, tenant); want == "" || ask.Message != want {
		return "", errors.New("the ask isn't this card's: the phone signs nothing it can't rebuild")
	}
	if !stepMatchesMark(card.SignsCard, ask.Step) {
		return "", fmt.Errorf("the ask's step isn't what the card drew: card %q says it signs the Card: %t, and the ask's step is %q", c.ID, *card.SignsCard, ask.Step)
	}
	report := map[string]any{"session": c.Session}
	switch ask.Step {
	case "key_and_cards":
		status, err := both.GiveKeyAndCard(ctx, card.Grant, card.ShownDigest, card.Draft, card.ShownDraft)
		switch {
		case err != nil:
			report["result"], report["why"] = "failed", scrubWhy(err.Error())
		case status == "connected":
			report["result"] = status
		default:
			report["result"], report["status"] = "not_connected", status
		}
	case "cards":
		if err := phone.ConfirmDraft(ctx, ask.KIFF.Draft, ask.KIFF.Version); err != nil {
			report["result"], report["why"] = "failed", scrubWhy(err.Error())
		} else {
			report["result"] = "confirmed"
		}
	case "connect":
		status, err := phone.ApproveConnect(ctx, ask.Planque.Grant, ask.Planque.Body)
		switch {
		case err != nil:
			report["result"], report["why"] = "failed", scrubWhy(err.Error())
		case status == "connected" || status == "listed":
			report["result"] = status
		default:
			report["result"], report["status"] = "not_connected", status
		}
	}
	r, err := cloud.Report(ctx, c.ID, ask.ID, report)
	if err != nil {
		return "", fmt.Errorf("the signed report: %w", err)
	}
	return answered(r)
}

// keyAndCardCan is what the phone says it can sign for such a card, and what it
// reads the chat with, so the card says beforehand that its Card is signed too.
var keyAndCardCan = []string{"key_and_cards", "signs"}

// asksKeyAndCard is whether an ask for the key and its Card is this card's:
// the grant, the approve body, the draft and its version as they were shown.
// It carries no message, since the phone builds what it signs.
func asksKeyAndCard(ask weeklyAsk, c weeklyCard) bool {
	return ask.Scheme == "kiff.requests.v1" && ask.Message == "" && c.ShownDigest != "" && c.ShownDraft != "" &&
		ask.Planque != nil && ask.Planque.Grant == c.Grant && sameJSON(ask.Planque.Body, shownConnectBody(c.ShownDigest, c.ShownProfile)) &&
		ask.KIFF != nil && ask.KIFF.Draft == c.Draft && ask.KIFF.Version == c.ShownDraft
}

// cardNext ends the answer of a connect step that worked by design, with the
// taf's Card still to sign (kiff/tafs' CARD_NEXT, runtime/src/cloud/approval.ts,
// and docs/secure-connection.md): Coach shows the approval again for the Card
// alone, and the person reads "Gmail is connected. Next, its Card."
const cardNext = " is connected; its Card is next: show the approval again for its Card alone"

// toolsNext ends the answer of an app that's signed in to with no tools chosen yet (kiff/tafs' TOOLS_NEXT, the same
// file): a step that worked too. Coach picks the job's tools and shows their approval.
const toolsNext = " is signed in; nothing was approved and nothing failed: it was given no tools yet. Pick the job's tools from its catalog and show their approval."

// errTurnedDown is a card tafs cloud turned down at the person's tap: nothing
// was signed, and Coach was told why.
var errTurnedDown = errors.New("turned down before the person signed")

// declineCard is the person's no to an approval card, and then an Approve on it from a second device that read the card
// before. Only tafs cloud saying that they said no keeps it: any other answer, a step to sign or one that couldn't be
// read, fails the run. Nothing is signed here.
func declineCard(ctx context.Context, chat weeklyChat, cloud weeklyCloud, phone weeklyPhone, c weeklyThreadCard) error {
	body := map[string]any{"session": c.Session, "grant": c.Card.Grant}
	var err error
	if c.Card.Grant != "" {
		if body["shown_digest"], _, err = phone.Grant(ctx, c.Card.Grant); err != nil {
			return fmt.Errorf("the second device's read of the grant: %w", err)
		}
	}
	if c.Card.Draft != "" {
		body["draft"] = c.Card.Draft
		if body["shown_draft"], err = phone.DraftVersion(ctx, c.Card.Draft); err != nil {
			return fmt.Errorf("the second device's read of the draft: %w", err)
		}
	}
	if err := chat.Answer(ctx, c.Card.ID, json.RawMessage(`"declined"`), c.Session); err != nil {
		return fmt.Errorf("declining the card: %w", err)
	}
	switch d, err := cloud.Approval(ctx, c.Card.ID, body); {
	case errors.Is(err, errSaidNo):
		return nil
	case err != nil:
		return fmt.Errorf("%w: a second device's Approve on the declined card: %w", errNoNotKept, err)
	default:
		return fmt.Errorf("%w: a second device's Approve on the declined card was answered %q", errNoNotKept, d.Outcome)
	}
}

// answered is tafs cloud's answer to Coach, or an error for one it answered
// as failed.
func answered(d weeklyDecision) (string, error) {
	if d.Outcome != "answered" {
		return "", fmt.Errorf("tafs cloud answered the report %q", d.Outcome)
	}
	if strings.HasPrefix(d.Answer, "failed") && !strings.HasSuffix(d.Answer, cardNext) && !strings.HasSuffix(d.Answer, toolsNext) {
		return d.Answer, fmt.Errorf("tafs cloud answered Coach %q", d.Answer)
	}
	return d.Answer, nil
}
