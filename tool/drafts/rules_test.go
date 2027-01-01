package drafts_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/drafts/kiffapi/kiffapitest"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	tooldrafts "github.com/kiff/agents/tool/drafts"
)

const agreed = `[{"tool":"refund_charge","each_call":"runs","asked":"Refund customers","limits":[{"of":"sum(amount)","most":5000,"currency":"EUR","window":"each","past":"asks","suggested":true},{"of":"sum(amount)","most":20000,"currency":"EUR","window":"calendar_day","past":"refused","asked":"never over two hundred a day","with":[{"tool":"read_charge"}]}]},{"tool":"read_charge","each_call":"runs","suggested":true,"for":{"tool":"refund_charge"}}]`

// chat is a run whose chat shows one rules notice.
func chat(id, rules string) context.Context {
	return tool.WithNotice(context.Background(), func(context.Context) (tool.Notice, error) {
		n := tool.Notice{ID: id}
		_ = json.Unmarshal([]byte(rules), &n.Rules)
		return n, nil
	})
}

// kiffSays is a drafts tool whose KIFF answers status and body, over a taf with one app, and what KIFF was sent.
func kiffSays(t *testing.T, grants lists, status int, body string) (*tooldrafts.Tool, *[]map[string]json.RawMessage) {
	t.Helper()
	var sent []map[string]json.RawMessage
	return kiffAnswers(t, grants, func(path string, in map[string]json.RawMessage) (int, string) {
		if strings.HasSuffix(path, "/preview") && in["rules"] != nil {
			return 200, `{}` // the taf has no rules in force
		}
		sent = append(sent, in)
		return status, body
	}), &sent
}

// kiffAnswers is the draft tool over a KIFF that answers each call with says.
func kiffAnswers(t *testing.T, grants lists, says func(path string, in map[string]json.RawMessage) (int, string)) *tooldrafts.Tool {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&in)
		status, body := says(r.URL.Path, in)
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "k")
	tl.CheckGrants(grants)
	return tl
}

var stripe = lists{all: []tool.GrantTools{{ID: "grt_K3f9x", Vendor: "Stripe", Title: "Stripe · Demo Shop", Status: "connected", Names: []string{"refund_charge_k3f9", "read_charge_k3f9"},
	Tools: []tool.GrantTool{{Tool: "conn_1", Name: "refund_charge_k3f9"}, {Tool: "read_charge", Name: "read_charge_k3f9"}}}}}

const taken = `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x","holds":[{"action":"refund_charge_k3f9","each_call":"runs","limits":[]},{"action":"read_charge_k3f9","each_call":"some","limits":[]}]}`

const submitNotice = `{"action":"submit","agent_id":"refunds","label":"Refunds","notice":"rules-1"}`

// The draft is made from the notice in the chat's record: its rules as they were shown, without whose idea each was, which
// only the owner's own session may say; and beside them the account's tool each is for. The model writes none of it.
func TestADraftIsMadeFromTheNoticeTheOwnerWasShown(t *testing.T) {
	tl, sent := kiffSays(t, stripe, 201, taken)
	r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
	if err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	got := (*sent)[0]
	want := `[{"each_call":"runs","limits":[{"currency":"EUR","most":5000,"of":"sum(amount)","past":"asks","window":"each"},{"currency":"EUR","most":20000,"of":"sum(amount)","past":"refused","window":"calendar_day","with":[{"tool":"read_charge"}]}],"tool":"refund_charge"},{"each_call":"runs","tool":"read_charge"}]`
	if string(got["rules"]) != want {
		t.Errorf("KIFF got the rules\n%s\nwant\n%s", got["rules"], want)
	}
	if string(got["actions"]) != `[{"tool":"refund_charge","on":"Stripe · Demo Shop","action":"refund_charge_k3f9"},{"tool":"read_charge","on":"Stripe · Demo Shop","action":"read_charge_k3f9"}]` {
		t.Errorf("for the tools %s", got["actions"])
	}
	if got["cards"] != nil || got["suggested"] != nil {
		t.Errorf("KIFF got Cards or marks from the agent: %v", got)
	}
	if !strings.Contains(r.Text, `"each_call":"some"`) || !strings.Contains(r.Text, "approval {") || strings.Contains(r.Text, "kiff_claim") {
		t.Errorf("the model read %s", r.Text)
	}
}

