package tool

import (
	"context"
	"encoding/json"
)

type callKey struct{}

// WithCall marks ctx with the model's ID for the call a tool is making, set
// by the agent's loop, never by the model: KIFF's gateway tool keys the
// call's operation by it.
func WithCall(ctx context.Context, callID string) context.Context {
	return context.WithValue(ctx, callKey{}, callID)
}

// CallFrom is the call ID ctx is marked with, or "".
func CallFrom(ctx context.Context) string {
	id, _ := ctx.Value(callKey{}).(string)
	return id
}

type outcomesKey struct{}

// Outcomes says how the run's latest call to a tool ended, by the tool's
// name: the agent's words for it (agent.OutcomeDone, OutcomeRefused, …), or
// "" when the run hasn't called it. Set by the agent's loop, never by the
// model; a tool reads it to check what the model claims about a call.
type Outcomes func(tool string) string

// WithOutcomes marks ctx with the run's call outcomes.
func WithOutcomes(ctx context.Context, o Outcomes) context.Context {
	return context.WithValue(ctx, outcomesKey{}, o)
}

// OutcomesFrom is the outcomes ctx is marked with; one that knows no call
// when it has none.
func OutcomesFrom(ctx context.Context) Outcomes {
	if o, ok := ctx.Value(outcomesKey{}).(Outcomes); ok && o != nil {
		return o
	}
	return func(string) string { return "" }
}

type provenanceKey struct{}

// WithProvenance marks ctx with where each value a browser act types came from, by the ref of the field it
// fills, and each value that the address given to any browser tool carries in its query, by "query:" and the parameter's name
// (agent.QueryMark), after a "#", by "fragment:" (agent.FragmentMark), and in its path, by "path:" and the segment's index (agent.PathMark) ("request", "records"
// or "unknown"; agent.FromRequest): set by the agent's loop from the
// run's own record, never by the model. KIFF's gateway tool sends it beside the call's arguments
// (kiff.MetaProvenance).
func WithProvenance(ctx context.Context, marks map[string]string) context.Context {
	return context.WithValue(ctx, provenanceKey{}, marks)
}

// ProvenanceFrom is the marks ctx carries (WithProvenance), or nil.
func ProvenanceFrom(ctx context.Context) map[string]string {
	m, _ := ctx.Value(provenanceKey{}).(map[string]string)
	return m
}

type steeringKey struct{}

// SteeringWaits says whether the run holds a message the owner wrote while it went that it hasn't
// taken yet (#102), without taking it. Set by the agent's loop, never by the model. A call that waits
// on the owner (a step paused in their Chrome) reads it so the message is read before the step goes
// again.
type SteeringWaits func(ctx context.Context) bool

// WithSteeringWaits marks ctx with the run's check for an untaken owner message.
func WithSteeringWaits(ctx context.Context, f SteeringWaits) context.Context {
	return context.WithValue(ctx, steeringKey{}, f)
}

// SteeringWaitsFrom is the check ctx is marked with; one that never finds a message when it has none.
func SteeringWaitsFrom(ctx context.Context) SteeringWaits {
	if f, ok := ctx.Value(steeringKey{}).(SteeringWaits); ok && f != nil {
		return f
	}
	return func(context.Context) bool { return false }
}

type noticeKey struct{}

// Notice is the rules notice that stands in this chat: its id, each of its rules as it was shown, the change those come from where
// the taf has Cards, and whether it says where what the taf buys is delivered. The address itself is handed to no tool.
type Notice struct {
	ID       string
	Rules    []json.RawMessage
	Change   json.RawMessage
	Delivers bool
}

// NoticeShown reads the newest rules notice of the chat, as its record has it at the call; none is an empty id. Set by the
// agent's loop, never by the model: a draft is made from the rules the owner was shown, and not from what a call says they are.
type NoticeShown func(ctx context.Context) (Notice, error)

// WithNotice marks ctx with the chat's rules notice.
func WithNotice(ctx context.Context, n NoticeShown) context.Context {
	return context.WithValue(ctx, noticeKey{}, n)
}

// NoticeReader is a tool that a call may have read the chat's rules notice. Such a call waits for the cards shown in its own
// turn: a turn's calls go side by side, and the notice it names is often one of them.
type NoticeReader interface {
	ReadsNotice(input json.RawMessage) bool
}

// NoticeFrom is the rules notice ctx is marked with; ok is false where nobody reads one.
func NoticeFrom(ctx context.Context) (n Notice, ok bool, err error) {
	read, ok := ctx.Value(noticeKey{}).(NoticeShown)
	if !ok || read == nil {
		return Notice{}, false, nil
	}
	n, err = read(ctx)
	return n, true, err
}

type typedKey struct{}

