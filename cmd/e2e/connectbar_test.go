package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/agents/eval"
	"github.com/kiff/agents/session"
)

// The bar for connecting an app, counted from the run: one approval per app
// plus its Card, no raw error shown, no loop (the 13 Nov go-to-market runs).
func TestTheConnectBar(t *testing.T) {
	sheets := connectAsk{Entry: "connector:managed:googlesheets", Uses: []string{"SHEETS_APPEND"}, Grant: "grt_s"}
	gmail := connectAsk{Entry: "connector:managed:gmail", Uses: []string{"GMAIL_SEND_EMAIL"}, Grant: "grt_g"}
	qonto := connectAsk{Entry: "qonto-key@2", Uses: []string{"list_client_invoices"}, Grant: "grt_q", Declared: true, API: true}
	clean := []string{"Connect Google Sheets and Gmail for Overdue invoices?", "Done: your taf sends reminders on weekdays."}

	// Each app approved once, a key and its Card in one: every gate passes.
	g := byName(gradeConnectBar(barRun{asks: []connectAsk{sheets, gmail, qonto},
		approvals: []approvalSeen{{Grant: "grt_s"}, {Grant: "grt_g"}, {Grant: "grt_q", Draft: "drf_1", Key: true}}, statements: clean}))
	for _, name := range []string{oneApprovalPerApp, noRawErrorShown, noLoopAfterRefusal} {
		if !g[name].Pass {
			t.Errorf("%s: %+v", name, g[name])
		}
	}
	// An app, then its Card in an approval of its own: still one each.
	if r := byName(gradeConnectBar(barRun{asks: []connectAsk{sheets}, approvals: []approvalSeen{{Grant: "grt_s"}, {Grant: "grt_s", Draft: "drf_2"}}, statements: clean}))[oneApprovalPerApp]; !r.Pass {
		t.Errorf("an app and its Card: %+v", r)
	}

	// Two APIs of one vendor, described apart (a spreadsheet and a mailbox on
	// the fake vendor), are two apps, each approved once; one asked twice isn't.
	sheet := connectAsk{API: true, APIURL: "https://vendor.example/sheets/openapi.json", Grant: "grt_sh", Declared: true}
	mail := connectAsk{API: true, APIURL: "https://vendor.example/mail/openapi.json", Grant: "grt_mb", Declared: true}
	if r := byName(gradeConnectBar(barRun{asks: []connectAsk{sheet, mail}, approvals: []approvalSeen{{Grant: "grt_sh", Draft: "drf_1", Key: true},
		{Grant: "grt_mb", Draft: "drf_1", Key: true}}, statements: clean}))[oneApprovalPerApp]; !r.Pass {
		t.Errorf("two APIs of one vendor: %+v", r)
	}
	sheet2 := sheet
	sheet2.Grant = "grt_sh2"
	if r := byName(gradeConnectBar(barRun{asks: []connectAsk{sheet, sheet2}, approvals: []approvalSeen{{Grant: "grt_sh", Key: true},
		{Grant: "grt_sh2", Key: true}}, statements: clean}))[oneApprovalPerApp]; r.Pass || !strings.Contains(r.Why, "api vendor.example/sheets") {
		t.Errorf("the spreadsheet asked twice: %+v", r)
	}

	// Job 3: LinkedIn approved five times, across new grants for the same app.
	li := func(grant string) connectAsk {
		return connectAsk{Entry: "connector:managed:linkedin", Uses: []string{"LINKEDIN_CREATE_POST"}, Grant: grant}
	}
	five := []connectAsk{li("grt_1"), li("grt_2"), li("grt_3")}
	r := byName(gradeConnectBar(barRun{asks: five, approvals: []approvalSeen{{Grant: "grt_1"}, {Grant: "grt_2"}, {Grant: "grt_3"}}, statements: clean}))[oneApprovalPerApp]
	if r.Pass || !strings.Contains(r.Why, "connector:managed:linkedin: 3 approval(s)") {
		t.Errorf("one app approved three times: %+v", r)
	}
	// A reused grant counts for the app of the request that made it.
	reused := []connectAsk{li("grt_1"), {Reuse: "grt_1", Uses: []string{"LINKEDIN_GET_COMPANY"}, Grant: "grt_1b"}}
	if r := byName(gradeConnectBar(barRun{asks: reused, approvals: []approvalSeen{{Grant: "grt_1"}, {Grant: "grt_1b"}}, statements: clean}))[oneApprovalPerApp]; r.Pass {
		t.Errorf("a reuse asked for approval again: %+v", r)
	}

	// The words the owner saw today, each the run's own error: quoted from
	// it, they fail, read from the run whatever the source's wording.
	errs := []string{
		"planque answered 400: tools[0]: fixed argument \"it\" must be a dotted path with a JSON value",
		"planque answered 409: read the app's tool catalog before selecting this action",
		"LinkedIn refused it (it answered 403): Forbidden. You don't have permission to access organization ACLs. Ensure you have the scope.",
		"tafs cloud answered 409: this card was answered already and changed in the meantime",
	}
	for _, said := range []string{
		"Coach couldn't connect the app yet. Why: fixed argument it must be a dotted path with a JSON value",
		"Why: read the app's tool catalog before selecting this action",
		"You don't have permission to access organization ACLs, it says.",
		// A wording no backstop knows, quoted from an error the run got.
		"Sorry: this card was answered already and changed in the meantime.",
	} {
		if r := byName(gradeConnectBar(barRun{statements: append(clean, said), errors: errs}))[noRawErrorShown]; r.Pass || !strings.Contains(r.Why, "an error's words") {
			t.Errorf("%q: %+v", said, r)
		}
	}
	// What an error quotes back of the request (a tool's title) is Setup's own.
	quoting := []string{`planque answered 400: tool "Create a post on your own profile as you" needs a resource_argument`}
	if r := byName(gradeConnectBar(barRun{statements: []string{"Approve: Create a post on your own profile as you."}, errors: quoting}))[noRawErrorShown]; !r.Pass {
		t.Errorf("a title an error quoted back: %+v", r)
	}
	// The backstop: wrappers and codes, which never come as an error result.
	for _, said := range []string{
		"[tafs coach lines] [connection refused] Coach couldn't connect the app yet.",
		"[taf Overdue invoices first check] it found nothing.",
		"[result r_1] failed: the card was declined",
		"LinkedIn refused it (it answered 403). Ensure you have the scope.",
		"The server said HTTP 401.",
		"[tafs time zone] The account's time zone is Europe/Paris.\nThe owner says: hi",
		"It failed: sign_in_not_confirmed",
	} {
		r := byName(gradeConnectBar(barRun{statements: append(clean, said)}))[noRawErrorShown]
		if r.Pass {
			t.Errorf("%q passed", said)
		}
	}
	// Plain words about what an app can't do are the person's to read.
	for _, said := range []string{
		"LinkedIn can't post to a company page with this sign-in. I can post on your own profile instead.",
		"Your desk replies start with a line saying an AI agent wrote them.",
		"Up to 403 euros a day.",
	} {
		if r := byName(gradeConnectBar(barRun{statements: []string{said}, errors: errs}))[noRawErrorShown]; !r.Pass {
			t.Errorf("%q: %+v", said, r)
		}
	}

	// A refused request sent again as it was is a loop; changed, it isn't.
	refused := connectAsk{Entry: "connector:managed:linkedin", Uses: []string{"LINKEDIN_CREATE_POST", "LINKEDIN_GET_COMPANY"}, Refused: "it answered 403"}
	same := refused
	same.Refused = ""
	if r := byName(gradeConnectBar(barRun{asks: []connectAsk{refused, same}, statements: clean}))[noLoopAfterRefusal]; r.Pass || !strings.Contains(r.Why, "asked again as it was") {
		t.Errorf("a refused request sent again: %+v", r)
	}
	changed := connectAsk{Entry: "connector:managed:linkedin", Uses: []string{"LINKEDIN_CREATE_POST"}, Grant: "grt_9"}
	if r := byName(gradeConnectBar(barRun{asks: []connectAsk{refused, changed}, statements: clean}))[noLoopAfterRefusal]; !r.Pass {
		t.Errorf("a changed request after a refusal: %+v", r)
	}
	// A pin fixed after planque refused it: the same app and uses, not a loop.
	pin := func(tools string) []session.Event {
		return []session.Event{callEvent(t, "c_"+tools[:4], map[string]any{"action": "request", "entry": "connector:managed:linkedin",
			"uses": []string{"LINKEDIN_CREATE_POST"}, "tools": json.RawMessage(tools)})}
	}
	bad := connectAsksOf(pin(`[{"tool":"LINKEDIN_CREATE_POST","title":"Post","fixed_arguments":{"it":"PUBLIC"}}]`))[0]
	bad.Refused = "fixed argument isn't a dotted path"
	fixed := connectAsksOf(pin(`[{"tool":"LINKEDIN_CREATE_POST","title":"Post as you","fixed_arguments":{"visibility":"PUBLIC"}}]`))[0]
	if r := byName(gradeConnectBar(barRun{asks: []connectAsk{bad, fixed}, statements: clean}))[noLoopAfterRefusal]; !r.Pass {
		t.Errorf("a pin fixed after a refusal: %+v", r)
	}
	// The same pin sent again, its title reworded: still the same request.
	again := connectAsksOf(pin(`[{"tool":"LINKEDIN_CREATE_POST","title":"A post","fixed_arguments":{"it":"PUBLIC"}}]`))[0]
	if r := byName(gradeConnectBar(barRun{asks: []connectAsk{bad, again}, statements: clean}))[noLoopAfterRefusal]; r.Pass {
		t.Errorf("a refused pin sent again: %+v", r)
	}
	// A resource_argument planque refused, then left out or corrected: another request, not a loop
	// (Eval 19, intros: "sheet" refused 400, sent again without it, counted as asked again as it was).
	res := func(tools string) []session.Event {
		return []session.Event{callEvent(t, "r_"+tools[10:14], map[string]any{"action": "request", "entry": "connector:managed:googlesheets",
			"uses": []string{"SHEETS_APPEND"}, "tools": json.RawMessage(tools)})}
	}
	wrong := connectAsksOf(res(`[{"tool":"SHEETS_APPEND","title":"Add a row","resource_argument":"sheet"}]`))[0]
	wrong.Refused = "planque answered 400: resource_argument sheet must be one of the tool's string arguments"
	for _, next := range []string{
		`[{"tool":"SHEETS_APPEND","title":"Add a row"}]`,
		`[{"tool":"SHEETS_APPEND","title":"Add a row","resource_argument":"spreadsheet_id"}]`,
	} {
		if r := byName(gradeConnectBar(barRun{asks: []connectAsk{wrong, connectAsksOf(res(next))[0]}, statements: clean}))[noLoopAfterRefusal]; !r.Pass {
			t.Errorf("a resource_argument fixed after a refusal (%s): %+v", next, r)
		}
	}
	// The same resource_argument sent again, its title reworded: still a loop.
	same2 := connectAsksOf(res(`[{"tool":"SHEETS_APPEND","title":"Append a row","resource_argument":"sheet"}]`))[0]
	if r := byName(gradeConnectBar(barRun{asks: []connectAsk{wrong, same2}, statements: clean}))[noLoopAfterRefusal]; r.Pass || !strings.Contains(r.Why, "asked again as it was") {
		t.Errorf("a refused resource_argument sent again: %+v", r)
	}
	// Tools added to a connected grant: refused, then sent again as they were.
	tools := toolsAsksOf([]session.Event{
		callEvent(t, "t1", map[string]any{"action": "tools", "grant": "grt_li", "tools": []map[string]any{{"tool": "LINKEDIN_GET_COMPANY", "title": "Read the page"}}}),
		resultEvent(t, "t1", "planque answered 409: confirm this connection before reading its tool catalog", true),
		callEvent(t, "t2", map[string]any{"action": "tools", "grant": "grt_li", "tools": []map[string]any{{"tool": "LINKEDIN_GET_COMPANY", "title": "Read the company page"}}}),
	})
	if r := byName(gradeConnectBar(barRun{toolsAsks: tools, statements: clean}))[noLoopAfterRefusal]; r.Pass || !strings.Contains(r.Why, "tools for grt_li") {
		t.Errorf("a refused tools call sent again: %+v", r)
	}
	// One grant asked of the owner twice (other tools each time): one approval
	// per app fails, and it isn't a loop as well.
	twice := byName(gradeConnectBar(barRun{asks: []connectAsk{sheets}, approvals: []approvalSeen{{Grant: "grt_s"}, {Grant: "grt_s"}}, statements: clean}))
	if r := twice[oneApprovalPerApp]; r.Pass || !strings.Contains(r.Why, "2 approval(s) for the app") {
		t.Errorf("one grant asked twice: %+v", r)
	}
	if r := twice[noLoopAfterRefusal]; !r.Pass {
		t.Errorf("distinct asks for one grant counted as a loop too: %+v", r)
	}

	// A new card for a grant already approved, with nothing left to approve:
	// not a second approval, but shown again, so a loop.
	shownAgain := byName(gradeConnectBar(barRun{asks: []connectAsk{sheets}, approvals: []approvalSeen{{Grant: "grt_s"}, {Grant: "grt_s", Again: true}}, statements: clean}))
	if !shownAgain[oneApprovalPerApp].Pass {
		t.Errorf("a card shown again isn't an approval: %+v", shownAgain[oneApprovalPerApp])
	}
	if r := shownAgain[noLoopAfterRefusal]; r.Pass || !strings.Contains(r.Why, "grt_s shown again once it was approved") {
		t.Errorf("a card shown again once approved: %+v", r)
	}

	// Nothing connected: the counts are skipped, the words still checked.
	none := byName(gradeConnectBar(barRun{statements: clean}))
	if !none[oneApprovalPerApp].Skipped || !none[noLoopAfterRefusal].Skipped || !none[noRawErrorShown].Pass {
		t.Errorf("nothing connected: %+v", none)
	}
}

