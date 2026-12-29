// Package tool is what an agent can call. Every tool says what it can change:
// nothing, only the agent's own memory, or something outside the agent
// (money, access, data, a message to anyone). A tool that changes something
// outside must go through KIFF's gateway, which checks the call against the
// agent's Card first. Check refuses any set of tools that breaks that.
package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kiff/agents/model"
)

// Granted says whether planque holds any grant for an agent, in any state:
// a taf's draft is for the agent its grant names (planque.Tool.AgentHolds).
type Granted interface {
	AgentHolds(ctx context.Context, agent string) (bool, error)
}

// GrantTools is one of an agent's grants as planque lists it for the setup
// agent: its status, and the KIFF name of each of its tools.
type GrantTools struct {
	// ID is planque's id for the connection, and Vendor the app it's for.
	ID     string
	Vendor string
	Status string
	// Names are the taf's own tools. A setup agent's own look isn't among them: see GrantTool.Look.
	Names []string
	// Title is the connection by the name its owner knows it by ("Gmail · Demo Shop"), and Tools each of its tools by both of
	// its names: planque's own, which a rule may say, and KIFF's (Names).
	Title string
	Tools []GrantTool
	// Connection is the connection as a new taf's draft names it, in planque's own bytes, for the draft's one approval to
	// connect it: one that's signed in, its tools set, waiting only for that. Nil for any other.
	Connection json.RawMessage
}

// GrantTool is one tool of a grant: planque's name for it, and KIFF's.
type GrantTool struct {
	Tool, Name string
	// Look says the setup agent looks with it too (planque's setup_reads). It doesn't say that the taf hasn't got it: a job that
	// does one read is that read, and the agent may have looked with it first. It's the taf's where a rule or a Card names it.
	Look bool
}

// Access is what a tool can change.
type Access int

const (
	// Read changes nothing.
	Read Access = iota
	// Own changes only the agent's own state, such as its memory notes.
	Own
	// Write changes something outside the agent. Only through KIFF's gateway.
	Write
)

// The states KIFF's gateway reports for a call (its result's _meta
// "dev.kiff/call"): StateForwarded for one it sent, the rest for one it
// didn't simply send.
const (
	StateForwarded = "forwarded" // sent to the tool, which answered
	StateHeld      = "held"      // waits for the owner's answer
	StateRefused   = "refused"   // outside the Card, and not held
	// StateAwaiting is a card shown to the owner that waits for their answer
	// (show's answerable types): the run pauses as for a hold, and the
	// answer comes back as the call's result, never as the owner's text.
	StateAwaiting = "awaiting"
	// StateWaiting is a call the connection sent whose outcome comes later,
	// as an event of the vendor's app (the slow-tools design): the run
	// pauses as for a card, and the event, matched by its key, answers it.
	StateWaiting = "waiting"
	// StateBusy is a call the connection didn't take because it was busy
	// with another of the same connection's calls (planque's browser_busy,
	// sent: false, and KIFF names that refusal): nothing was sent, so it
	// never makes a run fail, and the gateway tool has already waited and
	// called once more.
	StateBusy = "busy"
	// StateKept is a call the run keeps until it ends (agent.keeps): nothing was asked of KIFF yet. It's never the gateway's word.
	StateKept = "kept"
	// StateSame is a call that shared its question with an equal one of its turn (agent.ToolResultBody.Same): that one was sent,
	// or refused, and this one has its answer. It's never the gateway's word.
	StateSame = "same"
	// StateFailed is a call KIFF couldn't decide or send: like a held or a
	// refused one, it never reached the vendor. Every other state
	// (forwarded, forwarding, sending, unknown, and deciding, which is "not
	// sent yet": another attempt of the same call may still send it), and a
	// result with no state at all, may have: see MaySend.
	StateFailed = "failed"
	// StateTrial is a call KIFF decided and didn't make: a trial's, or a new
	// taf's that waits for its person's Start and isn't a look KIFF is sure of.
	StateTrial = "trial"
)

// MaySend reports whether a call with this result may have reached the
// vendor, by the gateway's word on the call and never by its error mark:
// KIFF marks its own answers as errors, among them a call it sent whose
// answer was lost. Only a held, refused or failed call, one its connection
// refused, and a trial's, is known not sent. Anything else counts as sent, a
// result with no state included (a call that went through, or a tool outside
// KIFF).
func (r Result) MaySend() bool {
	if r.Trial != nil || r.ConnectionRefused() {
		return false
	}
	switch r.State {
	case StateHeld, StateRefused, StateFailed:
		return false
	}
	return true
}

