package main

import (
	"context"
	"errors"
	"testing"

	"github.com/kiff/agents/eval"
	"github.com/kiff/agents/model"
)

// costly answers every turn for a million input tokens.
type costly struct{ turns int }

func (c *costly) Turn(context.Context, model.Request, func(string)) (model.Reply, error) {
	c.turns++
	return model.Reply{Usage: model.Usage{InputTokens: 1_000_000}}, nil
}

// With -budget, the setup agent's model and the judge's draw on one budget,
// and a step that reached it is red as the cap, whatever it ended on.
func TestTheJudgeAndTheAgentShareTheStepsBudget(t *testing.T) {
	old := newModel
	inner := &costly{}
	newModel = func() model.Model { return inner }
	b, err := eval.NewBudget(5)
	if err != nil {
		t.Fatal(err)
	}
	stepBudget = b
	t.Cleanup(func() { newModel, stepBudget = old, nil })

	agent := &spending{Model: stepModel()}
	j, err := judgeFrom("judge", "2000000,10000000")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Turn(context.Background(), model.Request{Price: model.Price{Input: 2_000_000, Output: 10_000_000}}, nil); err != nil {
		t.Fatal(err)
	}
	// US$2 spent, the largest turn US$2: the judge's turn starts (4 <= 5); its empty answer is asked again, and
	// that turn may not start (4+2 > 5), nor may the agent's next.
	if _, err := j.Ask(context.Background(), "a rule", "a text"); !errors.Is(err, eval.ErrCapReached) {
		t.Fatalf("the judge: %v, want cap reached", err)
	}
	if inner.turns != 2 || j.Spent() != 2_000_000 {
		t.Errorf("the model ran %d turns, the judge spent %d: want 2 turns, the judge's one counted", inner.turns, j.Spent())
	}
	if _, err := agent.Turn(context.Background(), model.Request{Price: model.Price{Input: 2_000_000, Output: 10_000_000}}, nil); !errors.Is(err, eval.ErrCapReached) {
		t.Fatalf("the agent's turn after the judge's: %v, want cap reached", err)
	}
	if err := capped(nil); !errors.Is(err, eval.ErrCapReached) {
		t.Errorf("capped(nil) = %v, want cap reached", err)
	}
}

func TestANegativeBudgetIsRefused(t *testing.T) {
	err := run(context.Background(), []string{"-budget", "-1"}, &redacting{w: &discard{}}, func(string) string { return "" })
	if err == nil || stepBudget != nil {
		t.Fatalf("-budget -1: %v", err)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
