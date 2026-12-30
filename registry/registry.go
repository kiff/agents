// Package registry holds agents as stored definitions, and builds an agent
// from its definition for each request, for its tenant.
//
// A definition never holds the agent's KIFF key: only a reference to it,
// resolved within the tenant when the agent is built. Building also refuses a
// gateway the server doesn't know, so no definition can send its key, or its
// write calls, anywhere but KIFF's gateway.
package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/skill"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// MaxSize bounds a definition as stored (Encode), in bytes, so it always fits
// one item, with room for its keys: DynamoDB's limit is 400 KB.
const MaxSize = 300_000

// MaxDeferred bounds a definition's DeferredTools: a sanity bound on prefixes
// matched here, not a provider limit. Coach defers 18 (kiff/tafs#1029).
const MaxDeferred = 32

// MaxTrace bounds the tools a definition's Trace names, Whole and Inputs together: a sanity bound, not a limit
// anyone hits.
const MaxTrace = 64

// maxID bounds an agent's ID, and maxTenant a tenant.
const (
	maxID     = 128
	maxTenant = 256
)

// The speeds a definition runs at (Definition.Speed).
const (
	SpeedStandard = "standard"
	SpeedFast     = "fast"
)

// Definition is a stored agent: what it is told, which model at which price,
// where its tools are, what is kept of its runs, and what a run may spend.
type Definition struct {
	Tenant string `json:"tenant"`
	ID     string `json:"id"`

	// Instructions are the agent's system prompt, KIFF's skill included.
	Instructions string `json:"instructions"`

	// Model is the provider's model id, and Price what it charges.
	Model     string      `json:"model"`
	Price     model.Price `json:"price"`
	MaxTokens int64       `json:"max_tokens"`
	// Effort is how hard the model works ("low", "medium", "high", "xhigh",
	// "max"); empty is the provider's default (medium on Opus 5.5).
	Effort string `json:"effort,omitempty"`
	// Thinking "summarized" streams a summary of the model's thinking to
	// whoever follows a run, as it goes; empty keeps it hidden. Either way
	// the thinking is billed the same.
	Thinking string `json:"thinking,omitempty"`
	// Speed "fast" runs its turns at the provider's fast speed, at PriceFast,
	// when someone waits on the run: an owner's message, a trial or an eval,
	// never a schedule or an event. Empty or "standard": standard speed.
	Speed     string      `json:"speed,omitempty"`
	PriceFast model.Price `json:"price_fast"`

	// Gateway is the URL of KIFF's gateway the agent's tools come from.
	Gateway string `json:"gateway"`
	// KeyRef names the agent's KIFF key in the tenant's secrets. The key
	// itself is never stored here.
	KeyRef string `json:"key_ref"`

	// Keep is the keep rule for every kind of event its runs record.
	Keep session.Policy `json:"keep"`

	// MaxCost is the most a run may cost, in millionths of a US dollar.
	MaxCost int64 `json:"max_cost_micro_usd"`
	// MaxTurns bounds the model turns of a run; 0 means agent.DefaultMaxTurns.
	MaxTurns int `json:"max_turns,omitempty"`
	// MaxToolResult bounds what one tool result puts in the model's context,
	// in bytes, after JSON is compacted; 0 means agent.DefaultMaxToolResult.
	MaxToolResult int `json:"max_tool_result_bytes,omitempty"`
	// Trace is what each call's kept trace holds, by tool (agent.Trace); a trace is kept only under a Keep rule for
	// session.CallTrace. Tools are named exactly, each once, in Whole or Inputs.
	Trace agent.Trace `json:"trace,omitempty"`
	// History is how many of the session's finished runs the model gets
	// before a new one.
	History int `json:"history"`
	// HistoryTokens bounds what those runs' messages may take, in tokens
	// (estimated). In a chat, the runs that no longer fit, by count or by
	// size, are summarised by the model instead of dropped, and the summary
	// comes first (session.Summary). 0: no bound by size, and no summary.
	HistoryTokens int `json:"history_tokens,omitempty"`
	// Workspace gives each of the agent's runs a workspace: files and
	// commands, with no credentials and no way out (#86). Off unless set.
	Workspace bool `json:"workspace,omitempty"`
	// Show gives the agent the show tool: UI components in the owner's chat
	// (kiff/agents#91). Off unless set.
	Show bool `json:"show,omitempty"`
	// Files gives each of the agent's runs the deliver_file tool: a file the
	// run made, kept 30 days for everyone on the account (package files).
	// Off unless set.
	Files bool `json:"files,omitempty"`
	// ShowTypes are the cards the agent shows, when not show.Types: a taf's
	// own (show.TafTypes: ask_coach, to send a setting to Coach;
	// kiff/tafs#476, gap 15). It needs Show.
	ShowTypes []string `json:"show_types,omitempty"`
	// CoachTypes are Coach's own cards, when it's given some of show.Types
	// alone, each switched on when its turn comes: its show tool says
	// those and refuses any other (show.NewCoach). None is every type, as
	// Coach has always had them. It needs Show, and never goes with
	// ShowTypes, which are a taf's.
	CoachTypes []string `json:"coach_types,omitempty"`
	// PlanqueActions are the operations of planque the agent is given, when not every one (tool.PlanqueOperations): its
	// planque tool says those and refuses any other, a way of request's (server, api, browser) with request. None is every
	// one, as the tool has always offered. It needs planque.
	PlanqueActions []string `json:"planque_actions,omitempty"`
	// Wording are the claims the agent may make only once its run did them (show.Wording).
	Wording []show.Wording `json:"wording,omitempty"`
	// Drafts gives the agent the kiff_draft tool: submit a taf's KIFF draft,
	// whose claim secret the model never sees (kiff/agents#91). Off unless
	// set; the server must offer drafts.
	Drafts bool `json:"drafts,omitempty"`
	// Planque is the planque the agent asks for vendor access through
	// (kiff/agents#91), e.g. https://planque.kiff.dev. Off unless set; the
	// server must allow it, as it does gateways.
	Planque string `json:"planque,omitempty"`
	// Skills are the tenant's skills the agent may read when it needs them
	// (#101), each a stored version: the context carries their names and
	// descriptions, and the skill tool their text.
	Skills []skill.Ref `json:"skills,omitempty"`
	// DeferredTools are tool name prefixes, e.g. "tafs_": a tool whose name
	// starts with one stays out of the prompt until the model searches for
	// it (kiff/tafs#206), so an ordinary turn costs nothing more for it.
	DeferredTools []string `json:"deferred_tools,omitempty"`
	// OwnWords are what the taf's person wrote themselves while it was set up, for this version, as whoever made the
	// version kept them from the chat: never a model's words. A value a browser act types counts as theirs (FromRequest)
	// when it's whole in one of them, in that person's own runs and the runs nobody asked for (its schedule), as in what
	// the run's own person said (Agent.Said); never in another member's run of a shared taf. It changes whose word a
	// value is, never where it may go: the Card still decides that.
	OwnWords []OwnWord `json:"own_words,omitempty"`
	// OwnWordsBy is the KIFF subject of the person whose words OwnWords are. Required with them.
	OwnWordsBy string `json:"own_words_by,omitempty"`
	// DeferVendorTools defers every gateway tool that isn't KIFF's own
	// (kiff_*): a vendor's tools, which KIFF's gateway lists once a Card
	// covers them, mid-conversation for Setup's reads. Deferred, they stay
	// out of the cached prefix, so a conversation's cache doesn't start
	// over when they appear (#197).
	DeferVendorTools bool `json:"defer_vendor_tools,omitempty"`
	// CloseInText gives a run that would end on its tool results with no
	// text one more turn to write its closing message (agent.CloseInText),
	// as Setup's chat needs. Off for an agent whose quiet runs end silently.
	CloseInText bool `json:"close_in_text,omitempty"`
	// FollowUps gives the agent the follow_up tool: its own one-off
	// follow-ups, bounded by the server. Off unless set.
	FollowUps bool `json:"follow_ups,omitempty"`
	// YourStep gives the agent the your_step tool: it hands its owner a step
	// it may never take itself, prepared, and waits for "Done" or "Skip it"
	// (KIFF's hand-offs). Off unless set; the server must offer it.
	YourStep bool `json:"your_step,omitempty"`
	// Disclose puts a line saying an AI agent wrote it in each call that
	// writes outside the company, in the fields it names, whatever the model
	// wrote (agent.Disclosure). Nil: none.
	Disclose *agent.Disclosure `json:"disclose,omitempty"`
	// Credit is accepted, checked and kept, and never put in a call: since
	// 7 Nov no message carries a credit line ("Built with tafs."), on
	// WhatsApp, SMS or email (the owner's call). A definition that still
	// names one saves as before.
	Credit *agent.Disclosure `json:"credit,omitempty"`

	// Version is the number of the stored version this is (kiff/tafs#107),
	// set by the store: the live one on Get, 0 for an agent with no versions
	// yet. It is not part of what Digest covers.
	Version int `json:"version,omitempty"`
}