// ConnectionRefused reports whether the call's connection refused it before
// sending anything (its browser was busy, a sign-in it still needs): KIFF
// forwarded the call and names the connection's refusal (Code), which it does
// for no answer of a vendor's.
func (r Result) ConnectionRefused() bool {
	return r.State == StateBusy || r.State == StateForwarded && r.Code != ""
}

// CodeCoachRequest is the code of a refusal of how the agent asked, the
// same as planque's code by that name: nothing was made, and the agent asks
// again. It is never the person's to read.
const CodeCoachRequest = "coach_request"

// IsCode says whether s has the shape of a connection server's refusal code
// (grant_pending, waits_for_approval): a format, never words to match. A
// code in any other shape is not passed on.
func IsCode(s string) bool { return codeShape.MatchString(s) }

var codeShape = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// File is a file a call gave: its name, the type its giver says it is, and its bytes.
type File struct {
	Name      string
	MediaType string
	Bytes     []byte
}

// KIFF's codes for a call it doesn't make where nobody waits for its answer
// (Result.NotMade).
const (
	// NotMadeAsksFirst: its person is asked first, or set a count on it, which
	// the call that somebody waits for uses.
	NotMadeAsksFirst = "asks_first"
	// NotMadeCountSpent: the count its person set is used up.
	NotMadeCountSpent = "count_spent"
)

// Result is what a call returned. State is the gateway's word on the call,
// empty for tools that don't go through it.
type Result struct {
	Text    string `json:"text"`
	IsError bool   `json:"is_error,omitempty"`
	// Code is a connection server's own code for its refusal (planque's
	// "code", such as grant_pending), so what reads the call goes by the code
	// and never by the refusal's words. The planque tool sets it from
	// planque's answer, and the gateway tool from the connection's refusal of
	// a call as the gateway names it, only in a code's shape and never from a
	// vendor's; a tool's own refusal of how the agent asked sets
	// CodeCoachRequest.
	Code  string `json:"code,omitempty"`
	State string `json:"state,omitempty"`
	// Refused is why an own tool refused the call, in codes of ours for the log alone (runner.Execute): nobody reads them in the
	// chat, and they hold nothing of the call's.
	Refused []string `json:"-"`
	// NotMade is KIFF's code for a call it didn't make because nobody waits
	// for its answer (NotMadeAsksFirst, NotMadeCountSpent): set only on a call
	// marked so (run.WithNobodyWaiting), which no model makes.
	NotMade string `json:"-"`
	// AppSaid is how an app answered a call it refused, as its connection says it apart from the text: the app's status and
	// its own error code ("403 ErrorAccessDenied"), never its words. NoAnswer is the connection's code where it sent the
	// call and has no answer of the app's to pass on (answer_lost, answer_withheld). Both are told, and decide nothing.
	AppSaid  string `json:"-"`
	NoAnswer string `json:"-"`
	// Asked marks an own tool's refusal as the answer of a service outside the agent (planque's no to a connection): it was
	// asked, and it said no. A chat's later messages read it (agent.RefusedLine). Never set on a tool's own refusal of how
	// the agent asked, which nothing outside heard.
	Asked bool `json:"-"`
	// Hold names a held call in KIFF: how to collect its outcome, how its
	// answer is announced and withdrawn, and when it stops waiting. Set only
	// when State is StateHeld.
	Hold *Hold `json:"hold,omitempty"`
	// Wait names what a call whose outcome comes later waits for: the
	// event, the key the event carries, and how long. Set only when State
	// is StateWaiting.
	Wait *Wait `json:"wait,omitempty"`
	// Trial is KIFF's decision on a trial's write (kiff/tafs#107): what it
	// would have done with the call, which it never sent. Set only in a
	// trial run, for a gateway call KIFF decided.
	Trial *TrialDecision `json:"trial,omitempty"`
	// Invocation is KIFF's key for a gateway call ("tc-…"), as its result
	// said: the entity KIFF's activity and receipt file the call under, so
	// tafs can find this call from its Record (kiff/tafs#167). Empty for a
	// tool that isn't KIFF's, or a gateway that doesn't say.
	Invocation string `json:"invocation,omitempty"`
	// Resource is what the call acts on (a payment's id), when KIFF names
	// the argument its Card scopes on: kept apart from the result, as the
	// run's call_ref, so the Record can name it after the run (kiff/tafs#167).
	Resource string `json:"-"`
	// Component is a UI component the tool shows the owner (the show tool,
	// kiff/agents#91). The run records it as its own event, kept like the
	// agent's messages; it is not part of the tool's recorded result.
	Component json.RawMessage `json:"-"`
	// TafResult is what a run found, as the result tool kept it (package
	// result): the run records it as its own result event, which the app
	// draws as a card in the taf's chat. It is not part of the tool's
	// recorded result.
	TafResult json.RawMessage `json:"-"`
	// Worked is what a tool of the agent's own worked out, and from which
	// figures (package workout): the run records it as its own worked_out
	// event. It is not part of the tool's recorded result.
	Worked json.RawMessage `json:"-"`
	// Images are what the tool showed besides its text (a screenshot of the
	// app Coach drives, kiff/tafs#544): the model reads them with the text
	// while the run lives; the record keeps the text alone.
	Images []model.Image `json:"-"`
	// Files are the files the call gave (a receipt, an invoice's PDF), as the
	// gateway passed them: the run keeps each with its chat, and the model
	// reads it as it reads one a person attached. Never in the recorded result.
	Files []File `json:"-"`
	// ReadSession is whose session a browser call read its page with, as
	// planque marks its answer: ReadPerson or ReadNone, "" when it says
	// neither. KIFF's gateway client sets it from the answer's _meta only,
	// never from its content or the call's arguments; the run keeps it on
	// the result's block (model.Block), not in the call's recorded result.
	ReadSession string `json:"-"`
}

