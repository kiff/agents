package show

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kiff/agents/model"
)

// A new taf's result hands the owner over to a taf made from its draft, and
// tafs cloud makes it only once the owner approved that draft: a result shown
// before then is refused there, and the owner reads a failed set-up before
// they were even asked. So show takes a new taf's result only after an
// approval card for the same draft was answered approved in this session,
// and refuses it otherwise, as its own refusal: nothing is drawn, and the app
// shows the call as not made.

type approvedKey struct{}

// Approved says whether draft's approval card was answered approved in the
// session, as the run reads it. Set by the agent's loop, never by the model.
type Approved func(draft string) bool

// WithApproved marks ctx with the session's approved drafts.
func WithApproved(ctx context.Context, a Approved) context.Context {
	return context.WithValue(ctx, approvedKey{}, a)
}

// approvedFrom is the approved drafts ctx is marked with; with none, no draft
// is approved, so a new taf's result waits for an approval show saw.
func approvedFrom(ctx context.Context) Approved {
	if a, ok := ctx.Value(approvedKey{}).(Approved); ok && a != nil {
		return a
	}
	return func(string) bool { return false }
}

// ApprovedIn is the drafts whose approval card msgs shows answered approved:
// an approval naming the draft, whose result is the owner's answer
// "approved", or "already approved: …" (signed before, with its own
// signature). A card still waiting, declined, failed, or set aside for the
// owner's own words approves nothing.
func ApprovedIn(msgs []model.Message) map[string]bool {
	drafts := map[string]string{} // call id → the approval's draft
	approved := map[string]bool{}
	for _, m := range msgs {
		for _, b := range m.Blocks {
			switch b.Kind {
			case model.ToolUse:
				if b.Tool != Name {
					continue
				}
				var c struct {
					Type  string `json:"type"`
					Draft string `json:"draft"`
				}
				if json.Unmarshal(b.Input, &c) == nil && c.Type == "approval" && c.Draft != "" {
					drafts[b.CallID] = c.Draft
				}
			case model.ToolResult:
				draft, ok := drafts[b.CallID]
				if !ok || b.IsError || b.State != "" {
					continue
				}
				if SaysApproved(b.Result) {
					approved[draft] = true
				}
			}
		}
	}
	return approved
}

// SaysApproved reports whether an approval card's result is the owner's yes, as
// ApprovedIn reads it.
func SaysApproved(result string) bool {
	var a struct {
		Answer json.RawMessage `json:"answer"`
	}
	var said string
	if json.Unmarshal([]byte(result), &a) != nil || json.Unmarshal(a.Answer, &said) != nil {
		return false
	}
	return said == "approved" || strings.HasPrefix(said, "already approved")
}

// approvedFirst says what's wrong with showing c now: a new taf's result
// whose draft the owner hasn't approved in this session.
func approvedFirst(c Component, approved Approved) error {
	if c.Type != "result" || c.Taf == nil || c.Taf.Improves != "" || c.Taf.Draft == "" {
		return nil
	}
	if approved(c.Taf.Draft) {
		return nil
	}
	return fmt.Errorf("result %s comes after its approval: the owner hasn't approved draft %s in this chat yet. "+
		"Ask them first: show approval with this draft (and its grant, if it has one), and show the result once they approved it", c.ID, c.Taf.Draft)
}