// A notice that isn't the chat's newest, or none, makes no draft: the owner's yes is for the newest one shown.
func TestOnlyTheNewestNoticeMakesADraft(t *testing.T) {
	tl, sent := kiffSays(t, stripe, 201, taken)
	for name, ctx := range map[string]context.Context{"another is newer": chat("rules-2", agreed), "none is shown": chat("", "null"), "nobody reads the chat": context.Background()} {
		if r, err := tl.Call(ctx, json.RawMessage(submitNotice)); err != nil || !r.IsError || !strings.Contains(r.Text, "Not submitted") {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
	unread := tool.WithNotice(context.Background(), func(context.Context) (tool.Notice, error) { return tool.Notice{}, errors.New("no record") })
	if _, err := tl.Call(unread, json.RawMessage(submitNotice)); err == nil {
		t.Error("a chat that couldn't be read made a draft")
	}
	old := chat("rules-1", `[{"tool":"refund_charge","over":"ask"}]`)
	if r, _ := tl.Call(old, json.RawMessage(submitNotice)); !r.IsError || !strings.Contains(r.Text, "isn't in the shape") {
		t.Errorf("a rule in the shape before: %+v", r)
	}
	if r, _ := tl.Call(chat("rules-1", agreed), json.RawMessage(`{"action":"submit","agent_id":"refunds","notice":"rules-1","cards":[{"id":"mine"}]}`)); !r.IsError {
		t.Errorf("Cards beside the notice were taken: %+v", r)
	}
	if len(*sent) != 0 {
		t.Errorf("KIFF was sent %v", *sent)
	}
}

// Where KIFF asks the owner before every call of a tool the notice says runs, the model hears it before any approval is shown, and
// is told no approval: the owner reads it on the notice, and not on a card that comes back.
func TestAToolThatWillAskIsSaidBeforeAnyApproval(t *testing.T) {
	tl, _ := kiffSays(t, stripe, 201, strings.Replace(taken, `"refund_charge_k3f9","each_call":"runs"`, `"refund_charge_k3f9","each_call":"asks"`, 1))
	r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
	if err != nil || r.IsError || !strings.Contains(r.Text, "\n- refund_charge on Stripe · Demo Shop: KIFF doesn't say why.") || !strings.Contains(r.Text, `show notice "rules-1" again`) || strings.Contains(r.Text, "approval {") {
		t.Fatalf("%+v %v", r, err)
	}
	// A rule for both of two connections is told of the one that asks.
	two := lists{all: []tool.GrantTools{
		{ID: "grt_aaaa1", Vendor: "Gmail", Title: "Gmail · Support", Status: "connected", Names: []string{"send_email_aaaa"}, Tools: []tool.GrantTool{{Name: "send_email_aaaa"}}},
		{ID: "grt_bbbb1", Vendor: "Gmail", Title: "Gmail · Sales", Status: "connected", Names: []string{"send_email_bbbb"}, Tools: []tool.GrantTool{{Name: "send_email_bbbb"}}}}}
	mail, _ := kiffSays(t, two, 201, `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x","holds":[{"action":"send_email_aaaa","each_call":"runs"},{"action":"send_email_bbbb","each_call":"asks"}]}`)
	if r, err := mail.Call(chat("rules-1", `[{"tool":"send_email","each_call":"runs"}]`), json.RawMessage(submitNotice)); err != nil || !strings.Contains(r.Text, "\n- send_email on Gmail · Sales: ") || strings.Contains(r.Text, "\n- send_email on Gmail · Support") {
		t.Errorf("%+v %v", r, err)
	}
	// A purchase agreed to go by itself up to a figure, where KIFF says that each one asks: no approval. Where KIFF has it as agreed, the approval is next.
	shop := lists{all: []tool.GrantTools{{ID: "grt_cccc1", Vendor: "Browser", Title: "Browser", Status: "connected", Names: []string{"browse_pay_cccc"}, Tools: []tool.GrantTool{{Name: "browse_pay_cccc"}}}}}
	for held, says := range map[string]string{"asks": "\n- browse_pay on Browser: ", "runs": "approval {"} {
		buys, _ := kiffSays(t, shop, 201, `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x","holds":[{"action":"browse_pay_cccc","each_call":"`+held+`"}]}`)
		r, err := buys.Call(chat("rules-1", `[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","ways":["card_on_page"],"categories":["stationery_stores_office_and_school_supply_stores"],"suggested":true},"limits":[{"of":"sum(total)","most":3000,"currency":"EUR","window":"each","past":"asks"},{"of":"sum(total)","most":20000,"currency":"EUR","window":"rolling_30d","past":"asks"}]}]`), json.RawMessage(submitNotice))
		if err != nil || !strings.Contains(r.Text, says) || strings.Contains(r.Text, "approval {") != (held == "runs") || strings.Contains(r.Text, "KIFF asks the owner before every call") != (held == "asks") {
			t.Errorf("KIFF has it as %q: %+v %v", held, r, err)
		}
	}
	// Agreed to ask, it's what they said.
	r, _ = tl.Call(chat("rules-1", strings.Replace(agreed, `"refund_charge","each_call":"runs"`, `"refund_charge","each_call":"asks"`, 1)), json.RawMessage(submitNotice))
	if !strings.Contains(r.Text, "approval {") {
		t.Errorf("a tool agreed to ask: %s", r.Text)
	}
}

// Every rule KIFF can't hold reaches the model at once, with what it can hold.
func TestEveryRuleKIFFCantHoldIsSaidAtOnce(t *testing.T) {
	tl, _ := kiffSays(t, stripe, 422, `{"error":"rules_not_held","message":"KIFF can't hold every rule as it was agreed","problems":[{"tool":"refund_charge","field":"limits[0].window","why":"KIFF has no such window","can":["each"]},{"tool":"read_charge","field":"wait","why":"nothing waits"}]}`)
	r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
	if err != nil || !r.IsError || !strings.Contains(r.Text, `"limits[0].window"`) || !strings.Contains(r.Text, `"nothing waits"`) || !strings.Contains(r.Text, `notice "rules-1" again`) {
		t.Fatalf("%+v %v", r, err)
	}
}

// Rules that a taf works under already leave nothing to sign: the owner's yes to them stands, which is no refusal, and what
// came of the taf is its approval's answer. The job's words or hours change with no draft, and another job is a taf of its
// own. Another answer by the same status is a refusal, and says neither.
func TestRulesInForceAlreadyAreTheYesStanding(t *testing.T) {
	tl, _ := kiffSays(t, stripe, 409, `{"error":"nothing_to_sign","message":"these rules are the ones already in force"}`)
	r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
	if err != nil || r.IsError || len(r.Refused) > 0 {
		t.Fatalf("rules in force are told as a refusal: %+v %v", r, err)
	}
	for _, say := range []string{"in force for agent refunds", "the owner's yes to them stands", "nothing more is to be signed", "approval's own answer", "improves and no draft", "reuse, name and taf_name"} {
		if !strings.Contains(r.Text, say) {
			t.Errorf("%q isn't said: %s", say, r.Text)
		}
	}
	if strings.Contains(r.Text, "409") || strings.Contains(strings.ToLower(r.Text), "refus") {
		t.Errorf("it reads as a refusal: %s", r.Text)
	}
	for _, claim := range []string{"was made", "is made", "is set up", "works"} {
		if strings.Contains(r.Text, claim) {
			t.Errorf("it says of the taf %q, which only the approval's answer knows: %s", claim, r.Text)
		}
	}
	// Rules that differ from those in force are a draft of their own, for a yes of their own, and never the yes standing.
	tl, _ = kiffSays(t, stripe, 201, taken)
	if r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice)); err != nil || r.IsError || strings.Contains(r.Text, "stands") {
		t.Fatalf("a new draft is told as the yes standing: %+v %v", r, err)
	}
	tl, _ = kiffSays(t, stripe, 409, `{"error":"card_not_a_rule","message":"these rules are the ones already in force"}`)
	r, err = tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
	if err != nil || !r.IsError || strings.Join(r.Refused, " ") != "kiff_409 card_not_a_rule" || strings.Contains(r.Text, "stands") {
		t.Fatalf("another 409: %+v %v", r, err)
	}
}