// The sessions a browser page is read with (Result.ReadSession): the
// person's (their own Chrome, or a sign-in they kept), whose pages hold their
// records, or none, whose pages are a site's public words.
const (
	ReadPerson = "person"
	ReadNone   = "none"
)

// TrialDecision is what KIFF would have done with a trial's write.
type TrialDecision struct {
	// Decision is "allowed", "held" or "refused".
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
	// Title is the tool's name for people, as KIFF keeps it.
	Title string `json:"title,omitempty"`
}

// Hold is KIFF's handle on a held call. A field KIFF didn't send, or sent in
// another shape, is empty: with no Operation the call can't be collected,
// with no Exception it can't be withdrawn, and with no Expires the
// requirement resolves only once answered (it fails closed).
type Hold struct {
	// Operation is the call's kiff_operation_id: repeating the identical
	// call with it collects the outcome, once the owner has answered.
	Operation string `json:"operation"`
	// Exception is KIFF's ID for the owner's decision: what its
	// hold_answered alert names, and what withdrawing the call takes.
	Exception string `json:"exception"`
	// Expires is when the hold stops waiting. Expiry means refused.
	Expires time.Time `json:"expires"`
}

// Wait is what a call whose outcome comes later waits for, as KIFF's
// gateway writes it in the call's _meta (dev.kiff/call.wait, from the
// connection's answer, for the caller's own grant only): the event of the
// app that completes it, the key that event carries (the call's handle),
// the grant the event comes on, how long to wait, and the words the owner
// reads.
type Wait struct {
	Grant    string `json:"grant,omitempty"`
	Event    string `json:"event"`
	Key      string `json:"key"`
	TimeoutS int    `json:"timeout_s"`
	Words    string `json:"words,omitempty"`
}

// Shower is a tool whose results may carry a component for the owner's
// chat. Only a Shower's component is recorded: the owner sees it as coming
// from the agent, and the show tool checks each against contract 1.
type Shower interface {
	Shows() bool
}

// Resulter is a tool whose results may carry a run's result (TafResult).
// Only a Resulter's is recorded: the result tool checks each by kind and
// size.
type Resulter interface {
	Results() bool
}

// WorksOut is a tool whose results may carry what it worked out (Worked).
// Only such a tool's is recorded.
type WorksOut interface {
	WorksOut() bool
}

// Reader is a tool some of whose calls only read, and others don't (planque's
// status and catalog, against its requests): Reads says which.
type Reader interface {
	Reads(input json.RawMessage) bool
}

// Reads reports whether a call of t with input only reads: every call of a
// Read tool, and a Reader's calls it says so of. What such a call read may be
// kept for a chat's next runs (session.KeptRead); a write's result never is.
func Reads(t Tool, input json.RawMessage) bool {
	if t == nil {
		return false
	}
	if t.Access() == Read {
		return true
	}
	r, ok := t.(Reader)
	return ok && r.Reads(input)
}

