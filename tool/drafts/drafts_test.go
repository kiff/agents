package drafts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	tooldrafts "github.com/kiff/agents/tool/drafts"
)

// The model reads the draft's id, agent and status; the claim secret KIFF
// sent goes to the store. KIFF's refusal is a result the model can read.
func TestSubmit(t *testing.T) {
	refuse := false
	var body, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, r.ContentLength)
		r.Body.Read(b)
		body, auth = string(b), r.Header.Get("Authorization")
		if refuse {
			w.WriteHeader(400)
			w.Write([]byte(`{"error":"card 0: at least one grant is required"}`))
			return
		}
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_1","agent_id":"agt_refunds","status":"draft","version":"v1","claim_secret":"kiff_claim_s3cret"}`))
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, nil)}, "t1", "kiff_key_setup")
	tl.CheckGrants(lists{all: []tool.GrantTools{{ID: "g1", Vendor: "Stripe", Status: "failed", Names: []string{"read_charge"}}, {ID: "g2", Vendor: "Stripe", Status: "connected", Names: []string{"read_charge"}}}})
	shown := chat("rules-1", runs("read_charge"))
	r, err := tl.Call(shown, json.RawMessage(submitted("agt_refunds", "Refunds")))
	if err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if strings.Contains(r.Text, "kiff_claim") || !strings.HasPrefix(r.Text, `{"id":"drf_1","agent_id":"agt_refunds","status":"draft"}`) {
		t.Fatalf("the model read %s", r.Text)
	}
	if auth != "Bearer kiff_key_setup" || body != `{"actions":[{"tool":"read_charge","action":"read_charge"}],"agent_id":"agt_refunds","label":"Refunds","rules":[{"each_call":"runs","tool":"read_charge"}],"waits_for_start":true}` {
		t.Fatalf("sent %s with %q", body, auth)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Secret != "kiff_claim_s3cret" || rec.Label != "Refunds" || rec.Requester != nil {
		t.Fatalf("kept %+v", rec)
	}
	// Who the run was for is kept, from the runner's mark, never the model's
	// input: a requester in the input is refused as an unknown field.
	asked := run.WithRequester(shown, run.Requester{Kind: run.ByMember, ID: "user_owner"})
	if r, err := tl.Call(asked, json.RawMessage(submitted("agt_refunds", "Refunds"))); err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Requester == nil || *rec.Requester != (drafts.Requester{Kind: "member", ID: "user_owner"}) {
		t.Fatalf("the requester kept: %+v", rec.Requester)
	}
	if r, _ := tl.Call(shown, json.RawMessage(strings.Replace(submitted("agt_refunds", "Refunds"), `"label"`, `"requester":{"kind":"member","id":"user_other"},"label"`, 1))); !r.IsError {
		t.Fatalf("a requester the model named was taken: %+v", r)
	}
	// The label is kept trimmed, and at most 100 characters: a longer one
	// doesn't fail the submit.
	long := strings.Repeat("é", 4000)
	if r, err := tl.Call(asked, json.RawMessage(submitted("agt_refunds", "  "+long+"  "))); err != nil || r.IsError {
		t.Fatalf("a long label: %+v %v", r, err)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Label != strings.Repeat("é", 100) {
		t.Fatalf("the long label kept: %d characters", len([]rune(rec.Label)))
	}
	if r, err := tl.Call(asked, json.RawMessage(submitted("agt_refunds", "  Refunds  "))); err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Label != "Refunds" {
		t.Fatalf("the label kept untrimmed: %q", rec.Label)
	}
	// A mark that isn't a valid requester is kept as none.
	bad := run.WithRequester(shown, run.Requester{Kind: "someone", ID: "x"})
	if r, err := tl.Call(bad, json.RawMessage(submitted("agt_refunds", "Refunds"))); err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Requester != nil {
		t.Fatalf("an invalid requester was kept: %+v", rec.Requester)
	}
	refuse = true
	r, err = tl.Call(shown, json.RawMessage(submitted("agt_refunds", "Refunds")))
	if err != nil || !r.IsError || !strings.Contains(r.Text, "at least one grant") {
		t.Fatalf("refused: %+v %v", r, err)
	}
	// Any other call is told what to do in its place, and KIFF hears nothing of it: Cards and a draft with none, that an older
	// chat would still write, among them.
	body = ""
	for _, in := range []string{`{"action":"claim","agent_id":"a","notice":"rules-1"}`, `{"action":"submit","notice":"rules-1"}`, `{"action":"submit","agent_id":"a"}`,
		`{"action":"submit","agent_id":"a","notice":"rules-1","secret":"x"}`, `{"action":"submit","agent_id":"a","notice":"rules-1","cards":[{"id":"mine"}]}`,
		`{"action":"submit","agent_id":"a","cards":[],"no_tools":true}`, `{"action":"submit","agent_id":"a","notice":"rules-1","lines":["Reads mail"]}`} {
		if r, err := tl.Call(shown, json.RawMessage(in)); err != nil || !r.IsError || !strings.Contains(r.Text, "submit takes {action: submit, agent_id, label, notice}") || !strings.Contains(r.Text, "show the rules notice first (a taf with no app has rules [])") || body != "" {
			t.Errorf("%s: %+v %v, KIFF got %s", in, r, err, body)
		}
	}
}

// submitted is the draft tool's one call, for the notice chat("rules-1", …) shows.
func submitted(agent, label string) string {
	return `{"action":"submit","agent_id":"` + agent + `","label":"` + label + `","notice":"rules-1"}`
}

// runs are a notice's rules that let each of these tools run.
func runs(tools ...string) string {
	each := make([]string, len(tools))
	for i, name := range tools {
		each[i] = `{"tool":"` + name + `","each_call":"runs"}`
	}
	return "[" + strings.Join(each, ",") + "]"
}

// alreadyWorks is KIFF's refusal of the mark on a taf at work already (kiff-cloud's starts.go errAlreadyWorks).
const alreadyWorks = "waits_for_start is for a new taf: this one is at work already, and a draft never stops it"

// State is what is kept here of each draft the chat's components name: it
// never shows the claim secret, and says when nothing is kept of one.
func TestStateSaysWhatIsKeptOfEachShownDraft(t *testing.T) {
	m := memory.NewDrafts()
	ctx := context.Background()
	_ = m.Put(ctx, "t1", "drf_1", drafts.Record{AgentID: "refunds-a1", Secret: "kiff_claim_s3cret"})
	_ = m.Put(ctx, "t1", "drf_2", drafts.Record{AgentID: "refunds-a1", KeyRef: "kiff/refunds-a1", Claimed: true})
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m}, "t1", "kiff_key_setup")
	text, err := tl.State(ctx, []json.RawMessage{
		json.RawMessage(`{"type":"approval","draft":"drf_1"}`), json.RawMessage(`{"type":"approval","draft":"drf_2"}`), json.RawMessage(`{"type":"approval","draft":"drf_x"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"drf_1, for agent refunds-a1: submitted; not claimed yet", "drf_2, for agent refunds-a1: confirmed by the owner", "drf_x: nothing kept of it here"} {
		if !strings.Contains(text, want) {
			t.Fatalf("State said %q, want %q in it", text, want)
		}
	}
	if strings.Contains(text, "kiff_claim") {
		t.Fatal("State showed a claim secret")
	}
	if text, _ := tl.State(ctx, nil); text != "" {
		t.Fatalf("with no draft shown, State said %q", text)
	}
}

// holds is a fake planque that says which agents it holds a grant for (tool.Granted).
type holds struct {
	agents map[string]bool
	err    error
}

func (h holds) AgentHolds(_ context.Context, agent string) (bool, error) {
	return h.agents[agent], h.err
}

// gives is a planque that says which connections each agent has.
type gives map[string][]tool.GrantTools

func (g gives) AgentHolds(_ context.Context, agent string) (bool, error) {
	return len(g[agent]) > 0, nil
}

func (g gives) AgentGrantTools(_ context.Context, agent string) ([]tool.GrantTools, error) {
	return byName(g[agent]), nil
}

// byName gives each connection its tools as planque sends them, where a test names them alone.
func byName(all []tool.GrantTools) []tool.GrantTools {
	out := slices.Clone(all)
	for i, g := range out {
		if len(g.Tools) > 0 {
			continue
		}
		for _, n := range g.Names {
			out[i].Tools = append(out[i].Tools, tool.GrantTool{Tool: n, Name: n})
		}
	}
	return out
}

// One Coach turn, two drafts 6 s apart: the first under the taf's bare name, which planque holds no grant for, the second
// under the agent its grant names (16 Nov, "row-counter" then "row-counter-szmoih7n"). The first never reaches KIFF, so there
// is one agent and one draft. A grant that waits for its key has its draft; a planque that can't say has none sent.
func TestADraftForAnAgentWithNoGrantIsNotSent(t *testing.T) {
	rows := func(status string) []tool.GrantTools {
		return []tool.GrantTools{{ID: "g1", Vendor: "Google Sheets", Status: status, Names: []string{"read_rows"}}}
	}
	tl, sent := kiffSays(t, lists{}, 201, taken)
	tl.CheckGrants(gives{"row-counter-szmoih7n": rows("connected"), "row-counter-k5j6m5qx": rows("pending")})
	call := func(agent string) tool.Result {
		r, err := tl.Call(chat("rules-1", runs("read_rows")), json.RawMessage(submitted(agent, "Row counter")))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := call("row-counter"); !r.IsError || !strings.Contains(r.Text, `"row-counter"`) || !strings.Contains(r.Text, "grants name") {
		t.Fatalf("a draft for an agent with no grant: %+v", r)
	}
	for i, agent := range []string{"row-counter-szmoih7n", "row-counter-k5j6m5qx"} {
		if r := call(agent); r.IsError || len(*sent) != i+1 || string((*sent)[i]["agent_id"]) != `"`+agent+`"` {
			t.Fatalf("the draft for %s: %+v, KIFF got %v", agent, r, *sent)
		}
	}
	tl.CheckGrants(lists{err: context.DeadlineExceeded})
	if r := call("row-counter-szmoih7n"); !r.IsError || !strings.Contains(r.Text, "Submit it again in a moment") || len(*sent) != 2 {
		t.Fatalf("planque unread: %+v, KIFF got %v", r, *sent)
	}
}

// A taf with no app whose planque can't say so is drafted once it can: nothing goes to KIFF before.
func TestADoorOnlyTafWaitsForPlanquesWord(t *testing.T) {
	tl, sent := kiffSays(t, lists{}, 201, taken)
	tl.CheckGrants(holds{err: context.DeadlineExceeded})
	if r, err := tl.Call(chat("rules-1", `[]`), json.RawMessage(submitted("mail-echo", "Mail echo"))); err != nil || !r.IsError || !strings.Contains(r.Text, "didn't answer") || len(*sent) != 0 {
		t.Fatalf("%+v %v, KIFF got %v", r, err, *sent)
	}
}

// lists is a fake planque that also lists the agent's grants in every state.
type lists struct {
	holds
	all []tool.GrantTools
	err error
}

func (l lists) AgentGrantTools(context.Context, string) ([]tool.GrantTools, error) {
	return byName(l.all), l.err
}

// AgentHolds: a planque listing an agent's grants holds a grant for it.
func (l lists) AgentHolds(context.Context, string) (bool, error) { return true, nil }

// 22 Dec: a taf with Drive and Sheets, both connected, and an approval that named neither. The draft's answer names the
// approval to show, from planque's list, so nothing about it is learned by heart.
func TestADraftsAnswerNamesTheApprovalThatCarriesIt(t *testing.T) {
	conn := func(id, vendor, status string) tool.GrantTools {
		return tool.GrantTools{ID: id, Vendor: vendor, Status: status, Names: []string{"read_" + id}}
	}
	for name, c := range map[string]struct {
		all  []tool.GrantTools
		want string
	}{
		"two apps, both connected": {[]tool.GrantTools{conn("g1", "Google Drive", "connected"), conn("g2", "Google Sheets", "connected")},
			`approval {grant: "g1", draft: "drf_1"}, once. It covers every Card, over all the taf's connections (g1 Google Drive, g2 Google Sheets).`},
		"one app": {[]tool.GrantTools{conn("g1", "Google Drive", "connected")}, `approval {grant: "g1", draft: "drf_1"}, once.`},
		"one still waits": {[]tool.GrantTools{conn("g1", "Google Drive", "connected"), conn("g2", "Google Sheets", "pending")},
			`approval {grant: "g2", draft: "drf_1"}. That connection still waits`},
		"two wait": {[]tool.GrantTools{conn("g1", "Google Drive", "pending"), conn("g2", "Google Sheets", "pending")},
			`(g1 Google Drive, g2 Google Sheets), each once: all but the last with no draft, and the last with draft "drf_1"`},
		"one signed in with no tools asked": {[]tool.GrantTools{conn("g0", "Google Sheets", "listed"), conn("g1", "Google Drive", "connected")}, `approval {grant: "g1", draft: "drf_1"}, once.`},
		"one not signed in to": {[]tool.GrantTools{conn("g1", "Google Drive", "connected"), {ID: "g2", Vendor: "Google Sheets", Status: "pending"}},
			`Not ready for the owner's yes: g2 Google Sheets has no tools yet. Finish its sign-in and set its tools, then show the notice again with a rule for each the job uses, and submit it. If the job does without it, it's ready.` + "\n" +
				`Next, below the rules notice of its Cards: approval {grant: "g1", draft: "drf_1"}, once.`},
	} {
		tl, _ := kiffSays(t, lists{all: c.all}, 201, `{"id":"drf_1","agent_id":"receipts-x","status":"draft","claim_secret":"kiff_claim_s"}`)
		r, err := tl.Call(chat("rules-1", runs("read_g1")), json.RawMessage(submitted("receipts-x", "Receipts")))
		if err != nil || r.IsError {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
		text := r.Text
		// The yes alone makes no taf: Coach hears what does, and that the person reads the job's time, and whose idea it was, before it.
		if c.want != "" && !strings.HasSuffix(text, "A job with a time has it on that approval, once or cron, as its result will, with asked, the owner's own words for it, or suggested where the time is your idea: the owner reads both before they sign. With no time there, it starts nothing by itself, and its result is unscheduled. Once it's approved, show the result with this draft: the taf isn't made before.") {
			t.Errorf("%s: what comes after the yes: %s", name, text)
		}
		if c.want == "" && strings.Contains(text, "approval") || !strings.Contains(text, c.want) || !strings.Contains(text, `"id":"drf_1"`) {
			t.Errorf("%s: %s", name, text)
		}
	}
}

// An improvement's draft revises the Cards its taf runs on now, so its answer never names an approval: the owner confirms
// it when they switch to the new version. KIFF says which it is (revision), whatever connections the taf has.
func TestADraftThatRevisesCardsInForceNamesNoApproval(t *testing.T) {
	g := func(id, vendor, status string) tool.GrantTools {
		return tool.GrantTools{ID: id, Vendor: vendor, Status: status, Names: []string{"read_" + id}}
	}
	const then = "the result, with improves and this draft; with repoints too when it moves a version the owner is trying, never a second version."
	for name, c := range map[string]struct {
		grants lists
		want   string
	}{
		"its app connected": {lists{all: []tool.GrantTools{g("g1", "Google Drive", "connected")}}, "Next: " + then},
		"one more app, still waiting": {lists{all: []tool.GrantTools{g("g1", "Google Drive", "connected"), g("g2", "Google Sheets", "pending")}},
			`Next: the connections that still wait, each with no draft (approval {grant: "g2"} Google Sheets). Once they're connected, show the notice again with a rule for each of their tools the version uses, if it has none, and submit it. Then ` + then},
		"signed out by its vendor": {lists{all: []tool.GrantTools{g("g1", "Google Drive", "needs_reconnect")}}, `(sign_in {grant: "g1"} Google Drive)`},
	} {
		tl, _ := kiffSays(t, c.grants, 201, `{"id":"drf_2","agent_id":"receipts-x","status":"draft","revision":true}`)
		r, err := tl.Call(chat("rules-1", runs("read_g1")), json.RawMessage(submitted("receipts-x", "Receipts")))
		if err != nil || r.IsError {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
		if strings.Contains(r.Text, `draft: "`) || !strings.Contains(r.Text, "it's on no approval here: its owner confirms it when they switch to the new version. ") || !strings.Contains(r.Text, c.want) {
			t.Errorf("%s: %s", name, r.Text)
		}
	}
}

// noApp is a planque that holds no connection for the agent, and says so.
type noApp struct{ lists }

func (noApp) AgentHolds(context.Context, string) (bool, error) { return false, nil }

// A taf with no app is drafted with no Card, and its answer names an approval too: its draft alone, with no connection.
func TestADoorOnlyTafsAnswerNamesItsDraftAlone(t *testing.T) {
	tl, _ := kiffSays(t, lists{}, 201, `{"id":"drf_3","agent_id":"mail-echo","status":"draft","claim_secret":"kiff_claim_s"}`)
	tl.CheckGrants(noApp{})
	r, err := tl.Call(chat("rules-1", `[]`), json.RawMessage(submitted("mail-echo", "Mail echo")))
	if err != nil || r.IsError || !strings.Contains(r.Text, `approval {draft: "drf_3"}, with no grant: this taf has no app. A job with a time has it on that approval`) {
		t.Fatalf("%+v %v", r, err)
	}
}

// One job, one yes: a new taf's draft names each of its connections that waits only for that, in planque's own bytes, and
// one approval, of the draft, is all there is to show. Coach writes nothing of them.
func TestANewTafsDraftNamesItsConnections(t *testing.T) {
	const mail, sheet = `{"grant":"g1","digest":"aa","app":"Outlook","account":"ana@example.com","profile":"","tools":["read_mail"]}`, `{"grant":"g2","digest":"bb","app":"Google Sheets","account":"","profile":"cc","tools":["add_rows"]}`
	waits := func(id, vendor, connection string, names ...string) tool.GrantTools {
		return tool.GrantTools{ID: id, Vendor: vendor, Status: "pending", Names: names, Connection: json.RawMessage(connection)}
	}
	both := []tool.GrantTools{waits("g1", "Outlook", mail, "read_mail"), waits("g2", "Google Sheets", sheet, "add_rows")}
	rules, mailAlone := runs("read_mail", "add_rows"), runs("read_mail")
	for name, c := range map[string]struct {
		all      []tool.GrantTools
		rules    string
		atWork   bool
		sent     []string // the connections of each submit KIFF received
		want     string
		never    string
		refused  bool
		revision bool
	}{
		"two apps signed in": {all: both, rules: rules, sent: []string{"[" + mail + "," + sheet + "]"},
			want: `approval {draft: "drf_1"}, once, with no grant. It agrees to every Card and connects the taf's apps`, never: "each once"},
		"a job with a time says it before the yes": {all: both, rules: rules, sent: []string{"[" + mail + "," + sheet + "]"},
			want: "none of them has an approval of its own. A job with a time has it on that approval, once or cron, as its result will"},
		"a change to a taf at work says no time": {all: both, rules: rules, atWork: true, sent: []string{"[" + mail + "," + sheet + "]", ""}, revision: true,
			want: "This draft revises Cards the taf works under now", never: "A job with a time"},
		"one connected already, one waits": {all: []tool.GrantTools{{ID: "g1", Vendor: "Outlook", Status: "connected", Names: []string{"read_mail"}}, both[1]}, rules: rules,
			sent: []string{"[" + sheet + "]"}, want: `approval {draft: "drf_1"}, once, with no grant`},
		"one not signed in yet": {all: []tool.GrantTools{both[0], {ID: "g2", Vendor: "Google Sheets", Status: "pending"}}, rules: mailAlone,
			sent: []string{"[" + mail + "]"}, want: "Not in it, since the owner hasn't signed in or its tools aren't asked for: g2 Google Sheets."},
		"a tool no rule is for": {all: both, rules: mailAlone, refused: true, sent: []string{"[" + mail + "," + sheet + "]"},
			want: "Google Sheets would connect add_rows too, and no rule is for it. The owner reads and approves the job's connections with its rules: show the notice again with a rule for each, or ask for the connection's tools again without it (tools {grant: \"g2\", tools}), then submit the notice."},
		"a change to a taf at work, with another app waiting": {all: both, rules: mailAlone, atWork: true, sent: []string{"[" + mail + "," + sheet + "]", ""}, revision: true,
			want: "This draft revises Cards the taf works under now", never: "add_rows"},
		"one that can't be read": {all: []tool.GrantTools{both[0], waits("g2", "Google Sheets", `{"tools":"add_rows"}`, "add_rows")}, rules: rules, sent: []string{"[" + mail + "]"},
			want: "This draft doesn't connect g2 Google Sheets: what planque says of it can't be read"},
		"one that names no tool": {all: []tool.GrantTools{both[0], waits("g2", "Google Sheets", `{"grant":"g2","tools":[]}`, "add_rows")}, rules: rules, sent: []string{"[" + mail + "]"},
			want: "This draft doesn't connect g2 Google Sheets: what planque says of it can't be read"},
		"a change to a taf at work": {all: both, rules: rules, atWork: true, sent: []string{"[" + mail + "," + sheet + "]", ""}, revision: true,
			want: "This draft revises Cards the taf works under now", never: "once, with no grant"},
		"no connection waits": {all: []tool.GrantTools{{ID: "g1", Vendor: "Outlook", Status: "connected", Names: []string{"read_mail", "add_rows"}}}, rules: rules,
			sent: []string{""}, want: `approval {grant: "g1", draft: "drf_1"}, once.`},
	} {
		t.Run(name, func(t *testing.T) {
			var sent []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Connections json.RawMessage `json:"connections"`
				}
				_ = json.NewDecoder(r.Body).Decode(&in)
				sent = append(sent, string(in.Connections))
				if c.atWork && len(in.Connections) > 0 {
					w.WriteHeader(409)
					w.Write([]byte(`{"error":"connections_new_taf_only","message":"connections go on a new taf's draft"}`))
					return
				}
				if c.refused { // as KIFF answers a connection's tool that no Card names
					w.WriteHeader(400)
					w.Write([]byte(`{"error":"the connection to Google Sheets would connect add_rows, which no Card of this draft names"}`))
					return
				}
				w.WriteHeader(201)
				if c.revision {
					w.Write([]byte(`{"id":"drf_1","agent_id":"quotes-x","status":"draft","revision":true}`))
					return
				}
				w.Write([]byte(`{"id":"drf_1","agent_id":"quotes-x","status":"draft","claim_secret":"kiff_claim_s"}`))
			}))
			defer srv.Close()
			m := memory.NewDrafts()
			tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, nil)}, "t1", "kiff_key_setup")
			tl.CheckGrants(lists{all: c.all})
			r, err := tl.Call(chat("rules-1", c.rules), json.RawMessage(submitted("quotes-x", "Quotes")))
			if err != nil || r.IsError != c.refused || !strings.Contains(r.Text, c.want) || c.never != "" && strings.Contains(r.Text, c.never) {
				t.Fatalf("%+v %v", r, err)
			}
			if !slices.Equal(sent, c.sent) {
				t.Fatalf("KIFF was sent %q, want %q", sent, c.sent)
			}
		})
	}
}