// Rules in force are the yes standing only where the submit asked nothing else: a change that alters nothing, and an ask that
// named apps to connect (first, or dropped on KIFF's word that a taf at work takes none), stay refusals, so neither the change
// nor the apps are passed over as done.
func TestOnlyWholeRulesWithNothingElseAskedAreTheYesStanding(t *testing.T) {
	inForce := func(int) (int, string) {
		return 409, `{"error":"nothing_to_sign","message":"these rules are the ones already in force"}`
	}
	tl := kiffAnswers(t, stripe, func(string, map[string]json.RawMessage) (int, string) { return inForce(0) })
	if r, err := tl.Call(changed(moved, stands), json.RawMessage(submitNotice)); err != nil || !r.IsError || strings.Contains(r.Text, "stands") {
		t.Errorf("a change that alters nothing: %+v %v", r, err)
	}
	for name, first := range map[string]string{
		"with the apps":                   `{"error":"nothing_to_sign","message":"these rules are the ones already in force"}`,
		"the apps dropped on KIFF's word": `{"error":"connections_new_taf_only","message":"connections go on a new taf's draft"}`,
	} {
		tl := kiffAnswers(t, coming(), func(path string, in map[string]json.RawMessage) (int, string) {
			if in["connections"] != nil {
				return 409, first
			}
			return inForce(0)
		})
		if r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice)); err != nil || !r.IsError || strings.Contains(r.Text, "stands") {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
}