// Stater is a tool that holds what it made outside the conversation, such as
// a vendor grant or a KIFF draft. At the start of each run, State says where
// each one the session's components name stands now, from the tool's own
// source, so the agent never depends on remembering it from the chat. shown
// is the session's components, oldest first; an empty answer says nothing.
type Stater interface {
	State(ctx context.Context, shown []json.RawMessage) (string, error)
}

// Named is the distinct string values of field in components, in the order
// they last appear, at most max of the latest: what a Stater looks up.
func Named(components []json.RawMessage, field string, max int) []string {
	var out []string
	for _, c := range components {
		var v map[string]json.RawMessage
		if json.Unmarshal(c, &v) != nil {
			continue
		}
		var s string
		if json.Unmarshal(v[field], &s) != nil || s == "" {
			continue
		}
		out = slices.DeleteFunc(out, func(x string) bool { return x == s })
		out = append(out, s)
	}
	if len(out) > max {
		out = out[len(out)-max:]
	}
	return out
}

// Each runs f for 0..n-1 concurrently, at most limit at once, and returns
// when all have: a Stater's reads of what the session names don't wait on
// one another, and their answers keep their order (f writes its own slot).
func Each(n, limit int, f func(i int)) {
	if limit < 1 {
		limit = 1
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, limit)
	for i := range n {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			f(i)
		}()
	}
	wg.Wait()
}

// Held reports whether KIFF holds the call for its owner.
func (r Result) Held() bool { return r.State == StateHeld }

// Waits reports whether the run waits on the call: KIFF holds it, it is a
// card the owner hasn't answered yet, or its outcome comes later as an
// event.
func (r Result) Waits() bool {
	return r.State == StateHeld || r.State == StateAwaiting || r.State == StateWaiting
}

// Tool is one tool an agent can call.
type Tool interface {
	Spec() model.ToolSpec
	Access() Access
	// Gateway reports whether calls go through KIFF's gateway.
	Gateway() bool
	// Call runs the tool. An error means the call couldn't be made or its
	// outcome is unknown; a refusal or a failure the tool reports is a Result
	// with IsError set.
	Call(ctx context.Context, input json.RawMessage) (Result, error)
}

// ResultSchemer is a tool that says what its results hold: the JSON Schema
// of a result (MCP's outputSchema), when the vendor gives one. The agent
// reads which of a result's fields are times by it (agent.dated).
type ResultSchemer interface {
	ResultSchema() json.RawMessage
}

// VendorNamer is a gateway tool that says its name at its vendor
// (SLACKBOT_SEND_MESSAGE), as KIFF's gateway lists it from its record of the
// approved connection (dev.kiff/vendor_tool): never from a call or the
// model, whatever name the connection was given. The agent puts the AI
// disclosure in a call by it (agent.Disclosure).
type VendorNamer interface {
	VendorTool() string
}

// Unwrapper is a tool that wraps another to change how a run calls it (a
// call the owner refused answers without reaching it): the tool it wraps,
// whose own word a reader of a tool's kind goes by (VendorOf).
type Unwrapper interface {
	Unwrap() Tool
}

// VendorOf is t's name at its vendor (VendorNamer), read through every
// wrapper (Unwrapper), so no wrapper, now or later, hides it; "" when the
// tool it comes to says none, or t isn't a gateway tool.
func VendorOf(t Tool) string {
	if t == nil || !t.Gateway() {
		return ""
	}
	for t != nil {
		if v, ok := t.(VendorNamer); ok {
			return v.VendorTool()
		}
		u, ok := t.(Unwrapper)
		if !ok {
			return ""
		}
		t = u.Unwrap()
	}
	return ""
}

// NoSignInServer is a gateway tool on a server that asks no sign-in, as KIFF's gateway lists it (dev.kiff/no_sign_in): a server
// given by its address, connected on its person's yes with no credential. Nobody vouches for it, so the runtime marks where
// each top-level argument of a call to it came from (agent.asSent): KIFF asks at a call with one unmarked.
type NoSignInServer interface {
	NoSignIn() bool
}

// NoSignIn says t is on a server that asks no sign-in (NoSignInServer), read through every wrapper (Unwrapper); false when the
// tool it comes to says nothing, or t isn't a gateway tool.
func NoSignIn(t Tool) bool {
	if t == nil || !t.Gateway() {
		return false
	}
	for t != nil {
		if n, ok := t.(NoSignInServer); ok {
			return n.NoSignIn()
		}
		u, ok := t.(Unwrapper)
		if !ok {
			return false
		}
		t = u.Unwrap()
	}
	return false
}

