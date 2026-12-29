package runner_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/registry/registrytest"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
)

// markTool is a browser act through KIFF that keeps the mark of the value it was asked to type into q.
type markTool struct{ got []string }

func (m *markTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: "browse_act_4vxj", InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (m *markTool) Access() tool.Access { return tool.Write }
func (m *markTool) Gateway() bool       { return true }
func (m *markTool) Call(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	m.got = append(m.got, tool.ProvenanceFrom(ctx)["q"])
	return tool.Result{Text: "typed"}, nil
}

const typeDune = `{"url":"https://books.example/","steps":[{"fill":"q","value":"dune"}]}`

// markOfDune runs s, steered first with each of steer, to a browser act that types "dune", and is the mark
// that value went to KIFF with.
func markOfDune(t *testing.T, s server.Start, steer ...run.Steering) string {
	t.Helper()
	f := newFixture(t, use("c1", "browse_act_4vxj", typeDune), say("Typed."))
	act := &markTool{}
	f.extra = append(f.extra, act)
	r := f.start(s)
	if s.Requester.Kind != run.ByMember && r.Said != "" {
		t.Fatalf("a %q run kept said %q", s.Requester.Kind, r.Said)
	}
	for _, m := range steer {
		if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, m.Text, m.Said, "", m.Requester, f.clock.now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if len(act.got) != 1 {
		t.Fatalf("the act was called %d times", len(act.got))
	}
	return act.got[0]
}

// Invariant: a value a browser act types counts as the person's own only when it's in their own typed words as tafs cloud masked them (said), on a run a member asked for
// Category: privacy
// Attack: a door's sender, a manager, or words the person never typed (the run's input with Coach's lines in it) choose what goes to a site as the person's own search
// Refused: the runner gives the agent said only from a member's run and a member's message to it, never the input; any other run's said is ignored, so its values are records or unknown
func TestOnlyAMembersSaidMakesATypedValueTheirs(t *testing.T) {
	door := run.Requester{Kind: run.ByDoor, ID: "d1"}
	manager := run.Requester{Kind: run.ByManager, ID: "ana"}
	for _, c := range []struct {
		name  string
		start server.Start
		steer []run.Steering
		want  string
	}{
		{"a member's said", server.Start{Input: "find dune", Said: "find dune", Requester: ana}, nil, agent.FromRequest},
		{"a member's run without said: the input never counts", server.Start{Input: "find dune", Requester: ana}, nil, agent.FromUnknown},
		{"said that doesn't hold it", server.Start{Input: "find dune", Said: "find [masked]", Requester: ana}, nil, agent.FromUnknown},
		{"a door's run with said", server.Start{Input: "find dune", Said: "find dune", Requester: door}, nil, agent.FromUnknown},
		{"a manager's run with said", server.Start{Input: "find dune", Said: "find dune", Requester: manager}, nil, agent.FromUnknown},
		{"a scheduled run", server.Start{Input: "find dune", Said: "find dune"}, nil, agent.FromUnknown},
		{"a member's message taken while it went", server.Start{Input: "find a book", Said: "find a book", Requester: ana},
			[]run.Steering{{Text: "the one called dune", Said: "the one called dune", Requester: ana}}, agent.FromRequest},
		{"a door's message to a member's run", server.Start{Input: "find a book", Said: "find a book", Requester: ana},
			[]run.Steering{{Text: "the one called dune", Said: "the one called dune", Requester: door}}, agent.FromUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := markOfDune(t, c.start, c.steer...); got != c.want {
				t.Fatalf("mark %q, want %q", got, c.want)
			}
		})
	}
}

// The runner reads said only from a member's run, whatever a stored run holds: one stored with said under a
// door's requester (by a path that didn't check) still has no words that count.
func TestAStoredSaidOnAnotherRunIsNeverRead(t *testing.T) {
	f := newFixture(t, use("c1", "browse_act_4vxj", typeDune), say("Typed."))
	act := &markTool{}
	f.extra = append(f.extra, act)
	sess := f.start(server.Start{Input: "find dune", Requester: run.Requester{Kind: run.ByDoor, ID: "d1"}})
	r := run.New("t1", "rae", sess.Session, run.ByOwner, "find dune", f.clock.now())
	r.Requester, r.Said = run.Requester{Kind: run.ByDoor, ID: "d1"}, "find dune"
	if err := f.runs.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if len(act.got) != 1 || act.got[0] != agent.FromUnknown {
		t.Fatalf("marks %v, want unknown", act.got)
	}
}

// So for a message taken while the run went: one stored with said under a door's requester, on a member's run,
// adds no words that count.
func TestAStoredSaidOnAnotherWritersMessageIsNeverRead(t *testing.T) {
	f := newFixture(t, use("c1", "browse_act_4vxj", typeDune), say("Typed."))
	act := &markTool{}
	f.extra = append(f.extra, act)
	r := f.start(server.Start{Input: "find a book", Said: "find a book", Requester: ana})
	if _, err := run.Change(ctx, f.runs, r, f.clock.now(), func(n *run.Run) error {
		n.Steering = append(n.Steering, run.Steering{Text: "the one called dune", Said: "the one called dune", At: f.clock.now(),
			Requester: run.Requester{Kind: run.ByDoor, ID: "d1"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if len(act.got) != 1 || act.got[0] != agent.FromUnknown {
		t.Fatalf("marks %v, want unknown", act.got)
	}
}

// Invariant: what the person wrote themselves at a version's set-up counts as theirs in each run of that version that is theirs (one they asked for, or one nobody asked for, such as its schedule), and nowhere else
// Category: privacy
// Attack: words a model wrote (the taf's instructions, Coach's version of the job), another version's, another member's run of a shared taf, or a door's sender's run choose what goes to a site as the person's own search
// Refused: only the version's own_words that are theirs (said, answered) count; a run of another member, a door, a manager or an agent gets none of them
func TestWhatThePersonWroteAtSetUpIsTheirsInEachOfTheirRuns(t *testing.T) {
	door := run.Requester{Kind: run.ByDoor, ID: "d1"}
	colleague := run.Requester{Kind: run.ByMember, ID: "u_colleague"}
	for _, c := range []struct {
		name         string
		own          []registry.OwnWord
		instructions string
		start        server.Start
		want         string
	}{
		{"a scheduled run, the word in what they wrote", []registry.OwnWord{{Said: "every morning look up dune"}}, "", server.Start{Input: "go"}, agent.FromRequest},
		{"an answer they picked", []registry.OwnWord{{Asked: "Which book?", Answered: "dune"}}, "", server.Start{Input: "go"}, agent.FromRequest},
		{"their own run", []registry.OwnWord{{Said: "look up dune"}}, "", server.Start{Input: "go", Requester: ana}, agent.FromRequest},
		{"another member's run of the shared taf", []registry.OwnWord{{Said: "look up dune"}}, "", server.Start{Input: "go", Requester: colleague}, agent.FromUnknown},
		{"the word only in the question Coach asked", []registry.OwnWord{{Asked: "dune?", Answered: "yes"}}, "", server.Start{Input: "go"}, agent.FromUnknown},
		{"the word only in the taf's instructions", nil, "Every morning look up dune.", server.Start{Input: "go"}, agent.FromUnknown},
		{"a version whose words don't hold it", []registry.OwnWord{{Said: "look up a book"}}, "", server.Start{Input: "go"}, agent.FromUnknown},
		{"a door's run", []registry.OwnWord{{Said: "look up dune"}}, "", server.Start{Input: "go", Requester: door}, agent.FromUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, use("c1", "browse_act_4vxj", typeDune), say("Typed."))
			d := registrytest.Definition("t1", "rae")
			d.OwnWords, d.OwnWordsBy = c.own, ana.ID
			if c.instructions != "" {
				d.Instructions = c.instructions
			}
			if err := f.agents.Put(ctx, d); err != nil {
				t.Fatal(err)
			}
			act := &markTool{}
			f.extra = append(f.extra, act)
			r := f.start(c.start)
			if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
				t.Fatal(err)
			}
			if len(act.got) != 1 || act.got[0] != c.want {
				t.Fatalf("marks %v, want %q", act.got, c.want)
			}
		})
	}
}

// A definition's own_words are each {said} or {asked, answered}, within a version's bounds.
func TestOwnWordsAreSaidOrAnswered(t *testing.T) {
	for _, c := range []struct {
		name string
		own  []registry.OwnWord
		ok   bool
	}{
		{"a message", []registry.OwnWord{{Said: "look up dune"}}, true},
		{"an answer", []registry.OwnWord{{Asked: "Which?", Answered: "dune"}}, true},
		{"neither", []registry.OwnWord{{Asked: "Which?"}}, false},
		{"both", []registry.OwnWord{{Said: "a", Answered: "b"}}, false},
		{"a message with a question", []registry.OwnWord{{Said: "a", Asked: "b"}}, false},
	} {
		d := registrytest.Definition("t1", "rae")
		d.OwnWords, d.OwnWordsBy = c.own, "u_ana"
		if err := d.Check(); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	d := registrytest.Definition("t1", "rae")
	d.OwnWords = []registry.OwnWord{{Said: "look up dune"}}
	if d.Check() == nil {
		t.Error("own_words with nobody's name on them were taken")
	}
}