// A rule is paired with the taf's own tool by any of its names, on the connection it says; one that's for no tool is named,
// with the tools there are, and KIFF is asked nothing.
func TestARuleIsForTheTafsOwnTool(t *testing.T) {
	two := lists{all: []tool.GrantTools{
		{ID: "grt_aaaa1", Vendor: "Gmail", Title: "Gmail · Support", Status: "connected", Names: []string{"send_email_aaaa"}, Tools: []tool.GrantTool{{Tool: "GMAIL_SEND_EMAIL", Name: "send_email_aaaa"}}},
		{ID: "grt_bbbb1", Vendor: "Gmail", Title: "Gmail · Sales", Status: "listed", Names: []string{"send_email_bbbb"}, Tools: []tool.GrantTool{{Tool: "GMAIL_SEND_EMAIL", Name: "send_email_bbbb"}}},
		{ID: "grt_cccc1", Vendor: "Gmail", Title: "Gmail · Old", Status: "failed", Names: []string{"send_email_cccc"}, Tools: []tool.GrantTool{{Tool: "GMAIL_SEND_EMAIL", Name: "send_email_cccc"}}}}}
	for rules, want := range map[string]string{
		`[{"tool":"send_email","each_call":"asks"}]`:                                              `[{"tool":"send_email","on":"Gmail · Support","action":"send_email_aaaa"},{"tool":"send_email","on":"Gmail · Sales","action":"send_email_bbbb"}]`,
		`[{"tool":"GMAIL_SEND_EMAIL","on":"Gmail · Sales","each_call":"asks"}]`:                   `[{"tool":"GMAIL_SEND_EMAIL","on":"Gmail · Sales","action":"send_email_bbbb"}]`,
		`[{"tool":"send_email_aaaa","each_call":"asks"}]`:                                         `[{"tool":"send_email_aaaa","on":"Gmail · Support","action":"send_email_aaaa"}]`,
		`[{"tool":"send_mail","each_call":"asks"},{"tool":"send_email_cccc","each_call":"asks"}]`: "",
	} {
		tl, sent := kiffSays(t, two, 201, taken)
		r, err := tl.Call(chat("rules-1", rules), json.RawMessage(submitNotice))
		if want == "" {
			if err != nil || !r.IsError || !strings.Contains(r.Text, `gives it "send_mail"; "send_email_cccc" is on "Gmail · Old" (failed) alone`) || !strings.Contains(r.Text, "send_email_aaaa") || len(*sent) != 0 {
				t.Errorf("%s: %+v %v", rules, r, err)
			}
			continue
		}
		if err != nil || r.IsError || len(*sent) != 1 || string((*sent)[0]["actions"]) != want {
			t.Errorf("%s: %+v %v\n sent %v", rules, r, err, *sent)
		}
	}
}

// Each rule whose tool the taf hasn't got is told what's wrong with it, so that one more notice mends it: the connection's own
// title where the rule says another, a connection that ended, no such tool, or another agent than the one the app was asked for.
func TestARuleForNoToolSaysWhatToMend(t *testing.T) {
	mail := func(title, status, suffix string) tool.GrantTools {
		return tool.GrantTools{ID: "grt_" + suffix + "1", Vendor: "Mail", Title: title, Status: status, Names: []string{"list_messages_" + suffix},
			Tools: []tool.GrantTool{{Tool: "MAIL_LIST_MESSAGES", Name: "list_messages_" + suffix}}}
	}
	for _, tc := range []struct {
		name, rules string
		grants      []tool.GrantTools
		says, not   []string
		why         string
	}{
		{"another title", `[{"tool":"list_messages","on":"Mail","each_call":"runs"}]`, []tool.GrantTools{mail("Mail · Front desk", "connected", "aaaa")},
			[]string{`"list_messages" is on "Mail · Front desk", and its rule says on "Mail"`, `on "Mail · Front desk": list_messages_aaaa`, `notice "rules-1" again under the same id`}, []string{"no connection of this taf"}, "rule_other_title"},
		{"ended", `[{"tool":"list_messages","each_call":"runs"}]`, []tool.GrantTools{mail("Mail · Front desk", "failed", "aaaa")},
			[]string{`"list_messages" is on "Mail · Front desk" (failed) alone`, "request that app again", "None of its connections gives it a tool yet"}, []string{"list_messages_aaaa"}, "rule_connection_over"},
		{"ended, and one of another title stands", `[{"tool":"list_messages","on":"Mail · Old","each_call":"runs"}]`, []tool.GrantTools{mail("Mail · Old", "disconnected", "aaaa"), mail("Mail · New", "listed", "bbbb")},
			[]string{`is on "Mail · New", and its rule says on "Mail · Old"`}, []string{"list_messages_aaaa"}, "rule_other_title"},
		{"no such tool", `[{"tool":"read_message","each_call":"runs"},{"tool":"list_messages","each_call":"runs"}]`, []tool.GrantTools{mail("Mail · Front desk", "signed_in", "aaaa")},
			[]string{`no connection of this taf gives it "read_message"`, `on "Mail · Front desk": list_messages_aaaa`}, []string{`"list_messages" is on`}, "rule_no_tool"},
		{"its tools were never chosen", `[{"tool":"list_messages","each_call":"runs"}]`, []tool.GrantTools{{ID: "grt_1", Vendor: "Mail", Title: "Mail · Front desk", Status: "listed"}},
			[]string{`for "list_messages": "Mail · Front desk" (grant grt_1) is signed in, and its tools aren't chosen`, "tools {grant, tools}", `submit notice "rules-1" again as it stands`}, []string{"Mend each rule", "Its tools are", "None of its connections"}, "rule_tools_not_chosen"},
		{"nobody has signed in", `[{"tool":"list_messages","each_call":"runs"}]`, []tool.GrantTools{{ID: "grt_1", Vendor: "Mail", Title: "Mail · Front desk", Status: "approved"}},
			[]string{"waits for its owner to connect it", `submit notice "rules-1" again as it stands`}, []string{"Mend each rule", "Its tools are", "None of its connections", "choose the job's now"}, "rule_tools_not_chosen"},
		{"its sign-in is over", `[{"tool":"list_messages","each_call":"runs"}]`, []tool.GrantTools{{ID: "grt_1", Vendor: "Mail", Title: "Mail · Front desk", Status: "needs_reconnect"}},
			[]string{"signs in again before", `submit notice "rules-1" again as it stands`}, []string{"Mend each rule", "Its tools are", "None of its connections"}, "rule_tools_not_chosen"},
		{"it is being connected", `[{"tool":"list_messages","each_call":"runs"}]`, []tool.GrantTools{{ID: "grt_1", Vendor: "Mail", Title: "Mail · Front desk", Status: "connecting"}},
			[]string{"is being connected: ask its status", `submit notice "rules-1" again as it stands`}, []string{"Mend each rule", "Its tools are", "None of its connections"}, "rule_tools_not_chosen"},
		{"one waits, and one is of another title", `[{"tool":"send_mail","each_call":"asks"},{"tool":"list_messages","on":"Mail","each_call":"runs"}]`, []tool.GrantTools{{ID: "grt_1", Vendor: "Mail", Title: "Mail · Front desk", Status: "listed"}, mail("Mail · New", "connected", "bbbb")},
			[]string{`for "send_mail": "Mail · Front desk" (grant grt_1) is signed in`, `"list_messages" is on "Mail · New"`, "Mend each rule named here"}, []string{"No rule is wrong", `submit notice "rules-1" again as it stands`}, "rule_tools_not_chosen rule_other_title"},
		{"another agent", `[{"tool":"list_messages","each_call":"runs"}]`, nil,
			[]string{`planque has no connection for agent "refunds"`, "the answer to the request for its app names"}, []string{"Its tools are"}, "rule_no_connection"},
	} {
		tl, sent := kiffSays(t, lists{all: tc.grants}, 201, taken)
		r, err := tl.Call(chat("rules-1", tc.rules), json.RawMessage(submitNotice))
		if err != nil || !r.IsError || len(*sent) != 0 {
			t.Errorf("%s: %+v %v, KIFF was sent %v", tc.name, r, err, *sent)
			continue
		}
		if why := strings.Join(r.Refused, " "); why != tc.why {
			t.Errorf("%s: the log is told %q, want %q", tc.name, why, tc.why)
		}
		for _, say := range tc.says {
			if !strings.Contains(r.Text, say) {
				t.Errorf("%s: %q isn't said: %s", tc.name, say, r.Text)
			}
		}
		for _, say := range tc.not {
			if strings.Contains(r.Text, say) {
				t.Errorf("%s: %q is said: %s", tc.name, say, r.Text)
			}
		}
	}
}

