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
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	tooldrafts "github.com/kiff/agents/tool/drafts"
)

const agreed = `[{"tool":"refund_charge","each_call":"runs","asked":"Refund customers","limits":[{"of":"sum(amount)","most":5000,"currency":"EUR","window":"each","past":"asks","suggested":true},{"of":"sum(amount)","most":20000,"currency":"EUR","window":"calendar_day","past":"refused","asked":"never over two hundred a day","with":[{"tool":"read_charge"}]}]},{"tool":"read_charge","each_call":"runs","suggested":true}]`

// waits is KIFF's mark on a new taf's draft.
const waits = "waits_for_start"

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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&in)
		sent = append(sent, in)
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, nil)}, "t1", "k")
	tl.CheckGrants(grants)
	return tl, &sent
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

// A new taf's draft waits for its person's Start, from a notice too, with the connections its one approval makes. Of a taf at
// work KIFF refuses both, each by its own reason and in either order: the draft goes again without what was refused and the
// same in all else. Any other refusal is the model's to read, once.
func TestANoticesDraftWaitsForItsStart(t *testing.T) {
	const working, connected = "waits_for_start is for a new taf: this one is at work already, and a draft never stops it", "connections are for a new taf"
	apps := lists{all: []tool.GrantTools{stripe.all[0]}}
	apps.all[0].Connection = json.RawMessage(`{"id":"grt_K3f9x","tools":["refund_charge_k3f9","read_charge_k3f9"]}`)
	for _, tc := range []struct {
		name    string
		grants  lists
		refuses []string // what KIFF refuses while the draft carries it, first to last
		status  int
		sent    []string // what each draft sent carried
		isError bool
	}{
		{"a new taf", stripe, nil, 0, []string{waits}, false},
		{"a new taf with its app", apps, nil, 0, []string{waits + " connections"}, false},
		{"a taf at work", stripe, []string{waits}, 409, []string{waits, ""}, false},
		{"at work, its app refused first", apps, []string{"connections", waits}, 409, []string{waits + " connections", waits, ""}, false},
		{"at work, its Start refused first", apps, []string{waits, "connections"}, 409, []string{waits + " connections", "connections", ""}, false},
		{"another conflict", stripe, []string{"rules"}, 409, []string{waits}, true},
		{"the same words, no conflict", stripe, []string{waits}, 400, []string{waits}, true},
	} {
		var sent, rest []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			in := map[string]json.RawMessage{}
			_ = json.NewDecoder(r.Body).Decode(&in)
			var carries []string
			for _, k := range []string{waits, "connections"} {
				if in[k] != nil {
					carries = append(carries, k)
				}
			}
			if in[waits] != nil && string(in[waits]) != "true" {
				t.Errorf("%s: the mark is %s", tc.name, in[waits])
			}
			sent = append(sent, strings.Join(carries, " "))
			refused := ""
			for _, k := range tc.refuses {
				if in[k] != nil && refused == "" {
					refused = k
				}
			}
			delete(in, waits)
			delete(in, "connections")
			left, _ := json.Marshal(in)
			rest = append(rest, string(left))
			switch refused {
			case "":
				w.WriteHeader(201)
				w.Write([]byte(taken))
			case waits:
				w.WriteHeader(tc.status)
				w.Write([]byte(`{"error":"` + working + `"}`))
			case "connections":
				w.WriteHeader(tc.status)
				w.Write([]byte(`{"error":"connections_new_taf_only","message":"` + connected + `"}`))
			default:
				w.WriteHeader(tc.status)
				w.Write([]byte(`{"error":"another draft of this taf waits"}`))
			}
		}))
		m := memory.NewDrafts()
		tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, nil)}, "t1", "k")
		tl.CheckGrants(tc.grants)
		r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
		srv.Close()
		if err != nil || r.IsError != tc.isError || !slices.Equal(sent, tc.sent) {
			t.Errorf("%s: %+v %v, KIFF got %q", tc.name, r, err, sent)
		}
		if len(slices.Compact(rest)) != 1 {
			t.Errorf("%s: the draft changed on its way: %q", tc.name, rest)
		}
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
	if r, _ := tl.Call(chat("rules-1", agreed), json.RawMessage(`{"action":"submit","agent_id":"refunds","notice":"rules-1","cards":[{"id":"mine"}]}`)); !r.IsError || !strings.Contains(r.Text, "submit takes {action: submit, agent_id, label, notice}") {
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
		r, err := buys.Call(chat("rules-1", `[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","ways":["card_on_page"],"categories":["stationery_stores_office_and_school_supply_stores"]},"limits":[{"of":"sum(total)","most":3000,"currency":"EUR","window":"each","past":"asks"},{"of":"sum(total)","most":20000,"currency":"EUR","window":"rolling_30d","past":"asks"}]}]`), json.RawMessage(submitNotice))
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

// What a change leaves out of a taf's rules reaches the model, by tool and figure, whatever else KIFF says of the draft; and
// nothing is said where it leaves nothing out.
func TestWhatAChangeLeavesOutIsSaidBeforeAnyApproval(t *testing.T) {
	const left = `"left_out":[{"action":"refund_charge_k3f9","limit":{"of":"sum(amount)","most":10000,"currency":"EUR","window":"each","past":"asks"},"beside":["deposit_k3f9"]},{"action":"read_charge_k3f9","each_call":"runs"},{"action":"list_mails_a1b2"}]`
	for name, kiff := range map[string]string{
		"as agreed":              strings.Replace(taken, `"holds"`, left+`,"holds"`, 1),
		"with one that will ask": strings.Replace(strings.Replace(taken, `"holds"`, left+`,"holds"`, 1), `"refund_charge_k3f9","each_call":"runs"`, `"refund_charge_k3f9","each_call":"asks"`, 1),
	} {
		tl, _ := kiffSays(t, stripe, 201, kiff)
		r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
		said, next := strings.Index(r.Text, "left_out is what this taf has today"), max(strings.Index(r.Text, "approval {"), strings.Index(r.Text, "KIFF asks the owner before"))
		if err != nil || r.IsError || !strings.Contains(r.Text, left) || said < 0 || next < said {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
	tl, _ := kiffSays(t, stripe, 201, taken)
	if r, _ := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice)); strings.Contains(r.Text, "left_out") {
		t.Errorf("nothing left out: %s", r.Text)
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

// A tool that KIFF doesn't know is one whose connection comes first: its rule stands, and nobody is asked about it again. The
// rules KIFF can't hold as they're agreed are for the owner still.
func TestAToolKIFFDoesntKnowWaitsForItsConnection(t *testing.T) {
	const unknown = `{"tool":"refund_charge","field":"tool","why":"KIFF has no such tool on this account; connect its app first"}`
	const other = `{"tool":"read_charge","field":"wait","why":"nothing waits"}`
	for problems, c := range map[string]struct{ says, not []string }{
		unknown:               {[]string{"the rule stands as the owner agreed it", "so that comes first", `Then submit notice "rules-1" again as it is.`}, []string{"Agree each"}},
		unknown + "," + other: {[]string{"the rule stands as the owner agreed it", "Agree each of the others with the owner", `notice "rules-1" again under the same id`}, []string{"as it is"}},
		other:                 {[]string{"Agree each with the owner as KIFF can hold it"}, []string{"comes first", "as it is"}},
	} {
		tl, _ := kiffSays(t, stripe, 422, `{"error":"rules_not_held","message":"KIFF can't hold every rule as it was agreed","problems":[`+problems+`]}`)
		r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
		if err != nil || !r.IsError || !strings.Contains(r.Text, "Nothing was drafted") {
			t.Fatalf("%+v %v", r, err)
		}
		for _, w := range c.says {
			if !strings.Contains(r.Text, w) {
				t.Errorf("%s: %q isn't said in %s", problems, w, r.Text)
			}
		}
		for _, w := range c.not {
			if strings.Contains(r.Text, w) {
				t.Errorf("%s: %q is said in %s", problems, w, r.Text)
			}
		}
	}
}

// KIFF takes one rule for each tool. Two for the same one, by two of its names, are told apart from a tool it doesn't know, here,
// before KIFF is asked: the owner's agreement goes in one rule.
func TestOneToolHasOneRule(t *testing.T) {
	tl, sent := kiffSays(t, stripe, 201, taken)
	r, err := tl.Call(chat("rules-1", `[{"tool":"refund_charge","each_call":"runs"},{"tool":"refund_charge_k3f9","each_call":"asks"}]`), json.RawMessage(submitNotice))
	if err != nil || !r.IsError || !strings.Contains(r.Text, "one tool, and it has one rule") || !strings.Contains(r.Text, "refund_charge_k3f9") || len(*sent) != 0 {
		t.Fatalf("%+v %v, KIFF got %v", r, err, *sent)
	}
}

// A rule for a tool that no connection of the taf gives: what to do goes by planque's own state of each connection, and an
// owner who chose a connection that can't be used hears of it before another is asked for.
func TestARuleWithNoToolSaysWhatComesFirst(t *testing.T) {
	const tell = "tell them it can't be used"
	conn := func(id, status string, names ...string) tool.GrantTools {
		return tool.GrantTools{ID: id, Vendor: "Stripe", Status: status, Names: names}
	}
	for name, c := range map[string]struct {
		all       []tool.GrantTools
		says, not []string
	}{
		"nothing is connected":     {nil, []string{`planque holds no connection for agent "refunds"`, "the app's connection comes first", tell}, []string{"These have no tools yet", "Its tools are"}},
		"its connection failed":    {[]tool.GrantTools{conn("g1", "failed", "refund_charge")}, []string{"These won't connect as they are: g1 Stripe (failed)", tell}, []string{"These have no tools yet", "Its tools are"}},
		"its sign-in is waited on": {[]tool.GrantTools{conn("g1", "pending")}, []string{"These have no tools yet: g1 Stripe", "it stands as agreed", "submit the same notice again"}, []string{tell, "Its tools are"}},
		"another name for it":      {[]tool.GrantTools{conn("g1", "connected", "create_refund")}, []string{"Its tools are create_refund", "with planque's name for it"}, []string{tell, "These have no tools yet"}},
	} {
		tl, sent := kiffSays(t, lists{all: c.all}, 201, taken)
		r, err := tl.Call(chat("rules-1", `[{"tool":"refund_charge","each_call":"runs"}]`), json.RawMessage(submitNotice))
		if err != nil || !r.IsError || !strings.Contains(r.Text, `gives it "refund_charge"`) || len(*sent) != 0 {
			t.Fatalf("%s: %+v %v, KIFF got %v", name, r, err, *sent)
		}
		for _, w := range c.says {
			if !strings.Contains(r.Text, w) {
				t.Errorf("%s: %q isn't said in %s", name, w, r.Text)
			}
		}
		for _, w := range c.not {
			if strings.Contains(r.Text, w) {
				t.Errorf("%s: %q is said in %s", name, w, r.Text)
			}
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
			if err != nil || !r.IsError || !strings.Contains(r.Text, `"send_mail", "send_email_cccc"`) || !strings.Contains(r.Text, "send_email_aaaa") || len(*sent) != 0 {
				t.Errorf("%s: %+v %v", rules, r, err)
			}
			continue
		}
		if err != nil || r.IsError || len(*sent) != 1 || string((*sent)[0]["actions"]) != want {
			t.Errorf("%s: %+v %v\n sent %v", rules, r, err, *sent)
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

// A submit that names its notice waits for the turn's other calls, the notice among them; one that names none is refused by itself.
func TestADraftFromANoticeSaysItReadsOne(t *testing.T) {
	for input, reads := range map[string]bool{`{"action":"submit","notice":"rules"}`: true, `{"action":"submit","cards":[]}`: false, `{"notice":""}`: false, `[`: false} {
		if got := (&tooldrafts.Tool{}).ReadsNotice(json.RawMessage(input)); got != reads {
			t.Errorf("%s: %v", input, got)
		}
	}
}
