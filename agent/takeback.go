package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
)

// TakeBackName is the tool a run has while some of its cards stand, for the turn its person's message began: it takes one
// back by its id, so it can't be answered on any device. No code reads a message for it: the model decides that a card no
// longer fits. An approval isn't taken back here: what it would grant is KIFF's and planque's to withdraw, and until they
// do, it stands.
const TakeBackName = "take_back"

// cardOf is what a card is shown for, read from its call's input: its type, its id, and what an approval or a sign-in
// names (a draft, a grant).
type cardOf struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Grant string `json:"grant"`
	Draft string `json:"draft"`
}

func readCard(in json.RawMessage) cardOf {
	var c cardOf
	_ = json.Unmarshal(in, &c)
	return c
}

// grants reports whether a card's yes grants something on its own (an approval, a drive): taking it back is withdrawing
// that first, where what it would grant is withdrawn (withdrawable).
func (c cardOf) grants() bool { return c.Type == "approval" || c.Type == "drive" }

// DraftWithdrawer is a tool that takes back a KIFF draft its agent submitted, while nobody has said yes to it: an approval
// that shows that draft is taken back once the draft is withdrawn, never before.
type DraftWithdrawer interface {
	WithdrawDraft(ctx context.Context, draft string) error
}

// withdrawable reports whether c may be taken back with withdraw: a card that grants nothing, or an approval of a draft
// alone, which withdraw takes back first. A connection's approval and a drive stand until they're answered or run out.
func (c cardOf) withdrawable(withdraw func(context.Context, string) error) bool {
	if c.ID == "" {
		return false
	}
	if !c.grants() {
		return true
	}
	return c.Type == "approval" && c.Draft != "" && c.Grant == "" && withdraw != nil
}

// draftWithdrawer is the first of tools that withdraws its agent's drafts, read through every wrapper a run puts on a tool
// (tool.Unwrapper); nil for none.
func draftWithdrawer(tools []tool.Tool) func(context.Context, string) error {
	for _, t := range tools {
		for t != nil {
			if w, ok := t.(DraftWithdrawer); ok {
				return w.WithdrawDraft
			}
			u, ok := t.(tool.Unwrapper)
			if !ok {
				break
			}
			t = u.Unwrap()
		}
	}
	return nil
}

// sameThing reports whether c and o are shown for the same thing: the same type, and the same draft, grant or question,
// by id. Never by their words.
func (c cardOf) sameThing(o cardOf) bool {
	if c.Type != o.Type {
		return false
	}
	switch {
	case c.Draft != "" || o.Draft != "":
		return c.Draft == o.Draft
	case c.Grant != "" || o.Grant != "":
		return c.Grant == o.Grant
	}
	return c.ID != "" && c.ID == o.ID
}

// takeBack is the tool, over the cards that stand as the turn begins; save keeps each take-back on the run
// (Agent.TakeBack), and taken is what it took back, by call id.
type takeBack struct {
	cards    []run.Requirement
	save     func(ctx context.Context, call string) error
	withdraw func(ctx context.Context, draft string) error
	mu       sync.Mutex
	taken    map[string]bool
}

func newTakeBack(cards []run.Requirement, save, withdraw func(ctx context.Context, id string) error) *takeBack {
	return &takeBack{cards: cards, save: save, withdraw: withdraw, taken: map[string]bool{}}
}