// Every new taf's draft carries KIFF's mark, whatever it's made of, so none works at the signature. A taf at work already
// has its draft sent again without it, and no other refusal takes the mark off. The model can't choose it.
func TestANewTafsDraftWaitsForItsStart(t *testing.T) {
	var bodies []map[string]any
	var answer func(n int, w http.ResponseWriter)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Errorf("KIFF got no JSON: %v", err)
		}
		bodies = append(bodies, b)
		answer(len(bodies), w)
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, nil)}, "t1", "kiff_key_setup")
	made := func(w http.ResponseWriter) {
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_1","agent_id":"agt_new","status":"draft","claim_secret":"kiff_claim_s3cret"}`))
	}
	refused := func(status int, words string) func(int, http.ResponseWriter) {
		return func(n int, w http.ResponseWriter) {
			if n > 1 {
				made(w)
				return
			}
			w.WriteHeader(status)
			w.Write([]byte(`{"error":"` + words + `"}`))
		}
	}
	tl.CheckGrants(gives{"agt_new": {{ID: "g1", Vendor: "Google Sheets", Status: "connected", Names: []string{"read_rows"}}}})
	for name, c := range map[string]struct{ agent, rules string }{
		"with an app": {"agt_new", runs("read_rows")},
		"with no app": {"agt_echo", `[]`},
	} {
		ctx, in := chat("rules-1", c.rules), submitted(c.agent, "Refunds")
		call := func(a func(int, http.ResponseWriter)) tool.Result {
			t.Helper()
			bodies, answer = nil, a
			r, err := tl.Call(ctx, json.RawMessage(in))
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		if r := call(func(_ int, w http.ResponseWriter) { made(w) }); r.IsError || len(bodies) != 1 || bodies[0]["waits_for_start"] != true {
			t.Errorf("%s: %+v, KIFF got %v", name, r, bodies)
		}
		if r := call(refused(409, alreadyWorks)); r.IsError || len(bodies) != 2 || bodies[1]["waits_for_start"] != nil {
			t.Errorf("%s, at work already: %+v, KIFF got %v", name, r, bodies)
		} else {
			delete(bodies[0], "waits_for_start")
			if !reflect.DeepEqual(bodies[0], bodies[1]) {
				t.Errorf("%s, at work already: sent %v, then %v", name, bodies[0], bodies[1])
			}
		}
		for _, other := range []func(int, http.ResponseWriter){
			refused(409, "this draft replaces one whose taf waits for its Start"),
			refused(400, alreadyWorks),
			refused(503, "whether this taf was started could not be read; try again"),
		} {
			if r := call(other); !r.IsError || len(bodies) != 1 {
				t.Errorf("%s: another refusal: %+v, KIFF got %v", name, r, bodies)
			}
		}
		bodies = nil
		if r, _ := tl.Call(ctx, json.RawMessage(strings.Replace(in, `"label"`, `"waits_for_start":false,"label"`, 1))); !r.IsError || len(bodies) != 0 {
			t.Errorf("%s: the model chose the mark: %+v, KIFF got %v", name, r, bodies)
		}
	}
}