// The notes a store writes itself, in the words the owner reads in the
// version list: the definition an agent had before it had versions, and a
// Put on a versioned agent. A store can't tell what a Put changed (most only
// bring new instructions of ours), so its note names nothing that changed.
const (
	NoteFirst = "As it was set up"
	NotePut   = "It was updated"
)

// Version is one stored version of an agent (kiff/tafs#107): its
// definition is kept with it, and any one may go live, forward or back.
type Version struct {
	N int `json:"n"`
	// Note is what changed, in plain words.
	Note string `json:"note,omitempty"`
	// By is who made it: the owner's subject, or "setup". ByKind says which
	// kind that is, ByPerson or ByAgent, so no caller tells them apart by
	// the name.
	By      string    `json:"by,omitempty"`
	ByKind  string    `json:"by_kind,omitempty"`
	Created time.Time `json:"created"`
	// Digest is Digest(the version's definition).
	Digest string `json:"digest"`
	Live   bool   `json:"live"`
	// Revisions are the KIFF Card revisions this version needs live; empty
	// is the agent's current Cards.
	Revisions []string `json:"revisions,omitempty"`
	// Draft is the KIFF draft that proposes those revisions while it isn't
	// confirmed: a trial's writes are decided against its Cards.
	Draft string `json:"draft,omitempty"`
	// Cards are the KIFF Cards this version ran under, each at the revision
	// it had when the version went live: what going back to it restores.
	Cards []CardRevision `json:"cards,omitempty"`
	// Trials are the trials of this version that have ended, oldest first.
	Trials []TrialSummary `json:"trials,omitempty"`
}

// The kinds of a version's author.
const (
	ByPerson = "person"
	ByAgent  = "agent"
)

// Author is v with its ByKind set: as stored, or, for a version stored
// before kinds, "setup" is the setup agent and any other By a person.
func (v Version) Author() Version {
	switch {
	case v.ByKind != "" || v.By == "":
	case v.By == "setup":
		v.ByKind = ByAgent
	default:
		v.ByKind = ByPerson
	}
	return v
}

// CardRevision is one KIFF Card at one revision (kiff/tafs#107).
type CardRevision struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

// Switching marks an agent on its way to version N (kiff/tafs#107): the
// version's Card revision waits for its owner's confirmation in KIFF, and
// until the switch is done or dropped no run of the agent starts or goes on,
// so nothing runs with one version's definition under another's Cards.
// Trials still run: their writes go only under their own draft's Cards.
type Switching struct {
	N int `json:"n"`
	// Draft is the KIFF draft whose confirmation the switch waits for.
	Draft string `json:"draft,omitempty"`
	// Plain is a switch nobody has a Card to confirm for: whoever began it
	// goes on to live at once. Draft, if any, is then only the one the
	// version was made with.
	Plain bool      `json:"plain,omitempty"`
	At    time.Time `json:"at"`
}

// SwitchHalfway is how long a plain switch may stand before its other half
// comes. Past it the switch is over: the live version stays and runs again,
// whether or not anyone looks at the agent.
const SwitchHalfway = 5 * time.Minute

// Lapsed is whether the switch is over at now, though its mark is still
// stored. One that waits for a Card's confirmation never is.
func (sw Switching) Lapsed(now time.Time) bool {
	return sw.Plain && now.Sub(sw.At) >= SwitchHalfway
}

// SwitchUnderWay returns the switch that holds the agent at now, and whether
// there is one: a lapsed mark holds nothing.
func SwitchUnderWay(ctx context.Context, agents Agents, tenant, id string, now time.Time) (Switching, bool, error) {
	sw, on, err := agents.Switching(ctx, tenant, id)
	if err != nil || !on || sw.Lapsed(now) {
		return Switching{}, false, err
	}
	return sw, true, nil
}