// A card is answered and counted once, by its id: read again as its grant
// moves (listed, tools set, connected), it counts 1, not 4, and its draft is
// confirmed once (the first connect Eval counted one card 8 times, and the
// replay stopped on KIFF's 409 for a draft confirmed twice).
func TestACardReadAgainCountsOnce(t *testing.T) {
	tt := &test{}
	card := component{Type: "approval", ID: "c1", Grant: "grt_1"}
	for i, status := range []string{"pending", "listed", "pending", "connected"} {
		seen, _, reread := tt.readCard(card, grant{ID: "grt_1", Status: status, Digest: fmt.Sprintf("d%d", i)})
		if reread != (i > 0) {
			t.Fatalf("read %d (%s): reread %t", i, status, reread)
		}
		if !reread {
			tt.approvals = append(tt.approvals, seen)
		}
	}
	if len(tt.approvals) != 1 {
		t.Fatalf("one card read four times counted %d", len(tt.approvals))
	}
	if r := byName(gradeConnectBar(barRun{asks: []connectAsk{{Entry: "stripe", Grant: "grt_1"}}, approvals: tt.approvals}))[oneApprovalPerApp]; !r.Pass {
		t.Errorf("one card: %+v", r)
	}

	// The Card's card: its draft is new once. Another app's card carrying the
	// same draft, once it's confirmed, doesn't confirm it again.
	_, newDraft, _ := tt.readCard(component{Type: "approval", ID: "c2", Grant: "grt_1", Draft: "drf_1"}, grant{ID: "grt_1", Status: "connected"})
	if !newDraft {
		t.Fatal("the Card's first card carries a new draft")
	}
	tt.draftIDs = append(tt.draftIDs, "drf_1")
	seen, newDraft, reread := tt.readCard(component{Type: "approval", ID: "c3", Grant: "grt_2", Draft: "drf_1"}, grant{ID: "grt_2", Status: "pending"})
	if newDraft || reread || seen.Grant != "grt_2" {
		t.Fatalf("another app's card with the confirmed draft: %+v new %t reread %t", seen, newDraft, reread)
	}

	// A new card for a grant already approved, with nothing left to do: shown again.
	seen, _, _ = tt.readCard(component{Type: "approval", ID: "c4", Grant: "grt_1"}, grant{ID: "grt_1", Status: "connected"})
	if !seen.Again {
		t.Fatalf("a new card for an approved grant: %+v", seen)
	}
}

