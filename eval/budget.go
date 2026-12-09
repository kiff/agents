package eval

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/kiff/agents/model"
)

// ErrCapReached is a step's budget refusing a turn: what its model turns
// cost together, its agents' and its judges', reached the cap the run was
// dispatched with (Budget). A step that ends on it is red as "cap reached",
// whatever its checks would have said: it isn't graded, averaged or compared
// to a baseline, and it isn't run again without asking whoever set the cap.
var ErrCapReached = errors.New("cap reached")

// Budget is what every model turn of one step may cost together, in
// millionths of a US dollar: the agents', the tafs' and the judges', at the
// price each turn's request carries and the factor where it ran
// (model.Reply.Cost). A run's -max-cost caps one run; a chat makes one an
// owner turn, a case one a repeat, and the judges are in neither. The Budget
// caps the step.
//
// A turn starts only while what's spent, plus what the turns still running
// hold, plus the largest turn so far, stays within Cap, so a turn like the
// ones before it can't pass it, even beside others at once (a judge's votes
// run together). Each turn that starts holds the largest turn so far until
// it ends, when its real cost is counted instead. A turn larger than any
// before it can pass Cap by that excess: a turn's cost is known once it has
// run. So can turns that start together before any turn has ended: each
// holds the largest so far, 0 at a step's start, so N of them at once there
// can pass Cap by N turns (no step starts with turns at once today: a
// judge's votes come after the agent's turns). A turn whose request carries no price can't be counted, so it never
// starts.
type Budget struct {
	Cap int64

	mu      sync.Mutex
	spent   int64
	held    int64 // what the turns running now hold: the largest turn when each started
	largest int64
	reached bool
}

// NewBudget is a Budget of usd dollars.
func NewBudget(usd float64) (*Budget, error) {
	if !(usd > 0) {
		return nil, fmt.Errorf("a budget of US$%v: it must be above 0", usd)
	}
	return &Budget{Cap: int64(usd*1e6 + 0.5)}, nil
}

// Model is m with its turns drawn from b.
func (b *Budget) Model(m model.Model) model.Model { return &budgeted{Model: m, b: b} }

// Spent is what b's turns cost so far, in millionths of a US dollar.
func (b *Budget) Spent() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spent
}

// Reached says whether b refused a turn.
func (b *Budget) Reached() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reached
}

// Left is what b has left, never below 0.
func (b *Budget) Left() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return max(b.Cap-b.spent, 0)
}

// Err is the step's error once b refused a turn: it names the cap, never
// what was spent (the log is public, and a run's cost has no place there).
func (b *Budget) Err() error {
	return fmt.Errorf("%w: this step's model turns, its agents' and its judges', reached its cap of US$%.2f (-budget), so it stopped: "+
		"a red from here is the cap, not the agent's answer, and it isn't graded or averaged", ErrCapReached, float64(b.Cap)/1e6)
}

// take says whether a turn may start, and refuses it for good once one may
// not. A turn that starts holds the largest turn so far until add.
func (b *Budget) take(price model.Price) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if price == (model.Price{}) {
		b.reached = true
		return 0, fmt.Errorf("%w: a turn with no price can't be counted against the step's budget", ErrCapReached)
	}
	if b.reached || b.spent >= b.Cap || b.spent+b.held+b.largest > b.Cap {
		b.reached = true
		return 0, b.errLocked()
	}
	b.held += b.largest
	return b.largest, nil
}

func (b *Budget) errLocked() error {
	return fmt.Errorf("%w: this step's model turns, its agents' and its judges', reached its cap of US$%.2f (-budget)", ErrCapReached, float64(b.Cap)/1e6)
}

// add counts a turn's cost in place of what it held.
func (b *Budget) add(held, cost int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.held -= held
	b.spent += cost
	b.largest = max(b.largest, cost)
}

type budgeted struct {
	model.Model
	b *Budget
}

func (m *budgeted) Turn(ctx context.Context, req model.Request, onText func(string)) (model.Reply, error) {
	held, err := m.b.take(req.Price)
	if err != nil {
		return model.Reply{}, err
	}
	r, err := m.Model.Turn(ctx, req, onText)
	// A turn that failed may still have been billed for what it used.
	m.b.add(held, r.Cost(req.Price))
	return r, err
}

// Window is the inner model's context window, when it knows it: a budget
// changes what a turn may cost, not what it may read.
func (m *budgeted) Window(ctx context.Context, id string) (int64, error) {
	if w, ok := m.Model.(model.Windower); ok {
		return w.Window(ctx, id)
	}
	return 0, errors.New("the model doesn't say its window")
}