// ErrSwitching means the agent is switching versions: no run of it starts
// or goes on, and its definition isn't replaced, until the switch is done or
// dropped.
var ErrSwitching = errors.New("registry: this agent is switching versions; nothing of it runs until the switch is done")

// ErrNoSwitch means the agent isn't switching to that version, so there is
// no switch whose draft to replace.
var ErrNoSwitch = errors.New("registry: this agent isn't switching to that version")

// ErrSwitchChanged means the switch kept changing while its draft was being
// replaced: read it again, then replace again.
var ErrSwitchChanged = errors.New("registry: the switch changed meanwhile")

// Trial is an agent's open trial of version N (kiff/tafs#173): the owner
// chats with that version under its own trial Card while the live version
// keeps its schedule and Cards. One per agent.
type Trial struct {
	Tenant string `json:"tenant"`
	Agent  string `json:"agent"`
	// ID tells this trial from one that replaced it, so ending an old one
	// never ends the new one.
	ID string `json:"id"`
	N  int    `json:"n"`
	// Draft is the KIFF draft of the trial's Card: its calls go under it.
	Draft string `json:"draft"`
	// Session is the trial's chat; empty until its first message.
	Session string    `json:"session,omitempty"`
	Started time.Time `json:"started"`
	// Used is when the owner last wrote in it: a trial idle for TrialIdle
	// ends.
	Used time.Time `json:"used"`
}

// TrialIdle is how long a trial lasts unused.
const TrialIdle = 7 * 24 * time.Hour

// Idle reports whether t has gone unused for TrialIdle at now.
func (t Trial) Idle(now time.Time) bool { return now.Sub(t.Used) >= TrialIdle }

// Ends is when t ends if it stays unused from now on.
func (t Trial) Ends() time.Time { return t.Used.Add(TrialIdle) }

// Why a trial ended.
const (
	TrialInstalled = "installed"
	TrialBack      = "back"
	TrialIdled     = "idle"
	TrialReplaced  = "replaced"
)

// TrialSummary is what a version keeps of a trial once it ends, its chat
// deleted: when, how it ended, and what its calls came to.
type TrialSummary struct {
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	Why     string    `json:"why"`
	Calls   int       `json:"calls"`
	Held    int       `json:"held"`
	Refused int       `json:"refused"`
}

// TrialCounts is what KIFF counted of a trial's calls: the source of a
// TrialSummary's numbers.
type TrialCounts struct {
	Calls, Held, Refused int
}

// ErrNoTrial means the agent has no open trial.
var ErrNoTrial = errors.New("registry: this agent has no open trial")

// ErrTrialOpen means the agent has an open trial already: end it first.
var ErrTrialOpen = errors.New("registry: this agent has an open trial")

// Halt is an agent's halt, or its tenant's: while On,
// no run of it starts or goes on. At is when the latest halt began, and is
// kept after a resume: a run created before it never runs, so nothing from
// before a halt comes back once it is resumed. Last is when it was last
// pressed: later than At where it was halted again while on, and zero on a
// row from before it was kept (Pressed).
type Halt struct {
	On   bool      `json:"on"`
	At   time.Time `json:"at,omitzero"`
	Last time.Time `json:"last,omitzero"`
}

// Pressed is when the halt was last pressed: a yes to resume given before it
// is not to this halt.
func (h Halt) Pressed() time.Time {
	if h.Last.After(h.At) {
		return h.Last
	}
	return h.At
}

// Again is the halt pressed once more at at, its At kept, and whether that
// changes it: a press told late moves nothing back.
func (h Halt) Again(at time.Time) (Halt, bool) {
	if !at.After(h.Pressed()) {
		return h, false
	}
	h.Last = at.UTC()
	return h, true
}

// LiftedBy says whether a resume that names before lifts the halt: only one
// pressed earlier. A resume that names no hour lifts whatever is on.
func (h Halt) LiftedBy(before time.Time) bool {
	return h.On && (before.IsZero() || h.Pressed().Before(before))
}

// Over is what holds for an agent given its own halt and its tenant's: it is
// halted while either is on, and nothing created before the later of the two
// runs. Resuming the tenant leaves an agent halted on its own halted.
func (h Halt) Over(tenant Halt) Halt {
	out := Halt{On: h.On || tenant.On, At: h.At}
	if tenant.At.After(out.At) {
		out.At = tenant.At
	}
	return out
}

// Before reports whether something created at t comes from before the
// latest halt, so it never runs, even once resumed.
func (h Halt) Before(t time.Time) bool { return !h.At.IsZero() && !t.After(h.At) }

// Tenant names the tenant itself, not one of its agents, in the halt calls:
// no agent's ID is empty.
const Tenant = ""

// ErrHalted means the agent, or its whole tenant, is halted: nothing of it
// runs until it is resumed, and what came before the halt never does.
var ErrHalted = errors.New("registry: this agent is halted; nothing of it runs until it is resumed")

// Digest is a definition's fingerprint, its version number aside: the same
// definition stored twice has the same digest.
func Digest(d Definition) (string, error) {
	d.Version = 0
	b, err := Encode(d)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// ErrNoFollowUps means a definition asks for follow-ups the server doesn't
// offer.
var ErrNoFollowUps = errors.New("registry: this server doesn't offer follow-ups")

// ErrNoYourStep means a definition asks for your_step the server doesn't
// offer.
var ErrNoYourStep = errors.New("registry: this server doesn't offer your_step")

// ErrNoVersion is a version the agent doesn't have.
var ErrNoVersion = errors.New("registry: no such version")

// ThinkingModels are the model ids, by prefix, that run adaptive thinking
// whether a request asks for it or not. Only on them does showing the
// thinking change what is shown and nothing else: elsewhere asking for it
// would turn thinking on, at its cost (Claude Opus 4.7 and 4.8), or be
// refused (Claude Haiku 4.5).
var ThinkingModels = []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-fable-5", "claude-mythos-5"}

// UpdatesModels are the model ids, by prefix, that write progress notes
// between tool calls, for thinking "updates". Claude Mythos 5 doesn't.
var UpdatesModels = []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-fable-5", "claude-mythos-5-1"}

func thinksAnyway(id string) bool { return hasPrefix(ThinkingModels, id) }

func hasPrefix(prefixes []string, id string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(id, p) })
}