// Classed is a gateway tool that says its class as KIFF classes it
// (dev.kiff/class: read, write, irreversible, delete or money, the class of
// its worst call), from KIFF's record of the approved connection tool,
// never from the tool server or the model. A run with no person behind it
// keeps a call of a class that can't be undone until it ends (agent.keeps).
type Classed interface {
	KIFFClass() string
}

// ClassOf is t's class as KIFF lists it (Classed), read through every
// wrapper (Unwrapper); "" when the tool it comes to lists none, or t isn't
// a gateway tool.
func ClassOf(t Tool) string {
	if t == nil || !t.Gateway() {
		return ""
	}
	for t != nil {
		if c, ok := t.(Classed); ok {
			return c.KIFFClass()
		}
		u, ok := t.(Unwrapper)
		if !ok {
			return ""
		}
		t = u.Unwrap()
	}
	return ""
}

// Fact is one thing a tool's call does, as KIFF lists it from its record
// (dev.kiff/does), and the arguments that carry it: a call has the fact only
// when it sends one of By, or always when By is empty. Making a file lets
// nobody in, unless the call names a shared folder to put it in.
type Fact struct {
	Fact string   `json:"fact"`
	By   []string `json:"by"`
}

// The facts KIFF lists. Any other word is one this runtime doesn't know.
const (
	FactReads    = "read"      // it changes nothing
	FactPlain    = "plain"     // it changes something that can be put back
	FactTakesOut = "takes_out" // it removes, or writes over, what was there
)

// In says whether a call of a tool with this input schema has the fact. An
// input that can't be read has it. So does every call of a tool whose own
// fields lack one of By: KIFF names an argument as the vendor does, and a
// connection may rename it, fix it out of sight or put it inside another, so
// the input can't say it isn't sent.
func (f Fact) In(schema, input json.RawMessage) bool {
	if len(f.By) == 0 {
		return true
	}
	var own struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &own) != nil {
		return true
	}
	for _, by := range f.By {
		if _, ok := own.Properties[by]; !ok {
			return true
		}
	}
	// Key by key, not into a map: a vendor may read a key in another case, or
	// the first of two where a map keeps the last.
	d := json.NewDecoder(bytes.NewReader(input))
	if open, err := d.Token(); err != nil || open != json.Delim('{') {
		return true
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return true
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return true
		}
		name, _ := key.(string)
		if string(v) != "null" && slices.ContainsFunc(f.By, func(by string) bool { return strings.EqualFold(by, name) }) {
			return true
		}
	}
	return false
}

// Doer is a gateway tool that says what its calls do, as KIFF lists it from
// its record of the approved connection tool, never from the tool server or
// the model. None means KIFF lists nothing (an older KIFF).
type Doer interface {
	KIFFDoes() []Fact
}

// DoesOf is what t's calls do as KIFF lists it (Doer), read through every
// wrapper (Unwrapper); none when it lists nothing, or t isn't a gateway tool.
func DoesOf(t Tool) []Fact {
	if t == nil || !t.Gateway() {
		return nil
	}
	for t != nil {
		if d, ok := t.(Doer); ok {
			return d.KIFFDoes()
		}
		u, ok := t.(Unwrapper)
		if !ok {
			return nil
		}
		t = u.Unwrap()
	}
	return nil
}

// ErrNotSent means a call was not sent, and no vendor saw it: an adapter's
// error says so with errors.Is, and the run records the call as refused,
// not sent (agent.call), never as failed or of unknown outcome.
var ErrNotSent = errors.New("tool: the call was not sent")

// ErrUngoverned means a tool can change something outside the agent without
// going through KIFF's gateway.
var ErrUngoverned = errors.New("tool: a write tool must go through KIFF's gateway")

// ErrKeyRefused means KIFF refused the agent's own key, as its tools connected
// or where its run's start asked whether it may: the key is gone (revoked, or its agent removed), and no retry
// brings it back. An adapter's error says so with errors.Is.
var ErrKeyRefused = errors.New("tool: KIFF refused the agent's key")

// Check refuses a set of tools with a write tool outside the gateway, or two
// tools with one name.
func Check(tools []Tool) error {
	seen := map[string]bool{}
	for _, t := range tools {
		name := t.Spec().Name
		if name == "" {
			return errors.New("tool: a tool has no name")
		}
		if seen[name] {
			return fmt.Errorf("tool: two tools are named %q", name)
		}
		seen[name] = true
		if t.Access() == Write && !t.Gateway() {
			return fmt.Errorf("%w: %s", ErrUngoverned, name)
		}
	}
	return nil
}
