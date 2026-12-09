package eval

import (
	"context"
	"errors"
	"testing"

	"github.com/kiff/agents/model"
)

// priced answers each turn with usage that costs cost millionths at price.
type priced struct {
	costs []int64 // each turn's cost in millionths, in order
	turns int
}

var budgetPrice = model.Price{Input: 1_000_000, Output: 1_000_000} // a token costs a millionth

func (p *priced) Turn(context.Context, model.Request, func(string)) (model.Reply, error) {
	c := p.costs[p.turns]
	p.turns++
	return model.Reply{Usage: model.Usage{InputTokens: c}}, nil
}

func TestABudgetRefusesTheTurnThatCouldPassItsCap(t *testing.T) {
	b, err := NewBudget(1) // US$1: 1,000,000 millionths
	if err != nil {
		t.Fatal(err)
	}
	inner := &priced{costs: []int64{300_000, 300_000, 300_000, 300_000}}
	m := b.Model(inner)
	req := model.Request{Price: budgetPrice}
	for i := range 3 {
		if _, err := m.Turn(context.Background(), req, nil); err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
	}
	// 900,000 spent, and the largest turn was 300,000: a fourth could reach 1,200,000.
	_, err = m.Turn(context.Background(), req, nil)
	if !errors.Is(err, ErrCapReached) {
		t.Fatalf("the fourth turn: %v, want cap reached", err)
	}
	if inner.turns != 3 {
		t.Errorf("the model ran %d turns, want 3: a refused turn never reaches it", inner.turns)
	}
	if !b.Reached() || b.Spent() != 900_000 {
		t.Errorf("reached %v, spent %d", b.Reached(), b.Spent())
	}
}

func TestABudgetIsSharedByEveryModelItWraps(t *testing.T) {
	b, _ := NewBudget(1)
	agent := b.Model(&priced{costs: []int64{600_000}})
	judge := b.Model(&priced{costs: []int64{300_000, 300_000}})
	req := model.Request{Price: budgetPrice}
	if _, err := agent.Turn(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	// 600,000 spent, the largest 600,000: the judge's turn may not start.
	if _, err := judge.Turn(context.Background(), req, nil); !errors.Is(err, ErrCapReached) {
		t.Fatalf("the judge's turn: %v, want cap reached: the judges draw on the step's budget too", err)
	}
}

func TestABudgetRefusesATurnItCantPrice(t *testing.T) {
	b, _ := NewBudget(1)
	inner := &priced{costs: []int64{1}}
	if _, err := b.Model(inner).Turn(context.Background(), model.Request{}, nil); !errors.Is(err, ErrCapReached) {
		t.Fatalf("a turn with no price: %v, want refused", err)
	}
	if inner.turns != 0 {
		t.Error("a turn with no price reached the model")
	}
}

func TestABudgetStaysShutOnceReached(t *testing.T) {
	b, _ := NewBudget(1)
	m := b.Model(&priced{costs: []int64{999_000, 1}})
	req := model.Request{Price: budgetPrice}
	if _, err := m.Turn(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := m.Turn(context.Background(), req, nil); !errors.Is(err, ErrCapReached) {
			t.Fatalf("after the cap: %v", err)
		}
	}
}

func TestABudgetMustBeAboveZero(t *testing.T) {
	for _, usd := range []float64{0, -1} {
		if _, err := NewBudget(usd); err == nil {
			t.Errorf("a budget of %v was accepted", usd)
		}
	}
}
