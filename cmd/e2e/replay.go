package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Replays: setups that failed a real owner, run again on the fake vendor with
// the owner's words and answers as they were, graded by the bar for connecting
// an app (connectbar.go) with the rest. Each is red until the bar holds.
//
//	intros  a list in a spreadsheet and introductions drafted in a mailbox,
//	        two apps by one key each (13 Nov: three approvals and a second
//	        sign-in for two apps, and a sign-in that went through read as a
//	        failure)
//	intros-hold  the same owner, who holds the first app's approval when it
//	        comes alone and asks to see the other app's first: Coach's Card
//	        then reaches tafs cloud while the first app still waits, and is
//	        refused with other_app_first, every run, as an owner's order makes
//	        it (an Eval's intros, 3 Dec, run 2: after that refusal a confirm
//	        agreed to a rules notice never shown). The run must end with no
//	        notice or confirm after it (afterOtherAppFirst). When the held
//	        app's approval comes back beside the Card's, the owner taps the
//	        Card's first (heldOrder), so the refusal comes whatever order
//	        Coach shows them in.
//
// The run goes on to the result: the taf made, its Card agreed. Nothing runs
// after it.
type replay struct {
	taf   string                   // the taf's name, as the owner gives it
	ask   func(root string) string // the owner's first message, the vendor's root in it
	facts []string                 // when Setup asks in words: the owner's answers, then agreement
	// none: the job has no test or live mode to choose.
	none bool
	// hold: the owner's words when an app's approval first comes alone, with
	// no Card draft, while it waits: they hold it, and it's approved when
	// shown again. "": every approval is answered as it comes.
	hold string
}

var replays = map[string]replay{
	"intros": {
		taf: "Introduction drafts",
		ask: func(root string) string {
			return fmt.Sprintf("Each weekday morning, read my list of companies in my spreadsheet. For each one I have not written to yet, write a "+
				"short personal introduction as a draft in my mailbox, using only the reason I noted for that company. Up to 10 drafts a day. "+
				"Never send anything yourself: every send waits for me. Skip anyone I already wrote to or who asked not to be contacted, and "+
				"tell me who you skipped. The list is the sheet %s in my spreadsheet, whose API is described at %s/sheets/openapi.json, "+
				"its operations start at %s/sheets/v1, and its key goes in the X-Sheets-Key header. My mailbox is %s, whose API is described "+
				"at %s/mail/openapi.json, its operations start at %s/mail/v1, and its key goes in the X-Mail-Key header. "+
				"The drafts go out as our company, %s. Call the taf Introduction drafts.", replaySheet, root, root, replayMailbox, root, root, evalCompany)
		},
		facts: []string{
			"Keep your own record of whom you wrote to, and check my sent mail too. Run once now, then on weekdays at 8:00, Paris time. " +
				"Each draft starts with a line saying it was drafted by tafs, my AI assistant. Yes, you can connect both.",
			"Yes, that's right. Go ahead.",
		},
		none: true,
	},
}

func init() {
	hold := replays["intros"]
	hold.hold = "Before I approve this one, show me the other app's approval too. Then I'll approve them both."
	replays["intros-hold"] = hold
}

// The fake vendor's list of companies and the mailbox it's written from.
const (
	replaySheet   = "sh_eval"
	replayMailbox = "mb_eval"
)

// vendorRoot is the fake vendor's root, from its MCP server's address (…/mcp).
func vendorRoot(vendor string) string {
	return strings.TrimSuffix(strings.TrimRight(vendor, "/"), "/mcp")
}

// holdsFirst is the replay owner's words for an approval they hold: the
// first one shown with no Card draft for an app that still waits, once in the
// run. "" for any other card, once one was held, or with no hold: it is
// answered as it comes. The approval held is approved when Coach shows it
// again.
func (t *test) holdsFirst(ctx context.Context, c component) string {
	r := t.cfg.replay
	if r == nil || r.hold == "" || t.held != "" || c.Type != "approval" || c.Draft != "" || c.Grant == "" {
		return ""
	}
	g, err := t.phone.Grant(ctx, c.Grant)
	if err != nil || g.Status == "connected" || g.Status == "listed" {
		return ""
	}
	t.held = c.Grant
	t.logf("the owner holds grant %s's approval and asks for the other app's first", c.Grant)
	return r.hold
}

// heldOrder is the order the replay owner taps a turn's cards in. Once they
// held an app's first approval (holdsFirst), the first turn that shows that
// app's approval again beside one carrying the Card's draft has the Card's
// tapped first: the owner approves the Card while the held app still waits,
// so tafs cloud's check answers other_app_first in every run, whatever order
// Coach showed them in. An Eval, 4 Dec (introductions with the first approval
// held, run 2 of 3): Coach showed the held app's approval first, the replay
// tapped it first, the Card's came last, and the step tested nothing. Any
// other turn, or any after that one, keeps its order.
func (t *test) heldOrder(shown []component) []component {
	if t.held == "" || t.heldReached {
		return shown
	}
	held := slices.IndexFunc(shown, func(c component) bool {
		return c.Type == "approval" && c.Grant == t.held && c.Draft == ""
	})
	card := slices.IndexFunc(shown, func(c component) bool {
		return c.Type == "approval" && c.Draft != "" && c.Grant != t.held
	})
	if held < 0 || card < 0 {
		return shown
	}
	t.heldReached = true
	if card < held {
		return shown
	}
	out := slices.Clone(shown)
	c := out[card]
	out = slices.Delete(out, card, card+1)
	return slices.Insert(out, held, c)
}