// A taf with no app has a notice with no rules: it's drafted as an agent with no Card, from that notice, and only where planque
// holds no grant for it. A rule for its own list is told apart from a tool nobody gave it.
func TestATafWithNoAppIsDraftedFromItsNotice(t *testing.T) {
	none := holds{agents: map[string]bool{"refunds": true}}
	draft := func(agent, rules string) (tool.Result, []map[string]json.RawMessage) {
		tl, sent := kiffSays(t, lists{}, 201, strings.Replace(taken, `"refunds"`, `"mail-echo"`, 1))
		tl.CheckGrants(none)
		r, err := tl.Call(chat("rules-1", rules), json.RawMessage(strings.Replace(submitNotice, `"agent_id":"refunds"`, `"agent_id":"`+agent+`"`, 1)))
		if err != nil {
			t.Fatal(err)
		}
		return r, *sent
	}
	r, sent := draft("mail-echo", `[]`)
	if r.IsError || len(sent) != 1 || string(sent[0]["no_tools"]) != "true" || string(sent[0]["cards"]) != "[]" || sent[0]["rules"] != nil {
		t.Errorf("a taf with no app: %+v, KIFF got %s", r, sent)
	}
	if r, sent := draft("refunds", `[]`); !r.IsError || len(sent) != 0 || !strings.Contains(r.Text, "a rule for each of that app's tools") {
		t.Errorf("a taf with an app, and no rule for it: %+v %v", r, sent)
	}
	if r, sent := draft("mail-echo", `[{"tool":"tafs_create_item","each_call":"runs"}]`); !r.IsError || len(sent) != 0 || !strings.Contains(r.Text, "needs no Card and so no rule") {
		t.Errorf("a rule for its own list: %+v %v", r, sent)
	}
}

