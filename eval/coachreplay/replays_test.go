package coachreplay_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/eval/coachreplay"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/planque"
	"github.com/kiff/agents/tool/show"
)

// replays/ holds kiff/tafs' contracts/coach-replays, byte for byte at the
// commit replays.ref names (CI checks the copy, as for refused.json): the same
// chats the tafs runtime replays for tafs cloud's side. Here each one plays
// through the loop with no model, and agents' own side of it runs for real:
// every planque call goes to the planque tool, against a planque that answers
// the recorded grant, and every show card must be one show accepts. So a
// recorded request agents would refuse, an answer agents would give otherwise,
// or a card show would refuse is a failure here, not first in a paid Eval.
func sharedReplays(t *testing.T) map[string]coachreplay.Replay {
	t.Helper()
	files, err := filepath.Glob("replays/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no shared replays in replays/ (%v)", err)
	}
	out := map[string]coachreplay.Replay{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var r coachreplay.Replay
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out[filepath.Base(f)] = r
	}
	return out
}

// agentsTools are agents' own tools in a replay; only they carry side "agents".
var agentsTools = map[string]bool{planque.Name: true, show.Name: true}

func TestOnlyAgentsOwnCallsAreMarkedAgents(t *testing.T) {
	for f, r := range sharedReplays(t) {
		for n, tu := range r.Turns {
			for _, c := range tu.Calls {
				if (c.Side == "agents") != agentsTools[c.Tool] {
					t.Errorf("%s turn %d: %s marked %q", f, n+1, c.Tool, c.Side)
				}
			}
		}
	}
}

// randomPart is the random end of an agent id planque.AgentID makes.
var randomPart = regexp.MustCompile(`-[a-z2-7]{8}$`)

// ownPlanque is agents' planque tool against a planque that answers each
// request with the grant recorded for it (its id and status, and a website
// taf's hosted way), and has no guide. The grant's status is planque's, so it
// comes from the recording; agents' own part is checked: the request's input,
// the agent id it makes, and what it gives Coach back. A new taf's agent id
// ends in a random part, so the recorded one is put back when the rest of the
// id is the same: any other difference is the replay's diff.
type ownPlanque struct {
	recorded []coachreplay.Call

	mu   sync.Mutex
	next int
}

func (p *ownPlanque) Spec() model.ToolSpec { return planque.New("", "", "", nil).Spec() }
func (p *ownPlanque) Access() tool.Access  { return planque.New("", "", "", nil).Access() }
func (p *ownPlanque) Gateway() bool        { return false }
func (p *ownPlanque) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	p.mu.Lock()
	if p.next >= len(p.recorded) {
		p.mu.Unlock()
		return tool.Result{Text: "no recorded planque call left", IsError: true}, nil
	}
	c := p.recorded[p.next]
	p.next++
	p.mu.Unlock()
	var rec struct {
		ID     string `json:"id"`
		Agent  string `json:"agent"`
		Status string `json:"status"`
		Way    string `json:"way"`
	}
	_ = json.Unmarshal(c.Result, &rec)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method != http.MethodPost || !strings.HasSuffix(q.URL.Path, "/grants") {
			http.NotFound(w, q)
			return
		}
		g := map[string]any{"id": rec.ID, "status": rec.Status}
		if rec.Way == planque.WayHosted {
			g["request"] = map[string]any{"browser": map[string]any{}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"grant": g})
	}))
	defer srv.Close()
	res, err := planque.New(srv.URL, "t1", "k", srv.Client()).Call(ctx, input)
	if err != nil || res.IsError {
		return res, err
	}
	var got map[string]any
	if json.Unmarshal([]byte(res.Text), &got) == nil {
		if a, _ := got["agent"].(string); rec.Agent != "" && randomPart.MatchString(rec.Agent) &&
			randomPart.ReplaceAllString(a, "") == randomPart.ReplaceAllString(rec.Agent, "") {
			got["agent"] = rec.Agent
			b, _ := json.Marshal(got)
			res.Text = string(b)
		}
	}
	return res, nil
}

// checkedCard is show's recorded answer (the owner's), given only for a card
// show accepts; a card it refuses answers show's refusal, a diff.
type checkedCard struct {
	recorded []coachreplay.Call

	mu   sync.Mutex
	next int
}

func (s *checkedCard) Spec() model.ToolSpec { return show.New().Spec() }
func (s *checkedCard) Access() tool.Access  { return show.New().Access() }
func (s *checkedCard) Gateway() bool        { return false }
func (s *checkedCard) Call(_ context.Context, input json.RawMessage) (tool.Result, error) {
	s.mu.Lock()
	if s.next >= len(s.recorded) {
		s.mu.Unlock()
		return tool.Result{Text: "no recorded show card left", IsError: true}, nil
	}
	c := s.recorded[s.next]
	s.next++
	s.mu.Unlock()
	if _, err := show.Parse(input); err != nil {
		return tool.Result{Text: err.Error(), IsError: true}, nil
	}
	return tool.Result{Text: c.Text(), IsError: c.IsError}, nil
}

// toolsFor are a replay's tools: agents' own run as above, every other tool
// (tafs cloud's) answers as recorded.
func toolsFor(r coachreplay.Replay) []tool.Tool {
	var mine []coachreplay.Call
	var cards []coachreplay.Call
	others := r
	others.Turns = nil
	for _, tu := range r.Turns {
		kept := tu
		kept.Calls = nil
		for _, c := range tu.Calls {
			switch c.Tool {
			case planque.Name:
				mine = append(mine, c)
			case show.Name:
				cards = append(cards, c)
			default:
				kept.Calls = append(kept.Calls, c)
			}
		}
		others.Turns = append(others.Turns, kept)
	}
	out := coachreplay.Tools(others, nil, false)
	if len(mine) > 0 {
		out = append(out, &ownPlanque{recorded: mine})
	}
	if len(cards) > 0 {
		out = append(out, &checkedCard{recorded: cards})
	}
	return out
}

// play runs a replay through the loop and returns what differs from it.
func play(t *testing.T, r coachreplay.Replay) []string {
	t.Helper()
	m := coachreplay.NewModel(r)
	a := agent.Agent{Tenant: "t1", ID: "coach", Model: m, ModelID: "replay", MaxTokens: 1024, MaxCost: 1_000_000, Tools: toolsFor(r)}
	first := ""
	if len(r.Turns) > 0 {
		first = r.Turns[0].Owner
	}
	_, _, err := agent.Run(context.Background(), a, recording(t), nil, first, nil)
	// A chat whose last turn calls tools ends when the recording does.
	if err != nil && !strings.Contains(err.Error(), "has no turn") {
		t.Fatalf("the run failed: %v", err)
	}
	if m.Played() != len(r.Turns) {
		return append(m.Diffs(), fmt.Sprintf("played %d of %d turns", m.Played(), len(r.Turns)))
	}
	return m.Diffs()
}

func TestEachSharedReplayPlaysWithAgentsOwnSide(t *testing.T) {
	for f, r := range sharedReplays(t) {
		t.Run(f, func(t *testing.T) {
			if d := play(t, r); len(d) != 0 {
				t.Fatalf("differs from the recording: %v", d)
			}
		})
	}
}