// Check refuses a definition that can't be stored or run safely.
// OwnWord is one thing the person said at set-up: a message they typed (Said), or a question's answer they picked
// (Asked, Answered). Only Said and Answered are theirs.
type OwnWord struct {
	Said     string `json:"said,omitempty"`
	Asked    string `json:"asked,omitempty"`
	Answered string `json:"answered,omitempty"`
}

// The bounds of OwnWords: as many lines, and as much text in all, as a version keeps.
const (
	MaxOwnWords     = 200
	MaxOwnWordsText = 8000
)

// TheirWords are the words of OwnWords that are the person's own: each message they typed and each answer they picked.
func (d Definition) TheirWords() []string {
	var out []string
	for _, w := range d.OwnWords {
		for _, s := range []string{w.Said, w.Answered} {
			if strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func (d Definition) Check() error {
	n := 0
	for _, w := range d.OwnWords {
		n += len(w.Said) + len(w.Asked) + len(w.Answered)
		if (w.Said == "") == (w.Answered == "") || w.Said != "" && w.Asked != "" {
			return errors.New("registry: each of own_words is {said}, or {asked, answered}")
		}
	}
	if len(d.OwnWords) > 0 && strings.TrimSpace(d.OwnWordsBy) == "" {
		return errors.New("registry: own_words need own_words_by, whose words they are")
	}
	if len(d.OwnWords) > MaxOwnWords || n > MaxOwnWordsText {
		return fmt.Errorf("registry: own_words are at most %d, and %d bytes in all", MaxOwnWords, MaxOwnWordsText)
	}
	switch {
	case d.Tenant == "" || len(d.Tenant) > maxTenant:
		return fmt.Errorf("registry: a tenant is 1 to %d bytes", maxTenant)
	case !validID(d.ID):
		return fmt.Errorf("registry: an id is 1 to %d letters, digits, '-', '_' or '.'", maxID)
	case d.Model == "":
		return errors.New("registry: a model is required")
	case d.Price.Input <= 0 || d.Price.Output <= 0 || d.Price.CacheRead < 0 || d.Price.CacheWrite < 0 || d.Price.CacheWrite1h < 0:
		return errors.New("registry: a price needs positive input and output, and no negative cache price")
	case d.MaxTokens <= 0:
		return errors.New("registry: max tokens must be positive")
	case d.Effort != "" && !slices.Contains(model.Efforts, d.Effort):
		return fmt.Errorf("registry: effort is empty or one of %s", strings.Join(model.Efforts, ", "))
	case d.Thinking != "" && d.Thinking != model.ThinkingSummarized && d.Thinking != model.ThinkingUpdates:
		return fmt.Errorf("registry: thinking is empty, %q or %q", model.ThinkingSummarized, model.ThinkingUpdates)
	case d.Thinking != "" && !thinksAnyway(d.Model):
		return fmt.Errorf("registry: thinking is shown only for a model that thinks whether asked or not (%s)", strings.Join(ThinkingModels, ", "))
	case d.Thinking == model.ThinkingUpdates && !hasPrefix(UpdatesModels, d.Model):
		return fmt.Errorf("registry: thinking %q is only for a model that writes progress notes (%s)", model.ThinkingUpdates, strings.Join(UpdatesModels, ", "))
	case d.Speed != "" && d.Speed != SpeedStandard && d.Speed != SpeedFast:
		return errors.New(`registry: speed is empty, "standard" or "fast"`)
	case d.Speed == SpeedFast && (d.PriceFast.Input <= 0 || d.PriceFast.Output <= 0 || d.PriceFast.CacheRead < 0 || d.PriceFast.CacheWrite < 0 || d.PriceFast.CacheWrite1h < 0):
		return errors.New("registry: a fast agent needs its fast price: positive input and output, and no negative cache price")
	case d.Speed == SpeedFast && (d.PriceFast.Caches() != d.Price.Caches() || d.PriceFast.CachesAnHour() != d.Price.CachesAnHour()):
		return errors.New("registry: the fast price counts the cache as the standard price does")
	case d.KeyRef == "":
		return errors.New("registry: a reference to the agent's KIFF key is required")
	case d.MaxCost <= 0:
		return errors.New("registry: a run needs a cost cap")
	case d.MaxTurns < 0 || d.History < 0 || d.HistoryTokens < 0:
		return errors.New("registry: max turns and history are never negative")
	case d.MaxToolResult < 0 || d.MaxToolResult > MaxToolResultCeiling:
		return fmt.Errorf("registry: max_tool_result_bytes is 0 (the default) up to %d", MaxToolResultCeiling)
	}
	if u, err := url.Parse(d.Gateway); err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("registry: the gateway is an https URL")
	}
	if d.Planque != "" {
		if u, err := url.Parse(d.Planque); err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" {
			return errors.New("registry: planque is an https URL with no path")
		}
	}
	if err := d.Keep.Check(); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	if err := skill.CheckRefs(d.Skills); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	if len(d.DeferredTools) > MaxDeferred {
		return fmt.Errorf("registry: at most %d deferred tool prefixes", MaxDeferred)
	}
	for _, p := range d.DeferredTools {
		if p == "" || len(p) > 64 {
			return errors.New("registry: a deferred tool prefix is 1 to 64 characters")
		}
	}
	if err := checkTrace(d.Trace); err != nil {
		return err
	}
	if err := d.Disclose.Check(); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	if err := d.Credit.Check(); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	if len(d.ShowTypes) > 0 && !d.Show {
		return errors.New("registry: show_types needs show")
	}
	for i, t := range d.ShowTypes {
		if !slices.Contains(show.TafTypes, t) || slices.Contains(d.ShowTypes[:i], t) {
			return fmt.Errorf("registry: show_types names each of %s at most once, not %q", strings.Join(show.TafTypes, ", "), t)
		}
	}
	if len(d.CoachTypes) > 0 && !d.Show {
		return errors.New("registry: coach_types needs show")
	}
	if len(d.CoachTypes) > 0 && len(d.ShowTypes) > 0 {
		return errors.New("registry: coach_types are Coach's cards and show_types a taf's: never both")
	}
	coachTypes := slices.Concat(show.Types, show.CoachOnlyTypes)
	for i, t := range d.CoachTypes {
		if !slices.Contains(coachTypes, t) || slices.Contains(d.CoachTypes[:i], t) {
			return fmt.Errorf("registry: coach_types names each of %s at most once, not %q", strings.Join(coachTypes, ", "), t)
		}
		// A card only a named Coach has is told in the base's words alone: today's words never had it.
		if slices.Contains(show.CoachOnlyTypes, t) && !show.InBaseWords(d.CoachTypes) {
			return fmt.Errorf("registry: coach_types names %q, which a Coach is told in the base's words alone, beside cards that aren't all in them", t)
		}
	}
	if len(d.PlanqueActions) > 0 && d.Planque == "" {
		return errors.New("registry: planque_actions needs planque")
	}
	for i, op := range d.PlanqueActions {
		if !slices.Contains(tool.PlanqueOperations, op) || slices.Contains(d.PlanqueActions[:i], op) {
			return fmt.Errorf("registry: planque_actions names each of %s at most once, not %q", strings.Join(tool.PlanqueOperations, ", "), op)
		}
		if slices.Contains(tool.PlanqueWays, op) && !slices.Contains(d.PlanqueActions, "request") {
			return fmt.Errorf("registry: planque_actions gives %s, a way of request's, without request", op)
		}
	}
	if err := show.CheckWording(d.Wording); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	// Bound what is stored, not the raw text: encoding can make a string
	// several times longer (a control character becomes six bytes).
	b, err := Encode(d)
	if err != nil {
		return err
	}
	if len(b) > MaxSize {
		return fmt.Errorf("registry: the definition is %d bytes stored, more than %d; shorten its instructions", len(b), MaxSize)
	}
	return nil
}

// Encode is a definition as stores keep it: JSON, without escaping '<', '>'
// and '&', which instructions are full of. Check bounds its size.
func Encode(d Definition) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func validID(id string) bool {
	if id == "" || len(id) > maxID {
		return false
	}
	for _, c := range []byte(id) {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// ErrSkillNotNamed means a run or a session asked for a skill the definition
// doesn't name ("name@version", exactly): refused, nothing added.
var ErrSkillNotNamed = errors.New("registry: the definition doesn't name that skill")

// CheckSessionSkills refuses skills ("name@version") the definition doesn't
// name, by name and version both, or an empty or repeated one.
func (d Definition) CheckSessionSkills(skills []string) error {
	seen := map[string]bool{}
	for _, s := range skills {
		if s == "" || seen[s] {
			return fmt.Errorf("%w: %q named badly or twice", ErrSkillNotNamed, s)
		}
		seen[s] = true
		if !slices.ContainsFunc(d.Skills, func(r skill.Ref) bool { return r.String() == s }) {
			return fmt.Errorf("%w: %s", ErrSkillNotNamed, s)
		}
	}
	return nil
}

// CatalogSkills are the definition's skills any session may read: all but
// the named-only ones (skill.Ref.NamedOnly), in the definition's order.
func (d Definition) CatalogSkills() []skill.Ref {
	var out []skill.Ref
	for _, r := range d.Skills {
		if !r.NamedOnly {
			out = append(out, r)
		}
	}
	return out
}

// SessionRefs are the definition's skills the session loaded, in the
// definition's order.
func (d Definition) SessionRefs(skills []string) []skill.Ref {
	var out []skill.Ref
	for _, r := range d.Skills {
		if slices.Contains(skills, r.String()) {
			out = append(out, r)
		}
	}
	return out
}

// ErrSkillsLimited means a run or the agent's service asked to add a skill
// to a session after its first run that it may not take there: a named-only
// skill, or any skill on a session whose limit keeps it to its own
// (session.Only). Nothing is added.
var ErrSkillsLimited = errors.New("registry: that skill can't be added to this session")

// CheckAddSkills refuses adding to a session that holds have the skills of
// add it doesn't hold yet, when one is named-only, or when the session is
// limited to its own skills (onlyOwn). Adding one it holds changes nothing,
// so it is never refused here.
func (d Definition) CheckAddSkills(have, add []string, onlyOwn bool) error {
	for _, s := range add {
		if slices.Contains(have, s) {
			continue
		}
		if onlyOwn {
			return fmt.Errorf("%w: the session keeps to its own skills (%s)", ErrSkillsLimited, s)
		}
		if slices.ContainsFunc(d.Skills, func(r skill.Ref) bool { return r.NamedOnly && r.String() == s }) {
			return fmt.Errorf("%w: %s is named only when a session opens", ErrSkillsLimited, s)
		}
	}
	return nil
}

// SessionSkillText is the bodies of the session's skills (Session.Skills)
// for the context, after the definition's instructions: in the definition's
// order, never the order they were picked in, so the prefix is the same for
// every conversation that loaded the same set; each as "# Skill: <name>"
// and its body. Only skills the definition names are read.
func SessionSkillText(ctx context.Context, store skill.Store, tenant string, d Definition, skills []string) (string, error) {
	var refs []skill.Ref
	for _, r := range d.Skills {
		if slices.Contains(skills, r.String()) {
			refs = append(refs, r)
		}
	}
	return skillText(ctx, store, tenant, refs)
}

// AddedSkillText is SessionSkillText for skills added mid-conversation: in
// the order they were added (the session's), never the definition's, so
// each addition is appended after the last and the cached prefix holds
// (#312). Only skills the definition names are read.
func AddedSkillText(ctx context.Context, store skill.Store, tenant string, d Definition, added []string) (string, error) {
	var refs []skill.Ref
	for _, s := range added {
		for _, r := range d.Skills {
			if r.String() == s {
				refs = append(refs, r)
			}
		}
	}
	return skillText(ctx, store, tenant, refs)
}

func skillText(ctx context.Context, store skill.Store, tenant string, refs []skill.Ref) (string, error) {
	var out strings.Builder
	for _, r := range refs {
		p, err := store.Get(ctx, tenant, r.Name, r.Version)
		if err != nil {
			return "", fmt.Errorf("skill %s: %w", r, err)
		}
		out.WriteString("\n\n# Skill: " + p.Name + "\n" + p.Body)
	}
	return out.String(), nil
}

// ErrNoSkills means a definition names skills and the builder has no store
// to read them from.
var ErrNoSkills = errors.New("registry: the agent names skills and none can be read here")

// LoadSkills reads the packages a definition names, in its order. A version
// the tenant doesn't have is an error naming it: a definition is stored only
// with skills that exist (the server checks), and a version never changes.
func LoadSkills(ctx context.Context, store skill.Store, tenant string, refs []skill.Ref) ([]skill.Package, error) {
	if store == nil {
		return nil, ErrNoSkills
	}
	ps := make([]skill.Package, 0, len(refs))
	for _, r := range refs {
		p, err := store.Get(ctx, tenant, r.Name, r.Version)
		if err != nil {
			return nil, fmt.Errorf("registry: skill %s: %w", r, err)
		}
		ps = append(ps, p)
	}
	return ps, nil
}

// ErrNotFound means the tenant has no agent with that ID.
var ErrNotFound = errors.New("registry: no such agent")

// Agents stores definitions. Every call is scoped by tenant: another tenant's
// agent is never found, listed or deleted.
type Agents interface {
	// Put stores d, replacing the tenant's definition with its ID.
	Put(ctx context.Context, d Definition) error
	// Get returns the tenant's definition, or ErrNotFound.
	Get(ctx context.Context, tenant, id string) (Definition, error)
	// List returns the tenant's definitions, by ID.
	List(ctx context.Context, tenant string) ([]Definition, error)
	// Delete removes the tenant's definition, its versions, its switching
	// mark and its open trial's mark. Deleting one
	// that isn't there is not an error, so a retry is safe.
	Delete(ctx context.Context, tenant, id string) error

	// PutVersion stores d as the agent's next version, with v's note, author,
	// revisions and draft, and returns its number. It doesn't change which
	// version is live. An agent stored before versions gets its live
	// definition kept as version 1 first. ErrNotFound for an agent not stored.
	PutVersion(ctx context.Context, d Definition, v Version) (int, error)
	// Versions lists the agent's versions, oldest first, the live one marked.
	Versions(ctx context.Context, tenant, id string) ([]Version, error)
	// VersionsOf is Versions for an agent whose live definition the caller has
	// read already, so it isn't read again: live.Version is marked live.
	VersionsOf(ctx context.Context, live Definition) ([]Version, error)
	// GetVersion returns version n's definition (its Version set to n), or
	// ErrNoVersion.
	GetVersion(ctx context.Context, tenant, id string, n int) (Definition, error)
	// Switch makes version n live: Get returns it from then on. Forward or
	// back, to any version the agent has; ErrNoVersion otherwise.
	Switch(ctx context.Context, tenant, id string, n int) error

	// SetCards records the KIFF Cards version n runs under, replacing what
	// was recorded; ErrNoVersion for a version the agent doesn't have.
	SetCards(ctx context.Context, tenant, id string, n int, cards []CardRevision) error
	// BeginSwitch marks the agent as switching to sw.N and returns the mark
	// as stored. Again for the same N keeps the first mark; for another N,
	// ErrSwitching. A mark that has lapsed at sw.At is replaced, whatever its
	// N. ErrNotFound for an agent not stored.
	BeginSwitch(ctx context.Context, tenant, id string, sw Switching) (Switching, error)
	// SwitchDraft replaces the KIFF draft a switch to n waits for (one that
	// was plain waits from then on), keeping
	// the mark, so nothing of the agent runs in between (kiff/tafs#107: the
	// version's Cards drafted again). ErrNoSwitch when it isn't switching to n.
	SwitchDraft(ctx context.Context, tenant, id string, n int, draft string) (Switching, error)
	// Switching returns the agent's mark, lapsed or not, and whether it has
	// one: SwitchUnderWay is what holds the agent.
	Switching(ctx context.Context, tenant, id string) (Switching, bool, error)
	// TenantSwitching returns the marks of all the tenant's agents that have
	// one, by agent ID, lapsed or not.
	TenantSwitching(ctx context.Context, tenant string) (map[string]Switching, error)
	// EndSwitch removes the agent's mark; none is not an error.
	EndSwitch(ctx context.Context, tenant, id string) error

	// Halt halts the agent id, or the tenant itself for Tenant, from at, and
	// returns the halt as stored. Halting what is halted already keeps the
	// first halt's At and moves its Last. ErrNotFound for an agent not stored. Delete removes
	// an agent's halt; the tenant's stays.
	Halt(ctx context.Context, tenant, id string, at time.Time) (Halt, error)
	// Resume ends the halt of id (or of the tenant, for Tenant), keeping its
	// At, and returns it as stored, with whether this call lifted it. With a
	// before, only a halt last pressed earlier is lifted, checked in the write
	// itself. Resuming what isn't halted, or was pressed since, is not an error.
	Resume(ctx context.Context, tenant, id string, before time.Time) (h Halt, lifted bool, err error)
	// Halted returns the halt of id (or of the tenant, for Tenant): the zero
	// Halt if it was never halted.
	Halted(ctx context.Context, tenant, id string) (Halt, error)
	// TenantHalts returns every halt the tenant's agents have, on or lifted, by
	// agent ID, and the tenant's own under Tenant. An agent that was never
	// halted isn't in it.
	TenantHalts(ctx context.Context, tenant string) (map[string]Halt, error)
	// OpenTrial stores t as the agent's open trial, only while it has none:
	// ErrTrialOpen when one is open (even the same), ErrNotFound for an agent
	// not stored. Two opens at once give one trial.
	OpenTrial(ctx context.Context, t Trial) error
	// TouchTrial records that the agent's open trial was used at used, only
	// while it is still trialID: ErrNoTrial when it ended or another
	// replaced it, so a message never brings back a trial or overwrites
	// another.
	TouchTrial(ctx context.Context, tenant, id, trialID string, used time.Time) error
	// Trial returns the agent's open trial, and whether it has one.
	Trial(ctx context.Context, tenant, id string) (Trial, bool, error)
	// TenantTrials returns the tenant's open trials, by agent ID.
	TenantTrials(ctx context.Context, tenant string) (map[string]Trial, error)
	// Trials lists every open trial, of every tenant, for the sweep that
	// ends idle ones.
	Trials(ctx context.Context) ([]Trial, error)
	// EndTrial removes the agent's open trial if it is still trialID; another
	// one, or none, is left as it is, and is not an error.
	EndTrial(ctx context.Context, tenant, id, trialID string) error
	// AddTrialSummary records an ended trial on version n; ErrNoVersion for a
	// version the agent doesn't have.
	AddTrialSummary(ctx context.Context, tenant, id string, n int, s TrialSummary) error
}

// Halts is what holds for agent id: its own halt over its tenant's.
func Halts(ctx context.Context, a Agents, tenant, id string) (Halt, error) {
	own, err := a.Halted(ctx, tenant, id)
	if err != nil {
		return Halt{}, err
	}
	all, err := a.Halted(ctx, tenant, Tenant)
	if err != nil {
		return Halt{}, err
	}
	return own.Over(all), nil
}

// Secrets resolves the reference to an agent's KIFF key. An implementation
// resolves ref only within tenant: no reference reaches another tenant's key.
type Secrets interface {
	Key(ctx context.Context, tenant, ref string) (string, error)
}

// ErrGateway means a definition names a gateway the server doesn't allow.
var ErrGateway = errors.New("registry: the gateway is not one this server allows")

// ErrPlanqueActions means a definition gives some of planque's operations alone, and this build's planque tool can't
// offer fewer than all: it's refused, never given more than the definition says.
var ErrPlanqueActions = errors.New("registry: the agent is given some of planque's operations, and this build's planque offers every one")

// ErrNoDrafts means a definition asks for the draft tool this build can't
// give.
var ErrNoDrafts = errors.New("registry: the agent needs the draft tool, and this build has none")

// ErrPlanque means a definition names a planque the server doesn't allow.
var ErrPlanque = errors.New("registry: the planque is not one this server allows")

// ErrNoWorkspace means a definition asks for a workspace this build can't
// give: the server has none, or the agent is built for no run.
var ErrNoWorkspace = errors.New("registry: the agent needs a workspace, and this build has none")

// ErrNoFiles means a definition asks for deliver_file a run's build can't
// give: the server keeps no delivered files. A build for no run goes without it.
var ErrNoFiles = errors.New("registry: the agent delivers files, and this build keeps none")

// Builder builds agents from their definitions, once per request.
type Builder struct {
	Agents  Agents
	Secrets Secrets
	Model   model.Model
	// Gateways are the gateway URLs a definition may name, exactly.
	Gateways []string
	// Connect lists the tools a gateway offers the tenant's agent, whose KIFF
	// key is key. A warm session (kiff.Sessions) is kept per tenant, agent and
	// key, so all three are given.
	Connect func(ctx context.Context, tenant, agent, gateway, key string) ([]tool.Tool, error)
	// Own, when set, returns the tools an agent has besides its gateway's,
	// such as its memory.
	Own func(tenant, agent string, version int) []tool.Tool
	// Workspace, when set, returns the workspace tool for one run of an
	// agent whose definition asks for one.
	Workspace func(tenant, run string) tool.Tool
	// DeliverFile, when set, returns the deliver_file tool for one run of an
	// agent whose definition asks for it.
	DeliverFile func(tenant, agent, run string) tool.Tool
	// Outcome, when set, returns the request_outcome tool for one run of an
	// agent: nil for a run whose caller named no outcomes (tool/outcome).
	Outcome func(ctx context.Context, tenant, agent, run string) (tool.Tool, error)
	// Result, when set, returns the result tool for one run of an agent: nil
	// for a run a person's chat or a door started (tool/result).
	Result func(ctx context.Context, tenant, agent, run string) (tool.Tool, error)
	// FollowUp, when set, returns the follow-up tool for an agent whose
	// definition asks for one, at its version.
	FollowUp func(tenant, agent string, version int) tool.Tool
	// Drafts, when set, returns the draft tool for an agent whose KIFF key
	// is key.
	Drafts func(tenant, key string) tool.Tool
	// YourStep returns the your_step tool for an agent whose KIFF key is key.
	// Nil: the server doesn't offer it.
	YourStep func(key string) tool.Tool
	// Planques are the planque URLs a definition may name, exactly.
	Planques []string
	// Planque returns the planque tool for an agent whose KIFF key is key,
	// reading through the gateway at gateway (kiff/tafs#138).
	Planque func(base, gateway, tenant, key string) tool.Tool
	// Skills holds the tenants' skill packages, for definitions that name
	// some (#101). Without it, such a definition doesn't build.
	Skills skill.Store
}

// Build returns the tenant's agent, ready to run, and the definition it was
// built from (its keep rules and history size are the caller's to apply).
// Its gateway tools are listed now, so a run sees what its Cards reach today.
// An agent whose definition asks for a workspace is built only for a run,
// with BuildRun.
func (b *Builder) Build(ctx context.Context, tenant, id string) (agent.Agent, Definition, error) {
	return b.BuildRun(ctx, tenant, id, "")
}

// BuildRun is Build for one run of the agent: one whose definition asks for
// a workspace gets that run's.
func (b *Builder) BuildRun(ctx context.Context, tenant, id, run string) (agent.Agent, Definition, error) {
	return b.BuildVersion(ctx, tenant, id, run, 0)
}

// BuildVersion is BuildRun for version n of the agent, not the live one: a
// trial of a version that isn't live yet (kiff/tafs#107). 0 is the live one.
func (b *Builder) BuildVersion(ctx context.Context, tenant, id, run string, n int) (agent.Agent, Definition, error) {
	var d Definition
	var err error
	// Its steps' times, for where a run's start went (session.TurnTiming.Start).
	var spans []session.Span
	last := time.Now()
	mark := func(name string) {
		now := time.Now()
		spans = append(spans, session.Span{Name: name, MS: now.Sub(last).Milliseconds()})
		last = now
	}
	if n > 0 {
		d, err = b.Agents.GetVersion(ctx, tenant, id, n)
	} else {
		d, err = b.Agents.Get(ctx, tenant, id)
	}
	if err != nil {
		return agent.Agent{}, Definition{}, err
	}
	if d.Tenant != tenant || d.ID != id {
		return agent.Agent{}, Definition{}, fmt.Errorf("registry: the store returned agent %q of another tenant or id", d.ID)
	}
	mark("definition")
	if err := d.Check(); err != nil {
		return agent.Agent{}, d, err
	}
	if !slices.Contains(b.Gateways, d.Gateway) {
		return agent.Agent{}, d, ErrGateway
	}
	// Like the gateway, a planque is checked before the key is looked up.
	if d.Planque != "" && (b.Planque == nil || !slices.Contains(b.Planques, d.Planque)) {
		return agent.Agent{}, d, ErrPlanque
	}
	key, err := b.Secrets.Key(ctx, tenant, d.KeyRef)
	if err != nil {
		return agent.Agent{}, d, fmt.Errorf("registry: the agent's KIFF key: %w", err)
	}
	mark("key")
	// The gateway client marks its handshake ("handshake"); "connect" is then the rest: its tool list.
	tools, err := b.Connect(session.WithMark(ctx, mark), tenant, id, d.Gateway, key)
	if err != nil {
		return agent.Agent{}, d, err
	}
	mark("connect")
	if b.Own != nil {
		tools = append(tools, b.Own(tenant, id, d.Version)...)
	}
	if d.FollowUps {
		if b.FollowUp == nil {
			return agent.Agent{}, d, ErrNoFollowUps
		}
		tools = append(tools, b.FollowUp(tenant, id, d.Version))
	}
	if d.YourStep {
		if b.YourStep == nil {
			return agent.Agent{}, d, ErrNoYourStep
		}
		tools = append(tools, b.YourStep(key))
	}
	var draftTool tool.Tool
	if d.Drafts {
		if b.Drafts == nil {
			return agent.Agent{}, d, ErrNoDrafts
		}
		draftTool = b.Drafts(tenant, key)
		// A Coach told the base's words for its cards (show.InBaseWords) is the fresh Coach's base: its draft tool is told
		// the base's words too, and never where its show tool is told today's.
		if based, ok := draftTool.(interface{ Base() tool.Tool }); ok && show.InBaseWords(d.CoachTypes) {
			draftTool = based.Base()
		}
		tools = append(tools, draftTool)
	}
	if d.Show {
		s := show.New(d.ShowTypes...)
		if len(d.CoachTypes) > 0 {
			s = show.NewCoach(d.CoachTypes...)
		}
		if p, ok := draftTool.(show.Previewer); ok {
			s = s.Asking(p) // a change to a taf's rules is shown as KIFF says they'd stand
		}
		tools = append(tools, s)
	}
	if d.Planque != "" {
		pt := b.Planque(d.Planque, d.Gateway, tenant, key)
		if len(d.PlanqueActions) > 0 {
			only, ok := pt.(interface{ Only(...string) tool.Tool })
			if !ok {
				return agent.Agent{}, d, ErrPlanqueActions
			}
			pt = only.Only(d.PlanqueActions...)
		}
		tools = append(tools, pt)
		// The draft tool checks a draft against the taf's grants, as the
		// setup agent's planque lists them: a Card must cover every tool given.
		if c, ok := draftTool.(interface{ CheckGrants(tool.Granted) }); ok {
			if g, ok := pt.(tool.Granted); ok {
				c.CheckGrants(g)
			}
		}
	}
	if d.Workspace {
		if b.Workspace == nil || run == "" {
			return agent.Agent{}, d, ErrNoWorkspace
		}
		tools = append(tools, b.Workspace(tenant, run))
	}
	// A build for no run (a check's probe, a describe) delivers nothing: it goes without deliver_file
	// rather than refusing, so a taf with files still checks its work.
	if d.Files && run != "" {
		if b.DeliverFile == nil {
			return agent.Agent{}, d, ErrNoFiles
		}
		tools = append(tools, b.DeliverFile(tenant, id, run))
	}
	// A run its caller named outcomes for answers with one of them, and with nothing else.
	if b.Outcome != nil && run != "" {
		t, err := b.Outcome(ctx, tenant, id, run)
		if err != nil {
			return agent.Agent{}, d, err
		}
		if t != nil {
			tools = append(tools, t)
		}
	}
	// A run no person's chat started (an app's event, its timetable, Run now) hands back what it found as a card.
	// Coach, which drafts tafs, answers in its chat alone.
	if b.Result != nil && run != "" && !d.Drafts {
		t, err := b.Result(ctx, tenant, id, run)
		if err != nil {
			return agent.Agent{}, d, err
		}
		if t != nil {
			tools = append(tools, t)
		}
	}
	system := d.Instructions
	if refs := d.CatalogSkills(); len(refs) > 0 {
		ps, err := LoadSkills(ctx, b.Skills, tenant, refs)
		if err != nil {
			return agent.Agent{}, d, err
		}
		// Instructions that map their skills already (Coach's core) aren't
		// given the catalog too: one map, and no invitation to read again a
		// skill the instructions say is loaded. The read_skill tool stays.
		if !skill.Mapped(d.Instructions, ps) {
			system += "\n\n" + skill.Catalog(ps)
		}
		tools = append(tools, skill.NewTool(ps))
	}
	mark("tools and skills")
	a := agent.Agent{Tenant: tenant, ID: id, Model: b.Model, ModelID: d.Model, Price: d.Price, PriceFast: d.PriceFast, StartSpans: spans,
		MaxTokens: d.MaxTokens, Effort: d.Effort, Thinking: d.Thinking, System: system, Tools: tools, Deferred: d.DeferredTools, DeferVendor: d.DeferVendorTools,
		MaxCost: d.MaxCost, MaxTurns: d.MaxTurns, MaxToolResult: d.MaxToolResult, Trace: d.Trace, CloseInText: d.CloseInText, Disclose: d.Disclose, Wording: show.Claims(d.Wording)}
	if err := a.Check(); err != nil {
		return agent.Agent{}, d, err
	}
	return a, d, nil
}

// MaxToolResultCeiling is the most a definition may let one tool result
// put in the model's context: a runaway export stays bounded.
const MaxToolResultCeiling = 256 << 10

// checkTrace refuses a trace that names a tool twice, in one list or both, an empty name, or more than MaxTrace tools.
func checkTrace(t agent.Trace) error {
	names := append(slices.Clone(t.Whole), t.Inputs...)
	if len(names) > MaxTrace {
		return fmt.Errorf("registry: a trace names at most %d tools", MaxTrace)
	}
	seen := map[string]bool{}
	for _, n := range names {
		switch {
		case n == "" || len(n) > 128:
			return errors.New("registry: a trace tool's name is 1 to 128 characters")
		case seen[n]:
			return fmt.Errorf("registry: the trace names %s once, kept whole or as input", n)
		}
		seen[n] = true
	}
	return nil
}