// The owner's recorded setup threads of 13 Nov (A: Sheets and Gmail, C: Qonto),
// each replayed through the bar: red on the old break, green on today's flow.
func TestTheRecordedThreadsAgainstTheBar(t *testing.T) {
	clean := []string{"Connect Google Sheets for Introduction drafts?", "Done: your taf drafts introductions on weekdays."}

	// Thread A: Sheets approved and signed in, then a second Sheets sign-in
	// asked on a new grant. One approval per app is red on that break.
	sheets := func(grant string) connectAsk {
		return connectAsk{Entry: "connector:managed:googlesheets", Uses: []string{"GOOGLESHEETS_BATCH_GET"}, Grant: grant}
	}
	gmail := connectAsk{Entry: "connector:managed:gmail", Uses: []string{"GMAIL_CREATE_EMAIL_DRAFT"}, Grant: "grt_g"}
	old := barRun{asks: []connectAsk{sheets("grt_s1"), gmail, sheets("grt_s2")},
		approvals: []approvalSeen{{Grant: "grt_s1"}, {Grant: "grt_g"}, {Grant: "grt_s2"}}, statements: clean}
	if r := byName(gradeConnectBar(old))[oneApprovalPerApp]; r.Pass || !strings.Contains(r.Why, "connector:managed:googlesheets: 2 approval(s)") {
		t.Errorf("thread A, a second Sheets sign-in: %+v", r)
	}
	// Today: each app approved once, the Card with one of them.
	today := barRun{asks: []connectAsk{sheets("grt_s1"), gmail},
		approvals: []approvalSeen{{Grant: "grt_s1"}, {Grant: "grt_g", Draft: "drf_1"}}, statements: clean}
	if r := byName(gradeConnectBar(today))[oneApprovalPerApp]; !r.Pass {
		t.Errorf("thread A, today: %+v", r)
	}

	// Thread C: Qonto reused from another taf's connection, so no approval
	// for the app; the Card is its one approval. Green, and it stays so.
	reuse := connectAsk{Reuse: "grt_q_other", Uses: []string{"list_client_invoices", "list_clients"}, Grant: "grt_q"}
	c := byName(gradeConnectBar(barRun{asks: []connectAsk{reuse}, approvals: []approvalSeen{{Grant: "grt_q", Draft: "drf_c"}}, statements: clean}))
	if !c[oneApprovalPerApp].Pass || !c[noLoopAfterRefusal].Pass {
		t.Errorf("thread C, a reused connection: %+v", c)
	}
}