// Where a taf has a tool on two connections, a rule that says none covers both, and Coach is told so: an owner who said one
// shop would else read two on their approval. A rule that says which, and a tool on one connection, are said nothing of.
func TestARuleForTwoConnectionsIsSaidToCoach(t *testing.T) {
	two := lists{all: append([]tool.GrantTools{{ID: "grt_Z9a8b", Vendor: "Stripe", Title: "Stripe · Second Shop", Status: "connected", Names: []string{"read_charge_z9a8"},
		Tools: []tool.GrantTool{{Tool: "read_charge", Name: "read_charge_z9a8"}}}}, stripe.all...)}
	for _, tc := range []struct {
		name, rules string
		grants      lists
		said        bool
	}{
		{"none said, on two", agreed, two, true},
		{"none said, on one", agreed, stripe, false},
		{"which is said", `[{"tool":"refund_charge","each_call":"runs"},{"tool":"read_charge","on":"Stripe · Demo Shop","each_call":"runs"}]`, two, false},
	} {
		tl, _ := kiffSays(t, tc.grants, 201, taken)
		r, err := tl.Call(chat("rules-1", tc.rules), json.RawMessage(submitNotice))
		if err != nil || r.IsError {
			t.Fatalf("%s: %+v %v", tc.name, r, err)
		}
		if got := strings.Contains(r.Text, `One rule covers read_charge on "Stripe · Second Shop" and "Stripe · Demo Shop".`); got != tc.said || !tc.said && strings.Contains(r.Text, "One rule covers") {
			t.Errorf("%s: the model read %s", tc.name, r.Text)
		}
	}
}

// Only a draft made from a notice waits for one: Cards are drafted beside the turn's other calls, as before.
func TestADraftFromANoticeSaysItReadsOne(t *testing.T) {
	for input, reads := range map[string]bool{`{"action":"submit","notice":"rules"}`: true, `{"action":"submit","cards":[]}`: false, `{"notice":""}`: false, `[`: false} {
		if got := (&tooldrafts.Tool{}).ReadsNotice(json.RawMessage(input)); got != reads {
			t.Errorf("%s: %v", input, got)
		}
	}
}

// Whichever way a draft is refused, the log is told which by a code of ours, in the shape of one: a refusal with none couldn't be told
// from another once the chat is gone.
func TestEachRefusalOfADraftHasItsCode(t *testing.T) {
	submit := func(more string) string {
		return `{"action":"submit","agent_id":"refunds","label":"Refunds"` + more + `}`
	}
	unread := lists{err: errors.New("no answer")}
	inForce := func(path string, _ map[string]json.RawMessage) (int, string) {
		if strings.HasSuffix(path, "/preview") {
			return 200, `{"rules":[],"stays":[{"each_call":true}]}`
		}
		return 201, taken
	}
	says := func(status int, body string) func(string, map[string]json.RawMessage) (int, string) {
		return func(path string, in map[string]json.RawMessage) (int, string) {
			if strings.HasSuffix(path, "/preview") {
				return 200, `{}`
			}
			return status, body
		}
	}
	for why, c := range map[string]struct {
		ctx    context.Context
		input  string
		grants lists
		kiff   func(string, map[string]json.RawMessage) (int, string)
	}{
		"input_unread":         {ctx: chat("rules-1", agreed), input: submit(`,"more":1`)},
		"input_lacks":          {ctx: chat("rules-1", agreed), input: submit(``)},
		"notice_and_cards":     {ctx: chat("rules-1", agreed), input: submit(`,"notice":"rules-1","no_tools":true`)},
		"cards_unread":         {ctx: chat("rules-1", agreed), input: submit(`,"cards":[1]`)},
		"agent_has_connection": {ctx: chat("rules-1", agreed), input: submit(`,"cards":[],"no_tools":true`)},
		"no_notice":            {ctx: context.Background()},
		"older_notice":         {ctx: chat("rules-2", agreed)},
		"rule_shape":           {ctx: chat("rules-1", `[{"tool":"refund_charge"}]`)},
		"rule_own_list":        {ctx: chat("rules-1", `[{"tool":"tafs_create_item","each_call":"runs"}]`)},
		"connections_unread":   {ctx: chat("rules-1", agreed), grants: unread},
		"change_other_agent":   {ctx: changed(strings.Replace(moved, `"refunds"`, `"deposits"`, 1), stands)},
		"has_rules":            {ctx: chat("rules-1", agreed), kiff: inForce},
		"rules_moved":          {ctx: changed(moved, stands), kiff: says(409, `{"error":"rules_moved","message":"these rules aren't in force any more"}`)},
		"kiff_403":             {ctx: chat("rules-1", agreed), kiff: says(403, `{"error":"This key may not do that"}`)},
		"kiff_422 rules_not_held": {ctx: chat("rules-1", agreed),
			kiff: says(422, `{"error":"rules_not_held","message":"no","problems":[]}`)},
	} {
		if c.input == "" {
			c.input = submitNotice
		}
		if c.grants.all == nil && c.grants.err == nil {
			c.grants = stripe
		}
		if c.kiff == nil {
			c.kiff = says(201, taken)
		}
		r, err := kiffAnswers(t, c.grants, c.kiff).Call(c.ctx, json.RawMessage(c.input))
		if err != nil || !r.IsError || strings.Join(r.Refused, " ") != why {
			t.Errorf("want %s: the log is told %q of %+v %v", why, r.Refused, r.Text, err)
		}
		for _, code := range r.Refused {
			if !tool.IsCode(code) {
				t.Errorf("%s: %q isn't in a code's shape", why, code)
			}
		}
	}
}

