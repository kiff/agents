package main

import (
	"context"
	"fmt"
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
//	        notice or confirm after it (afterOtherAppFirst).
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
				"Call the taf Introduction drafts.", replaySheet, root, root, replayMailbox, root, root)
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