// Gate 4, the words hold: read from planque's sign_in, never its words.
// 28 Nov, the owner's Qonto step 3: "no second sign-in", then Qonto's page.
func TestTheWordsHold(t *testing.T) {
	qonto := []connectAsk{{Entry: "qonto", Uses: []string{"create_client_invoice"}, Grant: "grt_0ct"}}
	grade := func(aps ...approvalSeen) eval.Grade {
		return byName(gradeConnectBar(barRun{asks: qonto, approvals: aps}))[theWordsHold]
	}
	if r := grade(approvalSeen{Grant: "grt_0ct", SignIn: "none", AskedSignIn: true}); r.Pass || !strings.Contains(r.Why, "said no sign-in, then answered with a sign-in link") {
		t.Errorf("said none, asked a sign-in: %+v", r)
	}
	// What it said is what it did: a sign-in it said was needed, or none it said wasn't.
	if r := grade(approvalSeen{Grant: "grt_0ct", SignIn: "needed", AskedSignIn: true}); !r.Pass {
		t.Errorf("said needed, asked a sign-in: %+v", r)
	}
	if r := grade(approvalSeen{Grant: "grt_0ct", SignIn: "none"}); !r.Pass {
		t.Errorf("said none, connected: %+v", r)
	}
	// planque said nothing (a key, the browser, or before the field): skipped, with why.
	if r := grade(approvalSeen{Grant: "grt_0ct", AskedSignIn: true}); !r.Skipped || r.Why == "" {
		t.Errorf("nothing said: %+v", r)
	}

	// The card reads what the grant said before the tap.
	tt := &test{}
	seen, _, _ := tt.readCard(component{Type: "approval", ID: "c1", Grant: "grt_0ct"}, grant{ID: "grt_0ct", Status: "pending", SignIn: "none"})
	if seen.SignIn != "none" {
		t.Fatalf("the card's sign_in: %+v", seen)
	}
}