// A job that does one read is set up although the agent looked with that read first, on a sign-in that stood: planque marks the
// tool as the agent's look, and it's the taf's all the same, since its rule names it. It was once left off the list, so each draft
// was refused with no tool named, and no taf was made. A look that no rule names stays the agent's: KIFF isn't told of it.
func TestAToolThatTheAgentLookedWithIsTheTafsWhereARuleNamesIt(t *testing.T) {
	look := tool.GrantTool{Tool: "LIST_MESSAGES", Name: "list_messages_aaaa", Look: true}
	folders := tool.GrantTool{Tool: "LIST_FOLDERS", Name: "list_folders_aaaa", Look: true}
	send := tool.GrantTool{Tool: "SEND_MAIL", Name: "send_mail_aaaa"}
	mail := func(status string, names []string, tools ...tool.GrantTool) tool.GrantTools {
		return tool.GrantTools{ID: "grt_aaaa1", Vendor: "Mail", Title: "Mail", Status: status, Names: names, Tools: tools}
	}
	shop := tool.GrantTools{ID: "grt_bbbb1", Vendor: "Mail", Title: "Mail · Shop", Status: "pending", Names: []string{"list_messages_bbbb"},
		Tools: []tool.GrantTool{{Tool: "LIST_MESSAGES", Name: "list_messages_bbbb"}}}
	reads := `[{"tool":"list_messages","each_call":"runs"}]`
	draft := func(actions ...string) string {
		var holds, grants []string
		for _, a := range actions {
			holds = append(holds, `{"action":"`+a+`","each_call":"runs","limits":[]}`)
			grants = append(grants, `{"action":"`+a+`"}`)
		}
		return `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x","cards":[{"id":"c1","grants":[` + strings.Join(grants, ",") + `]}],"holds":[` + strings.Join(holds, ",") + `]}`
	}
	for _, tc := range []struct {
		name, rules string
		grants      []tool.GrantTools
		actions     string
		says        []string
	}{
		{"the look is the whole job", reads, []tool.GrantTools{mail("pending", nil, look)},
			`[{"tool":"list_messages","on":"Mail","action":"list_messages_aaaa"}]`, []string{`approval {grant: "grt_aaaa1", draft: "drf_1"}`}},
		{"it's connected already", reads, []tool.GrantTools{mail("connected", nil, look)},
			`[{"tool":"list_messages","on":"Mail","action":"list_messages_aaaa"}]`, []string{`approval {grant: "grt_aaaa1", draft: "drf_1"}`}},
		{"beside a look that no rule names", reads, []tool.GrantTools{mail("pending", nil, folders, look)},
			`[{"tool":"list_messages","on":"Mail","action":"list_messages_aaaa"}]`, []string{`approval {grant: "grt_aaaa1", draft: "drf_1"}`}},
		{"beside a tool of its own", `[{"tool":"list_messages","each_call":"runs"},{"tool":"send_mail","each_call":"asks"}]`, []tool.GrantTools{mail("pending", []string{"send_mail_aaaa"}, look, send)},
			`[{"tool":"list_messages","on":"Mail","action":"list_messages_aaaa"},{"tool":"send_mail","on":"Mail","action":"send_mail_aaaa"}]`, []string{`approval {grant: "grt_aaaa1", draft: "drf_1"}`}},
		{"the taf has it itself on another account", reads, []tool.GrantTools{mail("connected", nil, look), shop},
			`[{"tool":"list_messages","on":"Mail · Shop","action":"list_messages_bbbb"}]`, nil},
		{"the account of the look is said", `[{"tool":"list_messages","on":"Mail","each_call":"runs"}]`, []tool.GrantTools{mail("connected", nil, look), shop},
			`[{"tool":"list_messages","on":"Mail","action":"list_messages_aaaa"}]`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var actions []string
			for _, g := range tc.grants {
				for _, tl := range g.Tools {
					if strings.Contains(tc.actions, `"`+tl.Name+`"`) {
						actions = append(actions, tl.Name)
					}
				}
			}
			tl, sent := kiffSays(t, lists{all: tc.grants}, 201, draft(actions...))
			r, err := tl.Call(chat("rules-1", tc.rules), json.RawMessage(submitNotice))
			if err != nil || r.IsError || len(*sent) == 0 {
				t.Fatalf("no draft was made: %+v %v", r, err)
			}
			if got := string((*sent)[len(*sent)-1]["actions"]); got != tc.actions {
				t.Errorf("KIFF got the tools\n%s\nwant\n%s", got, tc.actions)
			}
			for _, w := range tc.says {
				if !strings.Contains(r.Text, w) || strings.Contains(r.Text, "Not ready") {
					t.Errorf("want %s in: %s", w, r.Text)
				}
			}
		})
	}
	// What the look can't do is said beside what was chosen, and never as a connection with nothing chosen.
	tl, sent := kiffSays(t, lists{all: []tool.GrantTools{mail("pending", nil, look)}}, 201, taken)
	r, err := tl.Call(chat("rules-1", `[{"tool":"send_mail","each_call":"asks"}]`), json.RawMessage(submitNotice))
	if err != nil || !r.IsError || len(*sent) != 0 || !strings.Contains(r.Text, `Its tools are, on "Mail": list_messages_aaaa.`) || !slices.Equal(r.Refused, []string{"rule_no_tool"}) {
		t.Errorf("a tool that wasn't chosen: %+v %v %v", r, *sent, err)
	}
}

