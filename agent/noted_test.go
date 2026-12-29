package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

// openOf is the call that opens a shop's search for value.
func openOf(id, value string) model.Reply {
	return use(id, "browse_open_4vxj", fmt.Sprintf(`{"url":"https://shop.example/?q=%s"}`, value))
}

// fillOf is the call that types value into a field of the shop's page.
func fillOf(id, value string) model.Reply {
	return use(id, "browse_act_4vxj", fmt.Sprintf(`{"url":"https://shop.example/","steps":[{"fill":"q","value":%q},{"click":"go","submits":false}]}`, value))
}

func marked(t *testing.T, open openTool, act *actTool, want ...string) {
	t.Helper()
	if len(act.marks) != 1 || !maps.Equal(act.marks[0], map[string]string{"q": agent.FromRecords}) {
		t.Errorf("the field is marked %v, want records", act.marks)
	}
	if len(open.marks) != len(want) {
		t.Fatalf("%d opens, want %d", len(open.marks), len(want))
	}
	for i, w := range want {
		if !maps.Equal(open.marks[i], map[string]string{"query:q": w}) {
			t.Errorf("open %d is marked %v, want %s", i, open.marks[i], w)
		}
	}
}

// What a run read stays known as read once its results are cleared from the model's view: a value it noted down from a mail
// and then opens an address with, or types into a field, is the records', as it was while the mail stood there.
func TestAValueNotedDownIsStillTheRecords(t *testing.T) {
	quickPages(t)
	l := mailbox()
	l.all = 15 * 6
	open, act := openTool{&actTool{name: "browse_open_4vxj"}}, &actTool{name: "browse_act_4vxj"}
	replies := looks(l, 6, func(int) []model.Block { return []model.Block{{Kind: model.Text, Text: "Of note: mail_0003."}} })
	m := &script{replies: append(replies, openOf("o1", "mail_0003"), openOf("o2", "a-made-up-word"), fillOf("f1", "mail_0003"), say("Looked."))}
	a := newAgent(m, l, open, act)
	a.MaxCost = 100_000_000
	_, r := start(t, session.KindRun)
	if _, _, err := agent.Run(context.Background(), a, r, nil, "Go.", nil); err != nil {
		t.Fatal(err)
	}
	if view := viewOf(m.reqs[6]); strings.Contains(view, l.record(3)) || !strings.Contains(view, "Of note: mail_0003.") {
		t.Fatal("the mail wasn't cleared, or its note isn't there: nothing is tried")
	}
	marked(t, open, act, agent.FromRecords, agent.FromUnknown)
}

// So it does for a run that paused, whatever its turns kept: a mail that was cleared before the pause, and one past where a
// stored result is cut. The model isn't sent them again, and a second pause keeps them too.
func TestAPausedRunStillKnowsWhatItRead(t *testing.T) {
	quickPages(t)
	for _, c := range []struct {
		name    string
		looks   int
		web     bool
		more    bool
		made    string // what a value that nobody gave is marked, after the pause
		records string // what one from a mail is
	}{
		{"cleared before it", 6, true, false, agent.FromUnknown, agent.FromRecords},
		{"cut at the pause", 1, true, false, agent.FromUnknown, agent.FromRecords},
		{"more than a turn keeps", 40, true, true, agent.FromRecords, agent.FromRecords},
		{"no browser", 6, false, false, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := memory.New()
			rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			l := mailbox()
			l.all = 15 * c.looks
			open, act := openTool{&actTool{name: "browse_open_4vxj"}}, &actTool{name: "browse_act_4vxj"}
			replies := append(looks(l, c.looks, nil), use("h1", "stripe_refund", `{"charge":"ch_big"}`), say("Waiting for you."))
			if c.web {
				replies = append(replies, openOf("o1", "mail_0012"), openOf("o2", "a-made-up-word"), fillOf("f1", "mail_0012"))
			}
			replies = append(replies, use("h2", "stripe_refund", `{"charge":"ch_big"}`), say("Waiting again."))
			m := &script{replies: replies}
			tools := []tool.Tool{l, heldRefund()}
			if c.web {
				tools = append(tools, open, act)
			}
			a := newAgent(m, tools...)
			a.MaxCost, a.MaxTurns = 1_000_000_000, 100
			stored, s := paused(t, store, rec, a)
			// As a store gives it back.
			raw, err := json.Marshal(stored.Paused)
			if err != nil {
				t.Fatal(err)
			}
			stored.Paused = &run.Turn{}
			if err := json.Unmarshal(raw, stored.Paused); err != nil {
				t.Fatal(err)
			}
			if len(raw) > 2<<20 {
				t.Fatalf("the paused turn takes %d bytes", len(raw))
			}
			if stored.Paused.ReadMore != c.more || (len(stored.Paused.Read) > 0) != (c.web && !c.more) {
				t.Fatalf("kept %d results apart, more %t", len(stored.Paused.Read), stored.Paused.ReadMore)
			}
			ctx := context.Background()
			r, err := rec.Resume(ctx, s, stored.ID)
			if err != nil {
				t.Fatal(err)
			}
			went := []agent.ToolResultBody{{CallID: "h1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded re_1", State: "allowed"}}}
			out, _, err := agent.Continue(ctx, a, r, nil, stored, went, nil)
			if err != nil || out.Stop != agent.Paused {
				t.Fatalf("outcome %+v, %v", out, err)
			}
			if strings.Contains(viewOf(m.reqs[c.looks+2]), l.record(12)) {
				t.Fatal("the model was sent the mail again")
			}
			if !c.web {
				return
			}
			marked(t, open, act, c.records, c.made)
			if out.Turn.ReadMore != c.more || len(out.Turn.Read) != len(stored.Paused.Read) {
				t.Fatalf("the second pause keeps %d results apart, more %t; the first kept %d", len(out.Turn.Read), out.Turn.ReadMore, len(stored.Paused.Read))
			}
		})
	}
}

// A turn that's stored before it acts, for a run that a restart carries on, keeps apart what its turns don't hold as it was
// read, once each and with whose session it was read, and nothing that they do.
func TestARunKeepsApartOnlyWhatItsTurnsDont(t *testing.T) {
	quickPages(t)
	page := `{"url":"https://notes.example/me","text":"` + strings.Repeat("carla-weiss ", 1000) + `"}`
	long := &fakeTool{name: "browse_read_4vxj", access: tool.Read, gateway: true, result: tool.Result{Text: page, ReadSession: tool.ReadPerson}}
	m := &script{replies: []model.Reply{
		use("c0", "stripe_get", `{}`),
		use("c1", "browse_read_4vxj", `{"url":"https://notes.example/me"}`),
		use("c2", "stripe_refund", `{"charge":"ch_big"}`),
		say("Waiting for you."),
	}}
	a := newAgent(m, lookupTool(), long, heldRefund())
	var acting run.Turn
	a.Checkpoint = func(_ context.Context, turn run.Turn, _, _ string) error {
		acting = turn
		return nil
	}
	_, r := start(t, session.KindRun)
	out, _, err := agent.Run(context.Background(), a, r, nil, "Go.", nil)
	if err != nil || out.Stop != agent.Paused {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	want := []model.Block{{Kind: model.ToolResult, CallID: "c1", Tool: "browse_read_4vxj", Result: page, ReadSession: tool.ReadPerson}}
	for at, got := range map[string][]model.Block{"stored before it acts": acting.Read, "paused": out.Turn.Read} {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %d results kept apart, want the long page alone", at, len(got))
		}
	}
}
