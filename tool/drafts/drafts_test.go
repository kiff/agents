package drafts_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/drafts/kiffapi/kiffapitest"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	tooldrafts "github.com/kiff/agents/tool/drafts"
	"github.com/kiff/cloud/contract"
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
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"agt_refunds","label":"Refunds","cards":[{"id":"c1"}]}`))
	if err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if strings.Contains(r.Text, "kiff_claim") || r.Text != `{"id":"drf_1","agent_id":"agt_refunds","status":"draft"}` {
		t.Fatalf("the model read %s", r.Text)
	}
	// What KIFF takes goes as the Card type writes it (contract.Card, the shape KIFF decodes): each Card's id and the rest.
	if auth != "Bearer kiff_key_setup" || body != `{"agent_id":"agt_refunds","cards":[{"id":"c1","subject":"","grants":null,"aggregates":null}],"label":"Refunds"}` {
		t.Fatalf("sent %s with %q", body, auth)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Secret != "kiff_claim_s3cret" || rec.Label != "Refunds" || rec.Requester != nil {
		t.Fatalf("kept %+v", rec)
	}
	// Who the run was for is kept, from the runner's mark, never the model's
	// input: a requester in the input is refused as an unknown field.
	asked := run.WithRequester(context.Background(), run.Requester{Kind: run.ByMember, ID: "user_owner"})
	if r, err := tl.Call(asked, json.RawMessage(`{"action":"submit","agent_id":"agt_refunds","label":"Refunds","cards":[{"id":"c1"}]}`)); err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Requester == nil || *rec.Requester != (drafts.Requester{Kind: "member", ID: "user_owner"}) {
		t.Fatalf("the requester kept: %+v", rec.Requester)
	}
	if r, _ := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"agt_refunds","label":"Refunds","cards":[{"id":"c1"}],"requester":{"kind":"member","id":"user_other"}}`)); !r.IsError {
		t.Fatalf("a requester the model named was taken: %+v", r)
	}
	// The label is kept trimmed, and at most 100 characters: a longer one
	// doesn't fail the submit.
	long := strings.Repeat("é", 4000)
	if r, err := tl.Call(asked, json.RawMessage(`{"action":"submit","agent_id":"agt_refunds","label":"  `+long+`  ","cards":[{"id":"c1"}]}`)); err != nil || r.IsError {
		t.Fatalf("a long label: %+v %v", r, err)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Label != strings.Repeat("é", 100) {
		t.Fatalf("the long label kept: %d characters", len([]rune(rec.Label)))
	}
	if r, err := tl.Call(asked, json.RawMessage(`{"action":"submit","agent_id":"agt_refunds","label":"  Refunds  ","cards":[{"id":"c1"}]}`)); err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Label != "Refunds" {
		t.Fatalf("the label kept untrimmed: %q", rec.Label)
	}
	// A mark that isn't a valid requester is kept as none.
	bad := run.WithRequester(context.Background(), run.Requester{Kind: "someone", ID: "x"})
	if r, err := tl.Call(bad, json.RawMessage(`{"action":"submit","agent_id":"agt_refunds","label":"Refunds","cards":[{"id":"c1"}]}`)); err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_1"); rec.Requester != nil {
		t.Fatalf("an invalid requester was kept: %+v", rec.Requester)
	}
	refuse = true
	r, err = tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"agt_x","label":"X","cards":[{}]}`))
	if err != nil || !r.IsError || !strings.Contains(r.Text, "at least one grant") {
		t.Fatalf("refused: %+v %v", r, err)
	}
	for _, in := range []string{`{"action":"claim","agent_id":"a","cards":[]}`, `{"action":"submit","cards":[]}`, `{"action":"submit","agent_id":"a","cards":{}}`, `{"action":"submit","agent_id":"a","cards":[],"secret":"x"}`,
		`{"action":"submit","agent_id":"a","cards":[1]}`} {
		if r, _ := tl.Call(context.Background(), json.RawMessage(in)); !r.IsError {
			t.Errorf("%s was accepted", in)
		}
	}
}

// A draft always names its taf, since the card its owner approves is headed by that name: one without it never reaches
// KIFF, whichever way the draft is written, and what else is missing is said in the same answer.
func TestADraftNamesItsTaf(t *testing.T) {
	sent := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent++
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	const agent, name, notice = "agent_id, ", "label, ", "notice, "
	for in, lacks := range map[string][]string{
		`{"action":"submit","agent_id":"refunds","notice":"rules-1"}`:                                {name},
		`{"action":"submit","agent_id":"refunds","label":" \n","notice":"rules-1"}`:                  {name},
		`{"action":"submit","agent_id":"refunds","cards":[{"id":"c","grants":[{"action":"look"}]}]}`: {name},
		`{"action":"submit","agent_id":"refunds","no_tools":true,"cards":[]}`:                        {name},
		`{"action":"submit","notice":"rules-1"}`:                                                     {agent, name},
		`{"action":"submit"}`:                                                                        {agent, name, notice},
		`{"action":"submit","agent_id":"refunds","label":"Refunds"}`:                                 {notice},
		`{"action":"submit","label":"Refunds","cards":[{"id":"c","grants":[{"action":"look"}]}]}`:    {agent},
	} {
		r, err := tl.Call(context.Background(), json.RawMessage(in))
		if err != nil || !r.IsError {
			t.Errorf("%s: %+v %v", in, r, err)
			continue
		}
		for _, f := range []string{agent, name, notice} {
			if want := slices.Contains(lacks, f); strings.Contains(r.Text, f) != want {
				t.Errorf("%s: %q says %q: %t, want %t", in, r.Text, f, !want, want)
			}
		}
	}
	if sent != 0 {
		t.Errorf("KIFF was sent %d drafts", sent)
	}
	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(tl.Spec().InputSchema, &schema); err != nil || !slices.Contains(schema.Required, "label") {
		t.Errorf("the tool asks for %v, %v", schema.Required, err)
	}
}

// kiffCards answers drafts as KIFF's draftCards does: a Card whose id the
// draft's agent holds is revised, a new id is a new Card, and any other
// existing id is refused (409), naming the first such Card by its place.
// held is each existing Card's id and its agent; sent is every body.
func kiffCards(t *testing.T, held map[string]string, sent *[]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			AgentID string `json:"agent_id"`
			Cards   []struct {
				ID string `json:"id"`
			} `json:"cards"`
		}
		b := make([]byte, r.ContentLength)
		r.Body.Read(b)
		*sent = append(*sent, string(b))
		if err := json.Unmarshal(b, &in); err != nil {
			t.Errorf("KIFF got %s: %v", b, err)
		}
		revision := false
		for i, c := range in.Cards {
			agent, ok := held[c.ID]
			if ok && agent != in.AgentID {
				w.WriteHeader(http.StatusConflict)
				w.Write([]byte(`{"error":"card ` + strconv.Itoa(i) + `: a Card with this id exists, and it isn't this agent's alone and in force"}`))
				return
			}
		}
		for _, agent := range held {
			revision = revision || agent == in.AgentID
		}
		w.WriteHeader(201)
		if revision {
			w.Write([]byte(`{"id":"drf_r","agent_id":"` + in.AgentID + `","status":"draft","revision":true}`))
			return
		}
		w.Write([]byte(`{"id":"drf_n","agent_id":"` + in.AgentID + `","status":"draft","claim_secret":"kiff_claim_s3cret"}`))
	}))
}

// A Card the agent holds goes by its own id, so an improvement revises it
// (kiff/agents#359's review). Only a Card KIFF refuses as one the agent
// doesn't hold goes again, under the agent's name: once each, in the same
// call, and the model reads that it is a new Card.
func TestADraftRenamesOnlyTheCardsKIFFRefused(t *testing.T) {
	held := map[string]string{"reads": "agt_refunds", "c1": "agt_old", "writes": "agt_old", "agt_new-taken": "agt_old"}
	var sent []string
	srv := kiffCards(t, held, &sent)
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	submit := func(agent, cards string) tool.Result {
		t.Helper()
		sent = nil
		r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"`+agent+`","label":"Refunds","cards":`+cards+`}`))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// An improvement for an agent holding "reads" that names "reads" keeps "reads": KIFF revises it.
	r := submit("agt_refunds", `[{"id":"reads","subject":"agt_refunds","aggregates":[{"quantity":"count","limit":20,"window":"rolling_7d"}]}]`)
	if r.IsError || !strings.HasPrefix(r.Text, `{"id":"drf_r","agent_id":"agt_refunds","status":"draft","revision":true}`+"\n") || strings.Contains(r.Text, "a new Card") ||
		!slices.Equal(sent, []string{asSent(t, "agt_refunds", `[{"id":"reads","subject":"agt_refunds","aggregates":[{"quantity":"count","limit":20,"window":"rolling_7d"}]}]`)}) {
		t.Fatalf("the revision: %+v, sent %q", r, sent)
	}

	// The same improvement adding "writes", another agent's: "reads" stays, and only "writes" goes under the agent's name.
	r = submit("agt_refunds", `[{"id":"reads"},{"id":"writes"}]`)
	if r.IsError || !slices.Equal(sent, []string{
		asSent(t, "agt_refunds", `[{"id":"reads"},{"id":"writes"}]`),
		asSent(t, "agt_refunds", `[{"id":"reads"},{"id":"agt_refunds-writes"}]`),
	}) {
		t.Fatalf("the revision with a new Card: %+v, sent %q", r, sent)
	}
	if !strings.HasPrefix(r.Text, `{"id":"drf_r",`) || !strings.Contains(r.Text, `the id "writes" that this agent doesn't hold alone and in force`) ||
		!strings.Contains(r.Text, "(agt_refunds-…): a new Card, not a revision") || strings.Contains(r.Text, `"reads"`) {
		t.Fatalf("the model read %s", r.Text)
	}

	// A new taf whose two ids are another agent's: each goes again under its name, one KIFF answer each, no turn.
	r = submit("agt_new", `[{"id":"c1","grants":[{"action":"list_inboxes"}]},{"id":"writes"}]`)
	if r.IsError || len(sent) != 3 || sent[2] != asSent(t, "agt_new", `[{"id":"agt_new-c1","grants":[{"action":"list_inboxes"}]},{"id":"agt_new-writes"}]`) ||
		!strings.Contains(r.Text, `the id "c1", "writes" that`) || strings.Contains(r.Text, "kiff_claim") {
		t.Fatalf("the new taf: %+v, sent %q", r, sent)
	}
	if rec, _ := m.Get(context.Background(), "t1", "drf_n"); rec.Secret != "kiff_claim_s3cret" || rec.AgentID != "agt_new" {
		t.Fatalf("kept %+v", rec)
	}

	// A refused id already under the agent's name has nowhere else to go: KIFF's words reach the model, after one answer.
	r = submit("agt_new", `[{"id":"agt_new-taken"}]`)
	if !r.IsError || len(sent) != 1 || r.Text != "KIFF answered 409: card 0: a Card with this id exists, and it isn't this agent's alone and in force" {
		t.Fatalf("the refused own id: %+v, sent %q", r, sent)
	}
}