// WithTyped marks ctx with what the person typed in this chat: their messages, and their own words on a card. What they
// picked from the agent's options isn't there (Wrote has it too). Set by the agent's loop, never by the model.
func WithTyped(ctx context.Context, w Wrote) context.Context {
	return context.WithValue(ctx, typedKey{}, w)
}

// TypedFrom is what the person typed, or "" where nobody says.
func TypedFrom(ctx context.Context) string {
	if w, ok := ctx.Value(typedKey{}).(Wrote); ok && w != nil {
		return w()
	}
	return ""
}

// Picked is a choice the person made on a question that offered both ways for its tools, to go by themselves and to ask before
// each call: planque's names for them, and the way picked, "runs" or "asks".
type Picked struct {
	Tools    []string
	EachCall string
}

type pickedKey struct{}

// WithPicked marks ctx with the choices of that kind made in this chat, oldest first. A yes to a whole card is none, nor is a
// pick where one way alone was offered. Set by the agent's loop from the chat's record, never by the model.
func WithPicked(ctx context.Context, p func() []Picked) context.Context {
	return context.WithValue(ctx, pickedKey{}, p)
}

// PickedFrom is what WithPicked marked ctx with; ok is false where nobody says.
func PickedFrom(ctx context.Context) (picked []Picked, ok bool) {
	p, ok := ctx.Value(pickedKey{}).(func() []Picked)
	if !ok || p == nil {
		return nil, false
	}
	return p(), true
}

type earlierKey struct{}

// WithEarlier marks ctx with what each tool answered before in this chat, oldest first, by the tool's own name: read from the
// chat's record, and never from what the model says of it. Set by the agent's loop.
func WithEarlier(ctx context.Context, of func(name string) []string) context.Context {
	return context.WithValue(ctx, earlierKey{}, of)
}

// EarlierFrom is what the tool of that name answered before in this chat, oldest first; none where nobody says.
func EarlierFrom(ctx context.Context, name string) []string {
	of, ok := ctx.Value(earlierKey{}).(func(string) []string)
	if !ok || of == nil {
		return nil
	}
	return of(name)
}

type wroteKey struct{}

// Wrote is what the person wrote in this chat, as one text: their messages, and their answers to the cards they were
// shown. Set by the agent's loop from the chat's own record, never by the model; a tool reads it to check that a word is
// theirs.
type Wrote func() string

// WithWrote marks ctx with the person's own words.
func WithWrote(ctx context.Context, w Wrote) context.Context {
	return context.WithValue(ctx, wroteKey{}, w)
}

// WroteFrom is the person's own words ctx is marked with; ok is false when nobody said what they wrote.
func WroteFrom(ctx context.Context) (words string, ok bool) {
	w, ok := ctx.Value(wroteKey{}).(Wrote)
	if !ok || w == nil {
		return "", false
	}
	return w(), true
}

type (
	gaveKey  struct{}
	choseKey struct{}
)

// WithGave marks ctx with every text that a figure of the person's may stand in, as they'd write it: what they typed, the choices
// they tapped, and what the Cards they signed hold. Set by the agent's loop from the chat's own record, never by the model.
func WithGave(ctx context.Context, w Wrote) context.Context {
	return context.WithValue(ctx, gaveKey{}, w)
}

// GaveFrom is that text; ok is false where nobody says.
func GaveFrom(ctx context.Context) (text string, ok bool) {
	if w, ok := ctx.Value(gaveKey{}).(Wrote); ok && w != nil {
		return w(), true
	}
	return "", false
}

// WithChose marks ctx with the words of each way the person picked on a question that offered more than one. Set by the agent's
// loop, never by the model.
func WithChose(ctx context.Context, w Wrote) context.Context {
	return context.WithValue(ctx, choseKey{}, w)
}

// ChoseFrom is those words, or "" where nobody says.
func ChoseFrom(ctx context.Context) string {
	if w, ok := ctx.Value(choseKey{}).(Wrote); ok && w != nil {
		return w()
	}
	return ""
}

type givenKey struct{}

// WithGiven marks ctx with every text the agent was given in this chat: each turn's input, the person's and ours alike, and
// each tool's result, never the agent's own words. A tool reads it to check that what the agent offers as its own idea
// wasn't something it read. Set by the agent's loop from the chat's own record, never by the model.
func WithGiven(ctx context.Context, w Wrote) context.Context {
	return context.WithValue(ctx, givenKey{}, w)
}

// GivenFrom is that text; ok is false where nobody says.
func GivenFrom(ctx context.Context) (text string, ok bool) {
	if w, ok := ctx.Value(givenKey{}).(Wrote); ok && w != nil {
		return w(), true
	}
	return "", false
}
