package eval

import (
	"context"
	"errors"
	"testing"
	"time"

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

// blocking answers each turn for cost millionths once release is closed,
// saying on started that it began.
type blocking struct {
	cost    int64
	started chan struct{}
	release chan struct{}
}

func (b *blocking) Turn(context.Context, model.Request, func(string)) (model.Reply, error) {
	b.started <- struct{}{}
	<-b.release
	return model.Reply{Usage: model.Usage{InputTokens: b.cost}}, nil
}

// Turns at once, as a judge's three votes run, hold room each as they
// start: only as many as fit start, never all of them past the cap.
func TestTurnsAtOnceEachHoldTheirRoom(t *testing.T) {
	b, _ := NewBudget(1) // 1,000,000 millionths
	req := model.Request{Price: budgetPrice}
	first := b.Model(&priced{costs: []int64{40_000}})
	// A turn of 40,000, the largest so far; then, as if the step had spent more since in smaller turns, 950,000 in all.
	if _, err := first.Turn(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.spent = 950_000
	b.mu.Unlock()
	m := &blocking{cost: 40_000, started: make(chan struct{}, 3), release: make(chan struct{})}
	votes := b.Model(m)
	errs := make(chan error, 3)
	for range 3 {
		go func() {
			_, err := votes.Turn(context.Background(), req, nil)
			errs <- err
		}()
	}
	// One fits (950,000 + 40,000 <= 1,000,000); a second would hold 990,000 + 40,000 > 1,000,000.
	refused := 0
	for range 2 {
		select {
		case err := <-errs:
			if errors.Is(err, ErrCapReached) {
				refused++
			}
		case <-time.After(5 * time.Second):
			close(m.release)
			t.Fatalf("%d turns started at once, want 1: the others waited inside the model, past the cap", len(m.started))
		}
	}
	if refused != 2 {
		t.Fatalf("%d of the turns at once were refused, want 2", refused)
	}
	if len(m.started) != 1 {
		t.Fatalf("%d turns started, want 1", len(m.started))
	}
	close(m.release)
	if err := <-errs; err != nil {
		t.Fatalf("the one that fit: %v", err)
	}
	if b.Spent() != 990_000 {
		t.Errorf("spent %d, want 990,000: the turn's hold gives way to its cost", b.Spent())
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.held != 0 {
		t.Errorf("held %d after every turn ended, want 0", b.held)
	}
}

// failing answers its turn with what it used and an error, as a stream cut
// off mid-way does: the provider bills what the turn used.
type failing struct{ cost int64 }

func (f failing) Turn(context.Context, model.Request, func(string)) (model.Reply, error) {
	return model.Reply{Usage: model.Usage{InputTokens: f.cost}}, errors.New("the stream was cut off")
}

// A turn that failed still costs what it used: it's counted, and once it
// fills the cap the next turn is refused.
func TestAFailedTurnIsCountedToo(t *testing.T) {
	b, _ := NewBudget(1)
	req := model.Request{Price: budgetPrice}
	if _, err := b.Model(failing{cost: 1_000_000}).Turn(context.Background(), req, nil); err == nil || errors.Is(err, ErrCapReached) {
		t.Fatalf("the failing turn: %v, want its own error", err)
	}
	if b.Spent() != 1_000_000 {
		t.Fatalf("spent %d, want the failed turn's 1,000,000", b.Spent())
	}
	inner := &priced{costs: []int64{1}}
	if _, err := b.Model(inner).Turn(context.Background(), req, nil); !errors.Is(err, ErrCapReached) {
		t.Fatalf("the turn after: %v, want cap reached", err)
	}
	if inner.turns != 0 {
		t.Error("the turn after a failed one that filled the cap reached the model")
	}
}

// Once the budget refused a turn, it refuses every turn after it, even one
// with room: the step has stopped, as "cap reached".
func TestARefusalStopsTheStepForGood(t *testing.T) {
	b, _ := NewBudget(1)
	if _, err := b.Model(&priced{costs: []int64{1}}).Turn(context.Background(), model.Request{}, nil); !errors.Is(err, ErrCapReached) {
		t.Fatalf("an unpriced turn: %v, want refused", err)
	}
	inner := &priced{costs: []int64{1}}
	if _, err := b.Model(inner).Turn(context.Background(), model.Request{Price: budgetPrice}, nil); !errors.Is(err, ErrCapReached) {
		t.Fatalf("a priced turn after the refusal, with all the room left: %v, want refused", err)
	}
	if inner.turns != 0 {
		t.Error("a turn after the refusal reached the model")
	}
}

// A step that spent its whole cap starts no turn, even when every turn so far
// cost nothing, so the largest is 0.
func TestASpentCapStartsNothing(t *testing.T) {
	b, _ := NewBudget(1)
	b.mu.Lock()
	b.spent = 1_000_000
	b.mu.Unlock()
	inner := &priced{costs: []int64{0}}
	if _, err := b.Model(inner).Turn(context.Background(), model.Request{Price: budgetPrice}, nil); !errors.Is(err, ErrCapReached) {
		t.Fatalf("a turn at the cap: %v, want refused", err)
	}
	if inner.turns != 0 {
		t.Error("a turn at the cap reached the model")
	}
}