// State is what is kept here of each draft the chat's components name: it
// never shows the claim secret, and says when nothing is kept of one.
func TestStateSaysWhatIsKeptOfEachShownDraft(t *testing.T) {
	m := memory.NewDrafts()
	ctx := context.Background()
	_ = m.Put(ctx, "t1", "drf_1", drafts.Record{AgentID: "refunds-a1", Secret: "kiff_claim_s3cret"})
	_ = m.Put(ctx, "t1", "drf_2", drafts.Record{AgentID: "refunds-a1", KeyRef: "kiff/refunds-a1", Claimed: true})
	_ = m.Put(ctx, "t1", "drf_3", drafts.Record{AgentID: "refunds-a1", Withdrawn: true})
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m}, "t1", "kiff_key_setup")
	text, err := tl.State(ctx, []json.RawMessage{
		json.RawMessage(`{"type":"approval","draft":"drf_1"}`), json.RawMessage(`{"type":"approval","draft":"drf_2"}`), json.RawMessage(`{"type":"approval","draft":"drf_x"}`),
		json.RawMessage(`{"type":"approval","draft":"drf_3"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"drf_1, for agent refunds-a1: submitted; not claimed yet", "drf_2, for agent refunds-a1: confirmed by the owner", "drf_x: nothing kept of it here",
		"drf_3, for agent refunds-a1: taken back by this agent"} {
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

// One Coach turn, two drafts 6 s apart: the first under the taf's bare name,
// which planque holds no grant for, the second under the agent its grant
// names (16 Nov, "row-counter" then "row-counter-szmoih7n"). The first never
// reaches KIFF, so there is one agent and one draft. An agent with a grant
// in any state (waiting for its key, say) is drafted for as before, and when
// planque can't say, the draft goes too.
func TestADraftForAnAgentWithNoGrantIsNotSent(t *testing.T) {
	var agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AgentID string `json:"agent_id"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		agents = append(agents, body.AgentID)
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_1","agent_id":"` + body.AgentID + `","status":"draft","version":"v1","claim_secret":"kiff_claim_s3cret"}`))
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	newTool := func(g tool.Granted) *tooldrafts.Tool {
		tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
		tl.CheckGrants(g)
		return tl
	}
	draft := func(agent string) json.RawMessage {
		return json.RawMessage(`{"action":"submit","agent_id":"` + agent + `","label":"Row counter","cards":[` +
			`{"id":"reads","grants":[{"action":"read_rows"}]}]}`)
	}
	planque := holds{agents: map[string]bool{"row-counter-szmoih7n": true}}

	tl := newTool(planque)
	r, err := tl.Call(context.Background(), draft("row-counter"))
	if err != nil || !r.IsError || !strings.Contains(r.Text, `"row-counter"`) || !strings.Contains(r.Text, "grant names") {
		t.Fatalf("a draft for an agent with no grant: %+v %v", r, err)
	}
	if r, err := tl.Call(context.Background(), draft("row-counter-szmoih7n")); err != nil || r.IsError {
		t.Fatalf("the draft for the grant's agent: %+v %v", r, err)
	}
	if !slices.Equal(agents, []string{"row-counter-szmoih7n"}) {
		t.Fatalf("KIFF got drafts for %v, want the grant's agent alone", agents)
	}

	// A grant waiting for its key, nothing connected yet: the key sheet signs
	// the key and the Card together, so the draft goes.
	waiting := holds{agents: map[string]bool{"refunds-k5j6m5qx": true}}
	if r, err := newTool(waiting).Call(context.Background(), draft("refunds-k5j6m5qx")); err != nil || r.IsError {
		t.Fatalf("an agent whose grant waits for its key: %+v %v", r, err)
	}
	// planque can't say: the draft goes as before.
	unread := holds{err: context.DeadlineExceeded}
	if r, err := newTool(unread).Call(context.Background(), draft("row-counter")); err != nil || r.IsError {
		t.Fatalf("planque unread: %+v %v", r, err)
	}
	if len(agents) != 3 {
		t.Fatalf("KIFF got %d drafts, want 3", len(agents))
	}
}

// A taf with no app (a door-only taf, such as Mail echo) is drafted as an agent with no Card: no_tools, cards [], for
// an agent planque holds no grant for. KIFF gets no_tools and no Card. A Card with it, an agent planque holds a grant
// for, or a planque that can't say, sends nothing.
func TestADoorOnlyTafIsDraftedWithNoCard(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_1","agent_id":"mail-echo","status":"draft","version":"v1","claim_secret":"kiff_claim_s3cret"}`))
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	newTool := func(g tool.Granted) *tooldrafts.Tool {
		tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
		tl.CheckGrants(g)
		return tl
	}
	none := holds{agents: map[string]bool{"refunds-k5j6m5qx": true}}
	call := func(tl *tooldrafts.Tool, in string) tool.Result {
		r, err := tl.Call(context.Background(), json.RawMessage(in))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := call(newTool(none), `{"action":"submit","agent_id":"mail-echo","label":"Mail echo","no_tools":true,"cards":[]}`); r.IsError || !strings.Contains(r.Text, "drf_1") {
		t.Fatalf("a door-only taf: %+v", r)
	}
	if len(bodies) != 1 || bodies[0]["no_tools"] != true || bodies[0]["agent_id"] != "mail-echo" || len(bodies[0]["cards"].([]any)) != 0 {
		t.Fatalf("KIFF got %v", bodies)
	}
	for name, c := range map[string]struct {
		g    tool.Granted
		in   string
		says string
	}{
		"with a Card":           {none, `{"action":"submit","agent_id":"mail-echo","label":"Mail echo","no_tools":true,"cards":[{"id":"reads","grants":[{"action":"read_rows"}]}]}`, "no_tools is a draft with no Card"},
		"an agent with a grant": {none, `{"action":"submit","agent_id":"refunds-k5j6m5qx","label":"Refunds","no_tools":true,"cards":[]}`, "planque holds a grant for agent"},
		"planque can't say":     {holds{err: context.DeadlineExceeded}, `{"action":"submit","agent_id":"mail-echo","label":"Mail echo","no_tools":true,"cards":[]}`, "didn't answer"},
	} {
		if r := call(newTool(c.g), c.in); !r.IsError || !strings.Contains(r.Text, c.says) {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if len(bodies) != 1 {
		t.Fatalf("KIFF got %d drafts, want the door-only one alone", len(bodies))
	}
	// Without no_tools, an agent planque holds no grant for is refused as before.
	if r := call(newTool(none), `{"action":"submit","agent_id":"mail-echo","label":"Mail echo","cards":[{"id":"reads","grants":[{"action":"read_rows"}]}]}`); !r.IsError {
		t.Fatalf("a Card for an agent with no grant: %+v", r)
	}
	// An older skill's lines on the no_tools path are taken and dropped: KIFF draws a draft's lines, so none is sent.
	n := len(bodies)
	if r := call(newTool(none), `{"action":"submit","agent_id":"mail-echo","label":"Mail echo","no_tools":true,"cards":[],"lines":["Mail echo answers mail"]}`); r.IsError {
		t.Fatalf("a door-only taf with lines: %+v", r)
	}
	if len(bodies) != n+1 {
		t.Fatalf("KIFF got %d drafts, want %d", len(bodies), n+1)
	}
	if _, sent := bodies[n]["lines"]; sent {
		t.Fatalf("lines sent on the no_tools path: %v", bodies[n])
	}
}

// run1Card is the Card a taf that buys at a test shop drafts: each purchase
// asked of the owner, at most 5.00 EUR (500 in minor units) and 3 a day, in
// one merchant category, its total a count.
const run1Card = `{"id":"shop-buys","subject":"agt_shop","domain":"gateway",` +
	`"grants":[{"action":"browse_checkout_vqdf"},{"action":"browse_pay_vqdf","opens":[{"class":"money"}],` +
	`"purchase":{"mode":"ask_each_time","currency":"EUR","per_purchase":500,"purchases_per_day":3,"categories":["stationery_stores_office_and_school_supply_stores"]}}],` +
	`"aggregates":[{"quantity":"count","limit":20,"window":"calendar_day"}]}`

// A Card that grants a browser's pay goes to KIFF exactly as written: no limit
// added, none filled in, and none refused here. What a pay's grant must carry
// (money opened, a purchase rule, no sum on an action that declares no amount)
// is KIFF's to refuse at the draft, in its words, which come back as the
// tool's answer.
func TestAPayCardGoesToKIFFAsWritten(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, r.ContentLength)
		r.Body.Read(b)
		sent = append(sent, string(b))
		if !strings.Contains(string(b), `"purchase"`) {
			w.WriteHeader(400)
			w.Write([]byte(`{"error":"card 0: browse_pay_vqdf pays a checkout, so its grant carries a purchase rule"}`))
			return
		}
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_1","agent_id":"agt_shop","status":"draft","version":"v1","claim_secret":"kiff_claim_s3cret"}`))
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	submit := func(card string) (string, bool) {
		r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"agt_shop","label":"Shop","cards":[`+card+`]}`))
		if err != nil {
			t.Fatal(err)
		}
		return r.Text, r.IsError
	}
	noRule := strings.Replace(run1Card, `,"purchase":{"mode":"ask_each_time","currency":"EUR","per_purchase":500,"purchases_per_day":3,"categories":["stationery_stores_office_and_school_supply_stores"]}`, "", 1)
	for i, card := range []string{
		run1Card,
		noRule,
		strings.Replace(run1Card, `"opens":[{"class":"money"}],`, "", 1),
		strings.Replace(run1Card, `"opens"`, `"per_action_max":[{"quantity":"sum(amount)","max":500}],"opens"`, 1),
		strings.Replace(run1Card, `"quantity":"count"`, `"quantity":"sum(total)"`, 1),
	} {
		submit(card)
		var got struct {
			Cards []json.RawMessage `json:"cards"`
		}
		if len(sent) != i+1 || json.Unmarshal([]byte(sent[i]), &got) != nil || len(got.Cards) != 1 {
			t.Fatalf("card %d didn't reach KIFF: %q", i, sent)
		}
		var want, have any
		_ = json.Unmarshal([]byte(card), &want)
		_ = json.Unmarshal(got.Cards[0], &have)
		if !reflect.DeepEqual(want, have) {
			t.Fatalf("card %d: KIFF got %s, not the Card as written", i, got.Cards[0])
		}
	}
	// KIFF's refusal is the answer, in its words.
	if text, bad := submit(noRule); !bad || !strings.Contains(text, "carries a purchase rule") {
		t.Fatalf("KIFF's refusal not the answer: %v %s", bad, text)
	}
}

// asSent is a draft's body as the tool sends it: the Cards as the model wrote them, read as contract.Card (the shape
// KIFF decodes), under the agent and the tests' label.
func asSent(t *testing.T, agent, cards string) string {
	t.Helper()
	var cs []contract.Card
	if err := json.Unmarshal([]byte(cards), &cs); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{"agent_id": agent, "label": "Refunds", "cards": cs})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// KIFF's own count on a held Card (origin "guard": 10,000 a calendar day, no
// per) reaches KIFF as written, origin included. On 4 Dec this tool refused it
// as an unknown field, since KIFF's Card took it on 3 Dec, five times in one
// Eval, while Coach's skill asked for it.
func TestKIFFsGuardTotalReachesKIFFAsWritten(t *testing.T) {
	var sent []string
	srv := kiffCards(t, map[string]string{}, &sent)
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	card := `[{"id":"refunds","subject":"agt_refunds","domain":"gateway","grants":[{"action":"refund_charge","per_action_max":[{"quantity":"sum(amount)","max":5000}]}],` +
		`"aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}],"on_exceed":"owner"}]`
	r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"agt_refunds","label":"Refunds","cards":`+card+`}`))
	if err != nil || r.IsError {
		t.Fatalf("KIFF's guard total was refused: %+v %v", r, err)
	}
	if len(sent) != 1 || !strings.Contains(sent[0], `"origin":"guard"`) {
		t.Fatalf("KIFF got %q, without the total's origin", sent)
	}
	// The tool no longer asks for it (KIFF adds its own count when it takes
	// the draft: TestTheDraftsToolNeverAsksForKIFFsOwnCount), but one written
	// anyway still goes as written, and KIFF's fill keeps a Card that carries it.
}

// A taf with no app keeps its own items in the person's Activity with tafs cloud's two item Cards (kiff/tafs#3057). It
// has no planque grant, so kiff_draft refused them as a mistyped agent, and Coach confirmed a draft with no Card at all
// (7 Dec, account B: "Coffee filter reminder", whose first run couldn't add its reminder). Item Cards alone go, as Cards
// (never no_tools), with no_tools or without; anything else for an agent with no grant is refused as before.
func TestATafWithNoAppDraftsItsItemCards(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_1","agent_id":"coffee-k3x9","status":"draft","version":"v1","claim_secret":"kiff_claim_s3cret"}`))
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	tl.CheckGrants(holds{agents: map[string]bool{"refunds-k5j6m5qx": true}})
	const write = `{"id":"items-write","on_exceed":"refuse","grants":[{"action":"tafs_create_item"},{"action":"tafs_update_item"}],"aggregates":[{"quantity":"count","limit":500,"window":"calendar_day"}]}`
	const read = `{"id":"items-read","on_exceed":"refuse","grants":[{"action":"tafs_list_items"},{"action":"tafs_read_item"}],"aggregates":[{"quantity":"count","limit":2000,"window":"calendar_day"}]}`
	submit := func(extra, cards string) tool.Result {
		r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"coffee-k3x9","label":"Coffee filter reminder"`+extra+`,"cards":[`+cards+`]}`))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, extra := range []string{"", `,"no_tools":true`} {
		bodies = nil
		if r := submit(extra, write+","+read); r.IsError || !strings.Contains(r.Text, "drf_1") {
			t.Fatalf("item Cards for a taf with no app (%q): %+v", extra, r)
		}
		if len(bodies) != 1 || bodies[0]["no_tools"] == true {
			t.Fatalf("KIFF got %v, want one draft of Cards, never no_tools", bodies)
		}
		cards, _ := bodies[0]["cards"].([]any)
		if len(cards) != 2 || cards[0].(map[string]any)["id"] != "items-write" || cards[1].(map[string]any)["id"] != "items-read" {
			t.Fatalf("KIFF got cards %v, want the two item Cards", cards)
		}
	}
	bodies = nil
	for name, c := range map[string]struct{ extra, cards string }{
		"an item Card beside another":        {"", write + `,{"id":"reads","grants":[{"action":"read_rows"}]}`},
		"an item Card granting another tool": {"", `{"id":"items-write","grants":[{"action":"tafs_create_item"},{"action":"send_email"}]}`},
		"another Card named as an item Card": {"", `{"id":"items-read","grants":[{"action":"read_rows"}]}`},
		"an item Card with no grant":         {"", `{"id":"items-write","grants":[]}`},
		"no_tools with an item Card beside":  {`,"no_tools":true`, read + `,{"id":"reads","grants":[{"action":"read_rows"}]}`},
	} {
		if r := submit(c.extra, c.cards); !r.IsError {
			t.Errorf("%s: sent: %+v", name, r)
		}
	}
	if len(bodies) != 0 {
		t.Fatalf("KIFF got %d drafts, want none", len(bodies))
	}
}

// lists is a fake planque that also lists the agent's grants in every state.
type lists struct {
	holds
	all []tool.GrantTools
	err error
}

func (l lists) AgentGrantTools(context.Context, string) ([]tool.GrantTools, error) {
	return l.all, l.err
}

// AgentHolds: a planque listing an agent's grants holds a grant for it.
func (l lists) AgentHolds(context.Context, string) (bool, error) { return true, nil }

// 12 Dec, the owner's live Chrome session: the setup agent drafted three times
// before the Chrome connection was approved, once naming the vendor's bare
// browse_act, and KIFF refused each as an action not declared, with nothing to
// say why. KIFF knows a connection's tools only once they're set. Its
// refusal now says which actions are on a connection still waiting for the
// owner, and the taf's tools by their real names, from planque's grant states,
// never KIFF's words. A refusal whose Cards name only connected tools, a
// refusal that isn't a 400, and planque that can't be read add nothing.
func TestKIFFsRefusalOfAnUndeclaredActionSaysWhatPlanqueKnows(t *testing.T) {
	status := 400
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(`{"error":"card 0: mandate: invalid: action \"browse_open_1tsw\" is not declared in this domain"}`))
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	call := func(g tool.Granted, cards string) tool.Result {
		tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
		tl.CheckGrants(g)
		r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"agt_chrome","label":"Chrome test","cards":`+cards+`}`))
		if err != nil || !r.IsError {
			t.Fatalf("%s: %+v %v", cards, r, err)
		}
		return r
	}
	pending := []tool.GrantTools{{Status: "pending", Names: []string{"browse_open_1tsw", "browse_read_1tsw", "browse_act_1tsw"}}}
	// The connection waits for the owner: the Card's own names are on it.
	r := call(lists{all: pending}, `[{"id":"c0","grants":[{"action":"browse_open_1tsw"},{"action":"browse_read_1tsw"}]}]`)
	if !strings.HasPrefix(r.Text, "KIFF answered 400: ") || !strings.Contains(r.Text, "browse_open_1tsw, browse_read_1tsw are on a connection that isn't connected yet") ||
		!strings.Contains(r.Text, "So its sign-in comes first, then its tools, and then the Cards") {
		t.Errorf("waiting: %q", r.Text)
	}
	// And it says the model makes up no total: KIFF counts a Card that only reads, and a total KIFF still finds
	// missing is the owner's, to propose for them to change or to ask for (21 Dec, bench 01: Coach read "a mandate with no aggregate bounds nothing" as a
	// figure to ask the person for, on a reads Card).
	if !strings.Contains(r.Text, "then the Cards. Don't make up a total of your own: KIFF adds its own count to a Card that only reads or makes plain changes. "+
		"If KIFF then says a Card bounds nothing, its total is the owner's: propose one in your own words for them to change, or have every call ask them.") {
		t.Errorf("waiting, no total: %q", r.Text)
	}
	// The vendor's bare name, on a waiting connection: the real names, and that it waits.
	r = call(lists{all: pending}, `[{"id":"c1","grants":[{"action":"browse_act"}]}]`)
	if !strings.Contains(r.Text, "browse_act is none of this taf's tools, whose names are browse_open_1tsw, browse_read_1tsw, browse_act_1tsw") ||
		!strings.Contains(r.Text, "One of its connections waits for the owner") {
		t.Errorf("a vendor's name: %q", r.Text)
	}
	// A suffix no grant has, every connection connected: the real names alone.
	connected := []tool.GrantTools{{Status: "connected", Names: []string{"browse_open_hRMP", "browse_read_hRMP"}}}
	r = call(lists{all: connected}, `[{"id":"c0","grants":[{"action":"browse_open_1tsw"},{"action":"browse_read_hRMP"}]}]`)
	if !strings.Contains(r.Text, "browse_open_1tsw is none of this taf's tools, whose names are browse_open_hRMP, browse_read_hRMP") || strings.Contains(r.Text, "waits for the owner") {
		t.Errorf("a suffix no grant has: %q", r.Text)
	}
	// A connection that is ending or failed never reads as waiting for the owner: it won't connect as it is.
	for _, st := range []string{"ending", "failed", "disconnected"} {
		ended := []tool.GrantTools{{Status: st, Names: []string{"browse_open_1tsw"}}, {Status: "connected", Names: []string{"browse_read_hRMP"}}}
		r = call(lists{all: ended}, `[{"id":"c0","grants":[{"action":"browse_open_1tsw"},{"action":"browse_act"}]}]`)
		if !strings.Contains(r.Text, "browse_open_1tsw is on a connection that won't connect as it is ("+st+")") || !strings.Contains(r.Text, "Request that connection again") ||
			!strings.Contains(r.Text, "browse_act is none of this taf's tools") || strings.Contains(r.Text, "waits for the owner") || strings.Contains(r.Text, "connected yet") {
			t.Errorf("%s: %q", st, r.Text)
		}
	}
	// A connection whose sign-in the vendor ended keeps its tools in KIFF: they're known names, and it's never
	// "requested again", nor waiting.
	r = call(lists{all: []tool.GrantTools{{Status: "needs_reconnect", Names: []string{"browse_open_1tsw"}}}}, `[{"id":"c0","grants":[{"action":"browse_open_1tsw"},{"action":"browse_act"}]}]`)
	if strings.Contains(r.Text, "browse_open_1tsw is") || strings.Contains(r.Text, "Request that connection again") || strings.Contains(r.Text, "waits for the owner") ||
		!strings.Contains(r.Text, "browse_act is none of this taf's tools, whose names are browse_open_1tsw") {
		t.Errorf("needs_reconnect: %q", r.Text)
	}
	// Each state on the way still waits: approved, signed in, listed, and connecting (its tools being registered).
	for _, st := range []string{"approved", "signed_in", "listed", "connecting"} {
		r = call(lists{all: []tool.GrantTools{{Status: st, Names: []string{"browse_open_1tsw"}}}}, `[{"id":"c0","grants":[{"action":"browse_open_1tsw"}]}]`)
		if !strings.Contains(r.Text, "isn't connected yet") {
			t.Errorf("%s: %q", st, r.Text)
		}
	}
	// Nothing to add: every action connected, planque can't be read, no lister, or not a 400.
	for name, g := range map[string]tool.Granted{
		"every action connected": lists{all: connected},
		"planque can't be read":  lists{all: pending, err: context.DeadlineExceeded},
		"no lister":              holds{agents: map[string]bool{"agt_chrome": true}},
	} {
		if r := call(g, `[{"id":"c0","grants":[{"action":"browse_open_hRMP"}]}]`); strings.Contains(r.Text, "tools") || strings.Contains(r.Text, "connected yet") {
			t.Errorf("%s: %q", name, r.Text)
		}
	}
	status = 409
	if r := call(lists{all: pending}, `[{"id":"c0","grants":[{"action":"browse_act"}]}]`); strings.Contains(r.Text, "none of this taf's tools") {
		t.Errorf("a 409: %q", r.Text)
	}
}