func (t *takeBack) Spec() model.ToolSpec {
	ids := make([]string, 0, len(t.cards))
	for _, q := range t.cards {
		if c := readCard(q.Input); c.withdrawable(t.withdraw) {
			ids = append(ids, c.ID)
		}
	}
	return model.ToolSpec{
		Name: TakeBackName,
		Description: "Takes back a card you showed that still waits, by its id, when it no longer fits: it can't be answered " +
			"on any device after that. An approval of a draft is withdrawn in KIFF first; any other approval stands until it's answered or runs out.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"card":{"type":"string","enum":` + mustJSON(ids) + `}},"required":["card"]}`),
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (t *takeBack) Access() tool.Access { return tool.Own }
func (t *takeBack) Gateway() bool       { return false }

func (t *takeBack) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var in struct {
		Card string `json:"card"`
	}
	if err := json.Unmarshal(input, &in); err != nil || in.Card == "" {
		return tool.Result{Text: `take_back takes {"card": "<the card's id>"}`, IsError: true}, nil
	}
	for _, q := range t.cards {
		c := readCard(q.Input)
		if c.ID != in.Card {
			continue
		}
		if !c.withdrawable(t.withdraw) {
			return tool.Result{Text: "This card is an approval: it isn't taken back here, and it stands until it's answered or runs out. Say so, if it no longer fits.", IsError: true}, nil
		}
		if t.save == nil {
			return tool.Result{Text: "This card can't be taken back here: it stands until it's answered or runs out.", IsError: true}, nil
		}
		// What an approval would grant is withdrawn first, and only then is its card gone: KIFF says which came first.
		if c.grants() {
			switch err := t.withdraw(ctx, c.Draft); {
			case errors.Is(err, drafts.ErrAnsweredFirst):
				return tool.Result{Text: "Not taken back: your owner approved the card " + c.ID + " first. Their answer comes to you on its own."}, nil
			case errors.Is(err, drafts.ErrNotWithdrawn):
				return tool.Result{Text: "This approval can't be taken back: KIFF has no draft of yours by its id. It stands until it's answered or runs out. Say so, if it no longer fits.", IsError: true}, nil
			case err != nil:
				return tool.Result{}, fmt.Errorf("withdrawing card %s's draft: %w", c.ID, err)
			}
		}
		switch err := t.save(ctx, q.CallID); {
		case errors.Is(err, run.ErrAnsweredFirst) && c.grants():
			// Its draft is withdrawn already, so the answer that came beside it approves nothing; the card is answered, not
			// taken back, and that answer comes on its own.
			return tool.Result{Text: "The card " + c.ID + "'s draft is withdrawn in KIFF, and your owner answered the card at the same moment: that answer approves nothing, since its draft is gone. It comes to you on its own."}, nil
		case err != nil && c.grants():
			// Its draft is withdrawn: nothing can be approved on the card, so the run doesn't wait for it, and it's closed
			// when the run pauses.
			t.mu.Lock()
			t.taken[q.CallID] = true
			t.mu.Unlock()
			return tool.Result{Text: "Taken back: the card " + c.ID + "'s draft is withdrawn in KIFF, so nothing can be approved on it; the card itself closes when you've answered."}, nil
		case errors.Is(err, run.ErrAnsweredFirst):
			return tool.Result{Text: "Not taken back: your owner answered the card " + c.ID + " first. Their answer comes to you on its own."}, nil
		case errors.Is(err, run.ErrNotOpen):
			return tool.Result{Text: "Not taken back: the card " + c.ID + " doesn't wait any more.", IsError: true}, nil
		case err != nil:
			return tool.Result{}, fmt.Errorf("taking back card %s: %w", c.ID, err)
		}
		t.mu.Lock()
		t.taken[q.CallID] = true
		t.mu.Unlock()
		return tool.Result{Text: "Taken back: the card " + c.ID + " can't be answered any more."}, nil
	}
	var waiting []string
	for _, q := range t.cards {
		if c := readCard(q.Input); c.ID != "" {
			waiting = append(waiting, c.ID)
		}
	}
	return tool.Result{Text: "No card of yours that waits has that id. Those that wait: " + strings.Join(waiting, ", "), IsError: true}, nil
}

// took reports whether the tool took back the card of call id.
func (t *takeBack) took(call string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.taken[call]
}

// standsFor is the card among stood that stands for what a show call's input is shown for, if any: a second card for the
// same thing isn't shown while the first stands.
func standsFor(stood []run.Requirement, input json.RawMessage, taken *takeBack) (cardOf, bool) {
	c := readCard(input)
	i := slices.IndexFunc(stood, func(q run.Requirement) bool { return !taken.took(q.CallID) && readCard(q.Input).sameThing(c) })
	if i < 0 {
		return cardOf{}, false
	}
	return readCard(stood[i].Input), true
}

// StandsAlready is what a card shown for the same thing as one that stands gets back, unmade.
func StandsAlready(c cardOf) string {
	return "Not shown: the card " + c.ID + " stands for the same thing and waits for its answer. Take it back first (" + TakeBackName + "), or leave it to be answered."
}