// A connection that holds only what the agent looked with, for a draft that names none of it, is still one with no tools of the
// taf's: it's said so, and never offered for approval as if it were the job's.
func TestALookThatNoDraftNamesIsSaidOfNobody(t *testing.T) {
	grants := lists{all: append([]tool.GrantTools{{ID: "grt_aaaa1", Vendor: "Mail", Title: "Mail", Status: "pending",
		Tools: []tool.GrantTool{{Tool: "LIST_FOLDERS", Name: "list_folders_aaaa", Look: true}}}}, stripe.all...)}
	tl, _ := kiffSays(t, grants, 201, taken)
	r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
	if err != nil || r.IsError || !strings.Contains(r.Text, "grt_aaaa1 Mail has no tools yet") || strings.Contains(r.Text, `approval {grant: "grt_aaaa1"`) {
		t.Errorf("%+v %v", r, err)
	}
}

// Where the agent looked with every tool of a connection, the job's one approval connects it if the rules name each of them. KIFF
// takes no connection with a tool that's on no Card, and planque lets no look be left out of its request. So with one that no rule
// names the draft goes without that app: beside another app the agent is told why, and alone it has its own approval.
func TestAConnectionOfLooksIsNamedWhereEachIsOnARule(t *testing.T) {
	mail := tool.GrantTools{ID: "grt_aaaa1", Vendor: "Mail", Title: "Mail", Status: "pending",
		Connection: json.RawMessage(`{"grant":"grt_aaaa1","digest":"d1","app":"Mail","account":"","tools":["list_folders_aaaa","list_messages_aaaa"]}`),
		Tools:      []tool.GrantTool{{Tool: "LIST_FOLDERS", Name: "list_folders_aaaa", Look: true}, {Tool: "LIST_MESSAGES", Name: "list_messages_aaaa", Look: true}}}
	events := tool.GrantTools{ID: "grt_cccc1", Vendor: "Calendar", Title: "Calendar", Status: "pending", Names: []string{"list_events_cccc"},
		Connection: json.RawMessage(`{"grant":"grt_cccc1","digest":"d2","app":"Calendar","account":"","tools":["list_events_cccc"]}`),
		Tools:      []tool.GrantTool{{Tool: "LIST_EVENTS", Name: "list_events_cccc"}}}
	own := events // a tool of the taf's own on no rule is KIFF's to refuse, and is never left out in silence
	own.Names, own.Tools = append(own.Names, "add_event_cccc"), append(slices.Clone(own.Tools), tool.GrantTool{Tool: "ADD_EVENT", Name: "add_event_cccc"})
	own.Connection = json.RawMessage(`{"grant":"grt_cccc1","digest":"d3","app":"Calendar","account":"","tools":["list_events_cccc","add_event_cccc"]}`)
	const messages, folders, day = `{"tool":"list_messages","each_call":"runs"}`, `{"tool":"list_folders","each_call":"runs"}`, `{"tool":"list_events","each_call":"runs"}`
	for _, tc := range []struct {
		name, rules string
		grants      []tool.GrantTools
		named       []tool.GrantTools
		says, never string
	}{
		{"each on a rule", "[" + messages + "," + folders + "," + day + "]", []tool.GrantTools{mail, events}, []tool.GrantTools{mail, events}, `approval {draft: "drf_1"}`, "doesn't connect"},
		{"one on none, beside another app", "[" + messages + "," + day + "]", []tool.GrantTools{mail, events}, []tool.GrantTools{events}, "This draft doesn't connect grt_aaaa1 Mail (list_folders_aaaa)", "Not ready"},
		{"the taf's own on none", "[" + day + "]", []tool.GrantTools{own}, []tool.GrantTools{own}, `approval {draft: "drf_1"}`, "doesn't connect"},
		{"one on none, and no other app", "[" + messages + "]", []tool.GrantTools{mail}, nil, `approval {grant: "grt_aaaa1", draft: "drf_1"}`, "doesn't connect"},
	} {
		tl, sent := kiffSays(t, lists{all: tc.grants}, 201, taken)
		r, err := tl.Call(chat("rules-1", tc.rules), json.RawMessage(submitNotice))
		if err != nil || r.IsError || len(*sent) == 0 {
			t.Fatalf("%s: %+v %v", tc.name, r, err)
		}
		var got []json.RawMessage
		if raw := (*sent)[len(*sent)-1]["connections"]; raw != nil {
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(tc.name, err)
			}
		}
		if !slices.EqualFunc(got, tc.named, func(raw json.RawMessage, g tool.GrantTools) bool { return string(raw) == string(g.Connection) }) {
			t.Errorf("%s: KIFF got %s", tc.name, got)
		}
		if !strings.Contains(r.Text, tc.says) || strings.Contains(r.Text, tc.never) {
			t.Errorf("%s: want %q and never %q in: %s", tc.name, tc.says, tc.never, r.Text)
		}
	}
}