// The Card's lines: KIFF draws them from the Cards (kiff/cloud#802) and reads none sent, so kiff_draft no longer offers or
// sends them. A conversation still on an older skill may send them: taken and dropped, never refused (the decoder
// refuses unknown fields), and never sent to KIFF.
func TestTheCardsLinesAreDroppedNeverSent(t *testing.T) {
	var sent []string
	srv := kiffCards(t, map[string]string{}, &sent)
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	card := `[{"id":"board","subject":"agt_board","domain":"gateway","grants":[{"action":"get_board_members"}],"aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}],"on_exceed":"owner"}]`
	for _, lines := range []string{`[{"group":"goes_ahead","category":"read","words":"Reads your board's members."}]`, `"read"`, `null`} {
		sent = nil
		r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"agt_board","label":"Board","cards":`+card+`,"lines":`+lines+`}`))
		if err != nil || r.IsError {
			t.Fatalf("a draft sent with lines %s was refused: %+v %v", lines, r, err)
		}
		if len(sent) != 1 || strings.Contains(sent[0], `"lines"`) {
			t.Fatalf("KIFF got %q: lines %s were sent", sent, lines)
		}
	}
	if spec := string(tl.Spec().InputSchema); strings.Contains(spec, `"lines"`) {
		t.Errorf("the tool's input still offers lines: %s", spec)
	}
}

// 22 Dec: a taf with Drive and Sheets, both connected, and an approval that named neither. The draft's answer names the
// approval to show, from planque's list, so nothing about it is learned by heart.
func TestADraftsAnswerNamesTheApprovalThatCarriesIt(t *testing.T) {
	conn := func(id, vendor, status string) tool.GrantTools {
		return tool.GrantTools{ID: id, Vendor: vendor, Status: status, Names: []string{"read_" + id}}
	}
	for name, c := range map[string]struct {
		all  []tool.GrantTools
		err  error
		want string
	}{
		"two apps, both connected": {[]tool.GrantTools{conn("g1", "Google Drive", "connected"), conn("g2", "Google Sheets", "connected")}, nil,
			`approval {grant: "g1", draft: "drf_1"}, once. It covers every Card, over all the taf's connections (g1 Google Drive, g2 Google Sheets).`},
		"one app": {[]tool.GrantTools{conn("g1", "Google Drive", "connected")}, nil, `approval {grant: "g1", draft: "drf_1"}, once.`},
		"one still waits": {[]tool.GrantTools{conn("g1", "Google Drive", "connected"), conn("g2", "Google Sheets", "pending")}, nil,
			`approval {grant: "g2", draft: "drf_1"}. That connection still waits`},
		"two wait": {[]tool.GrantTools{conn("g1", "Google Drive", "pending"), conn("g2", "Google Sheets", "pending")}, nil,
			`(g1 Google Drive, g2 Google Sheets), each once: all but the last with no draft, and the last with draft "drf_1"`},
		"one signed in with no tools asked": {[]tool.GrantTools{conn("g0", "Google Sheets", "listed"), conn("g1", "Google Drive", "connected")}, nil, `approval {grant: "g1", draft: "drf_1"}, once.`},
		"one not signed in to": {[]tool.GrantTools{conn("g1", "Google Drive", "connected"), {ID: "g2", Vendor: "Google Sheets", Status: "pending"}}, nil,
			`Not ready for the owner's yes: g2 Google Sheets has no tools yet. Finish its sign-in and set its tools, then submit this draft again with them on its Cards. If the job does without it, it's ready.` + "\n" +
				`Next, below the rules notice of its Cards: approval {grant: "g1", draft: "drf_1"}, once.`},
		"no app":                {nil, nil, `approval {draft: "drf_1"}, with no grant: this taf has no app.`},
		"none live":             {[]tool.GrantTools{conn("g1", "Google Drive", "disconnected")}, nil, ""},
		"planque can't be read": {nil, errors.New("down"), ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(201)
			w.Write([]byte(`{"id":"drf_1","agent_id":"receipts-x","status":"draft","claim_secret":"kiff_claim_s"}`))
		}))
		m := memory.NewDrafts()
		tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
		tl.CheckGrants(lists{all: c.all, err: c.err})
		r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"receipts-x","label":"Receipts","cards":[{"id":"c0","grants":[{"action":"read_g1"}]}]}`))
		srv.Close()
		if err != nil || r.IsError {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
		text := r.Text
		// The yes alone makes no taf: Coach hears what does, and that the person reads the job's time, and whose idea it was, before it.
		if c.want != "" && !strings.HasSuffix(text, "A job with a time has it on that approval, once or cron, as its result will, with asked, the owner's own words for it, or suggested where the time is your idea: the owner reads both before they sign. at_setup says there whether it works once as soon as it's set up: what they want now runs right after their yes, and nothing runs that the approval doesn't say. With no time there, its result is unscheduled. Once it's approved, show the result with this draft: the taf isn't made before.") {
			t.Errorf("%s: what comes after the yes: %s", name, text)
		}
		if c.want == "" && strings.Contains(text, "approval") || !strings.Contains(text, c.want) || !strings.Contains(text, `"id":"drf_1"`) {
			t.Errorf("%s: %s", name, text)
		}
	}
}

// A taf that reads mail and adds rows to a sheet was drafted whole, and its rules notice left the row out: the yes was
// refused. The draft's answer names the tools its Cards cover, over every connection, so the rules come from the same list.
func TestADraftsAnswerNamesTheToolsItsRulesAnswerFor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_1","agent_id":"leave-x","status":"draft","claim_secret":"kiff_claim_s"}`))
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	tl.CheckGrants(lists{all: []tool.GrantTools{
		{ID: "g1", Vendor: "Outlook", Status: "connected", Names: []string{"query_mail_a1", "send_mail_a1"}},
		{ID: "g2", Vendor: "Google Sheets", Status: "pending", Names: []string{"append_row_b2"}},
		{ID: "g3", Vendor: "Slack", Status: "disconnected", Names: []string{"post_c3"}},
	}})
	r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"leave-x","label":"Leave","cards":[{"id":"c0","grants":[{"action":"QUERY_MAIL_A1"},{"action":"append_row_b2"}]},{"id":"c1","grants":[{"action":"append_row_b2"},{"action":"send_mail_a1"}]}]}`))
	if err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if want := "Its Cards cover append_row_b2, query_mail_a1, send_mail_a1. The rules notice has a rule for each of these that does more than read"; !strings.Contains(r.Text, want) {
		t.Fatalf("the rules' tools: %s", r.Text)
	}
	if strings.Contains(r.Text, "post_c3") {
		t.Fatalf("a connection that's over: %s", r.Text)
	}
}

// An improvement's draft revises the Cards its taf runs on now, so its answer never names an approval: the owner confirms
// it when they switch to the new version. KIFF says which it is (revision), whatever connections the taf has.
func TestADraftThatRevisesCardsInForceNamesNoApproval(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_2","agent_id":"receipts-x","status":"draft","revision":true}`))
	}))
	defer srv.Close()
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
			`Next: the connections that still wait, each with no draft (approval {grant: "g2"} Google Sheets). Once they're connected, submit this draft again if it has no Card for their tools. Then ` + then},
		"signed out by its vendor": {lists{all: []tool.GrantTools{g("g1", "Google Drive", "needs_reconnect")}}, `(sign_in {grant: "g1"} Google Drive)`},
		"planque can't be read":    {lists{err: errors.New("down")}, "Next: " + then},
	} {
		m := memory.NewDrafts()
		tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
		tl.CheckGrants(c.grants)
		r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"receipts-x","label":"Receipts","cards":[{"id":"c0","grants":[{"action":"read_g1"}]}]}`))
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_3","agent_id":"mail-echo","status":"draft","claim_secret":"kiff_claim_s"}`))
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	tl.CheckGrants(noApp{})
	r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"mail-echo","label":"Mail echo","no_tools":true,"cards":[]}`))
	if err != nil || r.IsError || !strings.Contains(r.Text, `approval {draft: "drf_3"}, with no grant: this taf has no app. A job with a time has it on that approval`) {
		t.Fatalf("%+v %v", r, err)
	}
}

// A person said "Continue with it" of an earlier connection, KIFF knew none of its tools, and a new one was asked for with
// no word to them. The refusal asks for that word where a connection can't be used, and nowhere else.
func TestARefusalForAConnectionThatCantBeUsedHasThePersonTold(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"error":"card 0: mandate: invalid: action \"take_payment\" is not declared in this domain"}`))
	}))
	defer srv.Close()
	const told = "tell them it can't be used, and what you do in its place, before you do it"
	for name, c := range map[string]struct {
		all  []tool.GrantTools
		want bool
	}{
		"its connection is gone": {nil, true},
		"its connection failed":  {[]tool.GrantTools{{ID: "g1", Status: "failed", Names: []string{"take_payment"}}}, true},
		"it still waits":         {[]tool.GrantTools{{ID: "g1", Status: "pending", Names: []string{"take_payment"}}}, false},
		"another name for it":    {[]tool.GrantTools{{ID: "g1", Status: "connected", Names: []string{"take_deposit"}}}, false},
	} {
		m := memory.NewDrafts()
		tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
		tl.CheckGrants(lists{all: c.all})
		r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"deposits-x","label":"Deposits","cards":[{"id":"c0","grants":[{"action":"take_payment"}]}]}`))
		if err != nil || !r.IsError || strings.Contains(r.Text, told) != c.want {
			t.Errorf("%s: %+v %v", name, r, err)
		}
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
	const cards = `[{"id":"c0","grants":[{"action":"read_mail"},{"action":"add_rows"}]}]`
	for name, c := range map[string]struct {
		all      []tool.GrantTools
		err      error
		cards    string
		atWork   bool
		oldKIFF  bool     // refuses connections on a change, as KIFF did before a change's yes could connect them
		sent     []string // the connections of each submit KIFF received
		want     string
		never    string
		refused  bool
		revision bool
	}{
		"two apps signed in": {all: both, cards: cards, sent: []string{"[" + mail + "," + sheet + "]"},
			want: `approval {draft: "drf_1"}, once, with no grant. It agrees to every Card and connects the taf's apps`, never: "each once"},
		"a job with a time says it before the yes": {all: both, cards: cards, sent: []string{"[" + mail + "," + sheet + "]"},
			want: "none of them has an approval of its own. A job with a time has it on that approval, once or cron, as its result will"},
		"a change to a taf at work says no time": {all: both, cards: cards, atWork: true, sent: []string{"[" + mail + "," + sheet + "]"}, revision: true,
			want: "This draft revises Cards the taf works under now", never: "A job with a time"},
		"two apps signed in, the rules' tools named": {all: both, cards: cards, sent: []string{"[" + mail + "," + sheet + "]"},
			want: "Its Cards cover add_rows, read_mail. The rules notice has a rule for each of these that does more than read, or the owner's yes is refused.\nNext, below the rules notice"},
		"one connected already, one waits": {all: []tool.GrantTools{{ID: "g1", Vendor: "Outlook", Status: "connected", Names: []string{"read_mail"}}, both[1]}, cards: cards,
			sent: []string{"[" + sheet + "]"}, want: `approval {draft: "drf_1"}, once, with no grant`},
		"one not signed in yet": {all: []tool.GrantTools{both[0], {ID: "g2", Vendor: "Google Sheets", Status: "pending"}}, cards: `[{"id":"c0","grants":[{"action":"read_mail"}]}]`,
			sent: []string{"[" + mail + "]"}, want: "Not in it, since the owner hasn't signed in or its tools aren't asked for: g2 Google Sheets."},
		"a tool no Card names": {all: both, cards: `[{"id":"c0","grants":[{"action":"read_mail"}]}]`, refused: true, sent: []string{"[" + mail + "," + sheet + "]"},
			want: "Google Sheets would connect add_rows too, and no Card names it"},
		"a change to a taf at work, with another app waiting": {all: both, cards: `[{"id":"c0","grants":[{"action":"read_mail"}]}]`, atWork: true, sent: []string{"[" + mail + "," + sheet + "]"}, revision: true,
			want: "This draft revises Cards the taf works under now", never: "add_rows"},
		"planque's list can't be read": {err: errors.New("down"), cards: cards, sent: []string{""}, want: "connects none of them. Submit it again in a moment"},
		"one that can't be read": {all: []tool.GrantTools{both[0], waits("g2", "Google Sheets", `{"tools":"add_rows"}`, "add_rows")}, cards: cards, sent: []string{"[" + mail + "]"},
			want: "This draft doesn't connect g2 Google Sheets: what planque says of it can't be read"},
		"one that names no tool": {all: []tool.GrantTools{both[0], waits("g2", "Google Sheets", `{"grant":"g2","tools":[]}`, "add_rows")}, cards: cards, sent: []string{"[" + mail + "]"},
			want: "This draft doesn't connect g2 Google Sheets: what planque says of it can't be read"},
		"a change's connections refused by a KIFF that takes them on a new taf's alone: its words, and no second draft": {all: both, cards: cards, atWork: true, oldKIFF: true, refused: true,
			sent: []string{"[" + mail + "," + sheet + "]"}, want: "connections go on a new taf's draft"},
		"a change to a taf at work": {all: both, cards: cards, atWork: true, sent: []string{"[" + mail + "," + sheet + "]"}, revision: true,
			want: "the owner's one yes to the new version connects them", never: "each with no draft"},
		"no connection waits": {all: []tool.GrantTools{{ID: "g1", Vendor: "Outlook", Status: "connected", Names: []string{"read_mail", "add_rows"}}}, cards: cards,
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
				if c.oldKIFF && len(in.Connections) > 0 { // a KIFF that took connections on a new taf's draft alone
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
			tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
			tl.CheckGrants(lists{all: c.all, err: c.err})
			r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"quotes-x","label":"Quotes","cards":`+c.cards+`}`))
			if err != nil || r.IsError != c.refused || !strings.Contains(r.Text, c.want) || c.never != "" && strings.Contains(r.Text, c.never) {
				t.Fatalf("%+v %v", r, err)
			}
			if !slices.Equal(sent, c.sent) {
				t.Fatalf("KIFF was sent %q, want %q", sent, c.sent)
			}
		})
	}
}

// The base's draft tool is told the base's words, shorter and naming no device; everything else of it is today's, and every
// other agent's is told what it always was.
func TestTheBasesDraftToolIsToldTheBasesWords(t *testing.T) {
	today := tooldrafts.New(nil, "t1", "k").Spec()
	base := tooldrafts.New(nil, "t1", "k").Base().Spec()
	if today.Description == tooldrafts.BaseDescription || base.Description != tooldrafts.BaseDescription || len(base.Description) >= len(today.Description) {
		t.Fatalf("today's %d characters, the base's %d", len(today.Description), len(base.Description))
	}
	if string(base.InputSchema) != string(today.InputSchema) || base.Name != today.Name {
		t.Error("the base's draft tool takes another input than today's")
	}
	for _, never := range []string{"phone", "Face ID", "door"} {
		if strings.Contains(base.Description, never) {
			t.Errorf("the base's words name %q", never)
		}
	}
}

// The draft tool takes back a draft with its own agent's key, its base as well: so an approval it asked for is withdrawn
// in KIFF as its agent's, and no other key is ever sent for it.
func TestTheDraftToolWithdrawsWithItsOwnKey(t *testing.T) {
	var asked, auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked, auth = append(asked, r.Method+" "+r.URL.Path), append(auth, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
	for _, w := range []interface {
		WithdrawDraft(context.Context, string) error
	}{tl, tl.Base().(*tooldrafts.Tool)} {
		if err := w.WithdrawDraft(context.Background(), "drf_1"); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(asked, []string{"DELETE /v1/me/agent-drafts/drf_1", "DELETE /v1/me/agent-drafts/drf_1"}) || !slices.Equal(auth, []string{"Bearer kiff_key_setup", "Bearer kiff_key_setup"}) {
		t.Errorf("asked %v with %v", asked, auth)
	}
}
