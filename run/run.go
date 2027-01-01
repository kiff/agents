// Package run is one execution of an agent: one owner message, or one
// scheduled or triggered job. A run has a stable ID and a status for its whole
// life, through any number of pauses, and lives in a session, the thread of
// runs it belongs to. A run pauses when KIFF holds at least one of its calls;
// what it waits for are its requirements, one per held call.
//
// Requirements and the turn a run paused in belong to the run, not to its
// events, so the keep rules never drop them before the run ends: continuing
// never depends on what was kept.
package run

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kiff/agents/attach"
	"github.com/kiff/agents/model"
	"github.com/kiff/cloud/contract"
)

// Status is where a run is. COMPLETED, ERROR and CANCELLED are final.
type Status string

const (
	Pending   Status = "PENDING"   // stored, not yet claimed by an invocation
	Running   Status = "RUNNING"   // claimed, under a lease
	Paused    Status = "PAUSED"    // KIFF holds at least one of its calls
	Completed Status = "COMPLETED" // the agent answered, or a cap stopped it; Stop says which
	Error     Status = "ERROR"     // it failed, its lease ran out, or no invocation claimed it in time
	Cancelled Status = "CANCELLED" // cancelled; it doesn't undo what a tool already did
)

// The StopWhy of a run that stopped at what KIFF held for it, one it pays for, not at
// the agent's own limit: its share of the day's ceiling, with some left for another
// run, or the last of it. Stop stays cost_cap, the word every client reads.
const (
	StopShare     = "allowance_share"
	StopAllowance = "allowance_used"
)

// StopContextOverflow is the Stop of an ERROR run that failed because what it
// had to read grew past the model's context window (model.ErrContextOverflow):
// told apart from other failures, since a run handed the same work would
// only outgrow it again.
const StopContextOverflow = "context_overflow"

// AIUnavailable is the Error of a run that stopped because the AI provider
// refused us for our own account's balance (model.ErrProviderBalance): words
// the person reads as they are, in two sentences (tafs cloud shows two). Its
// ErrorCode is "ai_unavailable". A failed run uses no credits (KIFF counts it
// free), so the words can say so.
const AIUnavailable = "Our AI provider isn't serving us right now, so this stopped and used none of your credits. It's on our side, not yours: try again a little later."

// AILimitAccount is the Error of a run that stopped because its account's
// share of the day's AI spend is used (model.ErrBackupShareSpent): the provider
// was serving, our own daily limit for the account stopped the turn. Its
// ErrorCode is "ai_limit_account", and the run's answer carries when the limit
// resets (ResetsAt), for the client to say in the person's own time. These
// words, for a client that doesn't know the code, name the reset in UTC.
const AILimitAccount = "This account has reached today's AI limit, so this stopped and used none of your credits. It can go on after midnight UTC."

// AILimitService is the Error of a run that stopped because the whole day's AI
// spend is used (model.ErrBackupCapped, not one account's share): on our side,
// for every account. Its ErrorCode is "ai_limit_service", with ResetsAt.
const AILimitService = "We've reached today's AI capacity, so this stopped and used none of your credits. It's on our side, not yours: it can go on after midnight UTC."

// ErrorCode is the code of a run's Error that a client may treat apart from
// its words: "ai_unavailable" for AIUnavailable, "ai_limit_account" for
// AILimitAccount, "ai_limit_service" for AILimitService, otherwise "".
func ErrorCode(err string) string {
	switch err {
	case AIUnavailable:
		return "ai_unavailable"
	case AILimitAccount:
		return "ai_limit_account"
	case AILimitService:
		return "ai_limit_service"
	}
	return ""
}

// ResetsAt is when a run that stopped at a daily AI limit (AILimitAccount,
// AILimitService) may go on: the next midnight UTC after it ended, when the
// day's spend starts again (the day is the UTC date, model's Spend). Zero for
// any other run.
func ResetsAt(r Run) time.Time {
	switch r.Error {
	case AILimitAccount, AILimitService:
	default:
		return time.Time{}
	}
	at := r.Ended
	if at.IsZero() {
		at = r.Updated
	}
	if at.IsZero() {
		return time.Time{}
	}
	day := at.UTC().Truncate(24 * time.Hour)
	return day.Add(24 * time.Hour)
}

// Final reports whether a run in this status can change no more.
func (s Status) Final() bool { return s == Completed || s == Error || s == Cancelled }

// Requester is who asked for a run (#219): a member of the account, a
// door's sender, or a manager acting on someone's work. The agent acts on
// its own Cards whoever asks; the requester is whose thread the run is in,
// and who it is attributed to. The caller names it, from the person's own
// signed-in session or the door's checked sender.
type Requester struct {
	Kind RequesterKind `json:"kind"`
	ID   string        `json:"id"`
}

// RequesterKind is what kind of requester asked.
type RequesterKind string

const (
	ByMember  RequesterKind = "member"  // a person on the account, by their KIFF subject
	ByDoor    RequesterKind = "door"    // a door's sender, by the door's id for them
	ByManager RequesterKind = "manager" // a manager acting on someone's work, by their KIFF subject
	// ByAgent is another agent of the account asking on its own, by its
	// agent id: Coach handing a taf a task. Its chats are its own, so no
	// person lists them, and it isn't a person the account is asked about.
	ByAgent RequesterKind = "agent"
)

// requesterKey keys a run's requester on a context.
type requesterKey struct{}

// WithRequester marks ctx with the run's requester: set by the runner from
// the stored run, never by the model, so a tool acts for whoever asked
// (#219).
func WithRequester(ctx context.Context, q Requester) context.Context {
	return context.WithValue(ctx, requesterKey{}, q)
}

// RequesterFrom is the requester ctx is marked with, and whether it is.
func RequesterFrom(ctx context.Context) (Requester, bool) {
	q, ok := ctx.Value(requesterKey{}).(Requester)
	return q, ok
}

// deliverToKey keys the requester's saved delivery address on a context.
type deliverToKey struct{}

// WithDeliverTo marks ctx with the run's DeliverTo: set by the runner from
// the stored run, so the tool that drafts a Card writes it there and the
// model never sees it.
func WithDeliverTo(ctx context.Context, a contract.CardAddress) context.Context {
	return context.WithValue(ctx, deliverToKey{}, a)
}

// DeliverToFrom is the saved address ctx is marked with, and whether it is.
func DeliverToFrom(ctx context.Context) (contract.CardAddress, bool) {
	a, ok := ctx.Value(deliverToKey{}).(contract.CardAddress)
	return a, ok
}

// grantKey keys a run's grant on a context.
type grantKey struct{}

// WithGrant marks ctx with the run's grant: set by the runner from the
// stored run, so each gateway call carries who asked.
func WithGrant(ctx context.Context, grant string) context.Context {
	return context.WithValue(ctx, grantKey{}, grant)
}

// GrantFrom is the grant ctx is marked with, or "".
func GrantFrom(ctx context.Context) string {
	g, _ := ctx.Value(grantKey{}).(string)
	return g
}

// Ref names the run a tool is called in: its session and its ID. Set by the
// runner, never by the model.
type Ref struct{ Session, Run string }

type refKey struct{}

// WithRef marks ctx with the run it belongs to.
func WithRef(ctx context.Context, r Ref) context.Context {
	return context.WithValue(ctx, refKey{}, r)
}

// RefFrom is the run ctx is marked with, and whether it is.
func RefFrom(ctx context.Context) (Ref, bool) {
	r, ok := ctx.Value(refKey{}).(Ref)
	return r, ok
}

type doneKey struct{}

// WithDone marks ctx with the calls the run has made that acted and went
// through so far (Run.Done, and the ones made since it was last stored): what
// a tool that names the run's own work reads (your_step's prepared_by).
func WithDone(ctx context.Context, done []Done) context.Context {
	return context.WithValue(ctx, doneKey{}, done)
}

// DoneFrom is the run's calls that went through, as ctx is marked with them.
func DoneFrom(ctx context.Context) []Done {
	d, _ := ctx.Value(doneKey{}).([]Done)
	return d
}

// MaxRequesterID is the longest requester ID.
const MaxRequesterID = 200

// Key is the requester as a session's owner: "member:<subject>". Empty for
// no requester.
func (q Requester) Key() string {
	if q.ID == "" {
		return ""
	}
	return string(q.Kind) + ":" + q.ID
}

// Valid reports whether q names a requester of a known kind. An ID has no
// ":" (a key's separator) and no "|" (the stores' separator in keys).
func (q Requester) Valid() bool {
	switch q.Kind {
	case ByMember, ByDoor, ByManager, ByAgent:
	default:
		return false
	}
	return q.ID != "" && len(q.ID) <= MaxRequesterID && !strings.ContainsAny(q.ID, ":|\n")
}

// Trigger is what started a run.
type Trigger string

const (
	ByOwner    Trigger = "owner"    // the owner sent a message
	BySchedule Trigger = "schedule" // one of the agent's schedules fired
	ByEvent    Trigger = "event"    // work came in: a payment event, an e-invoice
	ByEval     Trigger = "eval"     // a case of an eval run
	// ByTrial is a trial of a version that may not be live (kiff/tafs#107):
	// its writes go to KIFF under KIFF-Trial, it writes no notes, and its
	// session is a trial's, apart from the agent's runs and chats. KIFF
	// decides them and sends none, unless the draft is a trial Card the
	// owner started trying (kiff/tafs#173): then they are sent, decided on
	// that Card alone.
	ByTrial Trigger = "trial"
)

// Run is one execution of an agent, as stored.
type Run struct {
	ID      string  `json:"id"`
	Tenant  string  `json:"tenant"`
	Agent   string  `json:"agent"`
	Session string  `json:"session"`
	Trigger Trigger `json:"trigger"`
	// Requester is who asked for the run (#219); zero for a run no one
	// asked for (a schedule's, an event's) or from before requesters.
	Requester Requester `json:"requester,omitzero"`
	// OnePerson is whether the account is one person's own, as tafs cloud says it from KIFF when it starts a person's chat
	// turn. False when it isn't said: what a run nobody asked for held is then not told to whoever asks.
	OnePerson bool `json:"one_person,omitempty"`
	// Grant is the account's run grant for a member's run: who asked, as
	// KIFF signed it, sent on each of the run's gateway calls so KIFF
	// records them as that person's. Kept with the run, never shown.
	Grant string `json:"run_grant,omitempty"`
	// NewSession is whether the run opened its session: with a live chat,
	// the server picks the session, and the caller learns from this whether
	// the message began a new one (#219).
	NewSession bool `json:"new_session,omitempty"`
	// Follows is the requester's chat that had gone quiet when this run's
	// live message opened a new one (server.liveChat): the session this one
	// carries on from. Only a run that opened its session has one. Every run
	// of the new session reads that chat's last turns first (runner.past),
	// since the person sees one chat.
	Follows string `json:"follows,omitempty"`
	// Source is what started the run within its trigger: the schedule's ID
	// for a scheduled run, the event's for one an event started; empty for
	// the owner's runs and evals'. ListSource lists the runs one source
	// started.
	Source string `json:"source,omitempty"`
	// Zone is the time zone (IANA) of the schedule that started the run: where its person's hours are. A run that
	// nobody wrote to has no message that says it. Empty for any other run, and for a schedule with none.
	Zone string `json:"zone,omitempty"`
	// Outcomes are what the run may answer its request with, named by its
	// caller at the start (a door from another application's outcomes); with
	// any, the run holds the tool that answers with one (tool/outcome).
	// Outcome is the one it answered, as that tool accepted it: kiff/agents'
	// record, never the model's words. Empty: it answered none.
	Outcomes []string `json:"outcomes,omitempty"`
	Outcome  string   `json:"outcome,omitempty"`
	Status   Status   `json:"status"`
	// Erased is set once its person deleted the chat it ran in (Erase): what
	// was written in it is gone, and the record that it ran and its cost stay.
	Erased bool `json:"erased,omitempty"`
	// Input is what the run was asked: the owner's message, or the job's
	// instruction. A PENDING run is started from it.
	Input string `json:"input"`
	// Attachments are the files the person sent with Input (kiff/tafs#209),
	// as the message records them: never their bytes.
	Attachments []attach.Ref `json:"attachments,omitempty"`
	// Aside is what the person had open as they wrote Input (the page in front, from the tafs panel), read by
	// the run's model after its input, fenced as data. The page itself is never recorded: no event and no
	// history holds it, and no API view shows it (the answer is recorded as any answer is). It is kept on the run only until it ends (run.Change drops it then), so a run
	// that pauses on a hold still reads it when it goes on.
	Aside string `json:"aside,omitempty"`
	// Said is the requester's own words in Input, as tafs cloud's masker leaves them (its shared page-secrets
	// masker, codes included): the only text a value the run types on a page may count as the person's own
	// (agent.Agent.Said). Only a member's run keeps it, from tafs cloud's start, never from the app or the
	// model; empty, nothing the person wrote counts. Kept until the run ends, as Aside is.
	Said string `json:"said,omitempty"`
	// DeliverTo is the one address the requester keeps for what they buy, as tafs cloud read it from their settings when
	// it started the run: what kiff_draft writes on the Card of a tool that pays, unless the person named another. Only
	// a member's run has one, from tafs cloud's start, never from the app or the model. The model is never given it, and
	// no event, log or API view holds it. Kept until the run ends, as Said is.
	DeliverTo *contract.CardAddress `json:"deliver_to,omitempty"`
	// AsideTools names the only tools the run is offered while it has an Aside (the sender's choice, since
	// the page can steer a call as any input can). Dropped with Aside when the run ends.
	AsideTools []string `json:"aside_tools,omitempty"`
	// NoTools is a service turn in an existing session that is offered no tool at all, this run only: a
	// later run in the session has its tools as before. tafs cloud starts one to say a pay's outcome in
	// the chat the pay was made in, so the turn that hears it can never buy (server.Start.NoTools).
	NoTools bool `json:"no_tools,omitempty"`

	// Stop is why a COMPLETED run stopped: the agent answered, a cap (cost,
	// turns, output length) stopped it, or the model's turn was refused. On
	// an ERROR run it is empty, or StopContextOverflow.
	Stop string `json:"stop,omitempty"`
	// StopWhy is StopShare or StopAllowance on a run whose cost cap was what KIFF held for it
	// (model.Plan.RunMicroUSD), not its own; else empty.
	StopWhy string `json:"stop_why,omitempty"`
	// Refusal is the category a refused run's turn was declined for ("cyber",
	// "bio", …), when the provider named one.
	Refusal string `json:"refusal,omitempty"`
	// Output is the agent's last answer.
	Output string `json:"output,omitempty"`
	// Error says what went wrong, for an ERROR run.
	Error string `json:"error,omitempty"`
	// AgentVersion is the agent's version the run ran (kiff/tafs#107): the
	// live one when it started, or the version a trial tries. 0 for an agent
	// with no versions.
	AgentVersion int `json:"agent_version,omitempty"`
	// Draft is the KIFF draft a trial's writes are decided against (its
	// proposed Cards); empty decides them against the live Cards. Only a
	// trial has one.
	Draft string `json:"draft,omitempty"`

	// Cost is what the run's model turns cost so far, in millionths of a US
	// dollar.
	Cost int64 `json:"cost_micro_usd"`
	// Meter is the billing period the run's cost counts toward for AI fair
	// use (kiff/tafs#193), as the caller named it when it started a chat;
	// empty for a run that isn't counted.
	Meter string `json:"meter,omitempty"`
	// FirstSkill is the first skill the run took up beyond what its session
	// held when it started, by name: one the service answering its tools
	// added to the session mid-run, or one the agent read with read_skill.
	// Empty for a run that took up none. Set once, kept on the run's head
	// only, so a run's cost can be counted by the kind of work it did; the
	// API doesn't show it and nothing logs it.
	FirstSkill string `json:"first_skill,omitempty"`
	// Notify is where the run is announced when it ends or pauses
	// (Notifying): set when it starts, never changed. Zero: nowhere.
	Notify Notify `json:"notify,omitzero"`
	// Turns counts the run's model turns so far, across its pauses.
	Turns int `json:"turns"`
	// Tokens are its turns' tokens so far, by kind, across its pauses.
	Tokens Tokens `json:"tokens,omitzero"`
	// ModelSource and ModelRegion are where the run's turns run ("anthropic",
	// "bedrock"; the region of the endpoint called), set by its first turn.
	// A run stays where it started.
	ModelSource string `json:"model_source,omitempty"`
	ModelRegion string `json:"model_region,omitempty"`
	// Plan is the account's plan as KIFF said it when the run started (its
	// allowance), kept so that every turn's share of Bedrock's day, a resumed
	// run's included, is sized by the same plan (model.DailyCap.Share). Zero:
	// KIFF didn't say, the flat share.
	Plan model.Plan `json:"plan,omitzero"`

	// Requirements are what a PAUSED run waits for: one per call KIFF holds.
	Requirements []Requirement `json:"requirements,omitempty"`
	// Paused is the turn the run paused in, to carry on from.
	Paused *Turn `json:"paused,omitempty"`
	// Acting is a RUNNING run's last turn whose calls act, stored before they
	// go out, and again with their results (Results) once they're in: its
	// last safe step. A run whose invocation crashed carries on from it: its
	// calls repeated by their operation IDs, which KIFF answers with their
	// first outcome, so nothing is done twice. Nil once the run leaves
	// RUNNING, and for a run that hasn't acted yet, or not since it went on
	// from a pause: Paused is its last safe step then.
	Acting *Turn `json:"acting,omitempty"`
	// Resumes counts the times the sweep carried the run on from its last
	// safe step after its invocation stopped (MaxResumes).
	Resumes int `json:"resumes,omitempty"`
	// NoteTries counts the notes about the run's latest pause or end that
	// Notify didn't take (no 2xx); NoteRetry is when the sweep sends it again
	// (NoteWaits), zero once one was taken or the last try is past.
	NoteTries int       `json:"note_tries,omitempty"`
	NoteRetry time.Time `json:"note_retry,omitzero"`
	// UsageTries counts the sends of the run's usage report that KIFF didn't
	// take (Reporting); UsageRetry is when the sweep sends it again
	// (UsageWaits), zero once KIFF took it or the last try is past.
	UsageTries int       `json:"usage_tries,omitempty"`
	UsageRetry time.Time `json:"usage_retry,omitzero"`
	// Refused counts the run's calls KIFF refused outright, outside its
	// Card; Declined those it held that the owner then refused. Over all
	// its parts: its usage report says them beside the AI it used, which
	// they don't change.
	Refused  int `json:"refused,omitempty"`
	Declined int `json:"declined,omitempty"`
	// After is the run it waits for, in the same thread (a door message
	// that came while the thread's run was at work): it starts once that
	// run is no longer at work, one run at a time per thread. Wait is when
	// the sweep looks again. Both are cleared when it's let go.
	After string    `json:"after,omitempty"`
	Wait  time.Time `json:"wait,omitzero"`
	// Holds are the exceptions of every call KIFF has held in the run, over
	// all its pauses: what Runs.ByHold finds it by, for as long as the run
	// exists. Change keeps it; it only grows.
	Holds []string `json:"holds,omitempty"`
	// NotAgain are the held calls the owner didn't approve in the run, over
	// all its pauses (refused, or the hold expired): the run never makes one
	// of them again. Only the owner asks for it again, in a new run.
	NotAgain []Call `json:"not_again,omitempty"`
	// Done are the calls that acted and went through in the run, over all
	// its parts, in order (#249): what changed outside the agent, as the
	// calls' own results said, never the model. A run that fails after one
	// says what it did from these.
	Done []Done `json:"done,omitempty"`
	// Withheld are the run's calls it kept until it ended that weren't sent
	// (agent.keeps): refused on their hold, declined, expired, or not sent
	// because the run stopped first, as made, capped as Done is. A caller
	// shows the owner what waited and didn't go.
	Withheld []Done `json:"withheld,omitempty"`
	// Sent counts the run's calls that act which may have reached the
	// vendor, over all its parts: those in Done, and those whose outcome
	// isn't known (KIFF sent one and lost the answer, or its result never
	// came back). Counted from KIFF's word on each call, never from its
	// error mark. Zero: nothing the run did can have changed anything, so
	// what it was handed can go to another run (a schedule's check).
	Sent int `json:"sent,omitempty"`
	// Tally counts the run's calls by tool and by what came of each, from
	// their record (agent.Outcome.Count): those that act, and those KIFF
	// refused, reads included. A caller shows it beside the run's words, so
	// a count the model got wrong can't reach the owner as the run's
	// (Eval 43243736555). Empty for a run that counted nothing, and for one
	// that ended before it was kept.
	Tally map[string]Tally `json:"tally,omitempty"`

	// Cancel records that the run was asked to stop: a running run stops at
	// its next checkpoint (before a model turn, after a tool batch).
	Cancel bool `json:"cancel,omitempty"`
	// Steering is what the owner wrote to the run while it went (#102). The
	// run takes each message at its next checkpoint, as it would a cancel,
	// and records it then as an owner message. One it never took, because it
	// ended first, stays here not taken: the caller sends it as the next
	// message, so nothing the owner wrote is dropped.
	Steering []Steering `json:"steering,omitempty"`

	// Claim names the invocation running the run, and Lease is when its claim
	// ends: a minute after that invocation's own deadline. Every write the run
	// makes checks it still holds both. Zero unless RUNNING.
	Claim string    `json:"claim,omitempty"`
	Lease time.Time `json:"lease,omitzero"`

	// Retries counts the sweep's continues of a resolved PAUSED run, and
	// Retry is when the sweep looks at the run again: each continue doubles
	// the wait from ResolvedGrace, up to MaxRetryWait, so a run that stays
	// paused backs off and leaves the front of the sweep. A new pause starts
	// both from zero.
	Retries int       `json:"retries,omitempty"`
	Retry   time.Time `json:"retry,omitzero"`

	// Ask is when the sweep asks KIFF for the answers a PAUSED run still
	// waits for, since the alert that should bring one can be lost, and Asks
	// counts the times it did: each waits longer than the one before
	// (askWait). Change sets both, so no pause is stored without them. Zero
	// while nothing of the run waits for KIFF.
	Ask  time.Time `json:"ask,omitzero"`
	Asks int       `json:"asks,omitempty"`

	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	// Ended is when the run ended (Change sets it as it moves to a final
	// status), kept as later changes move Updated; zero for a run at work,
	// and for one that ended before runs kept it.
	Ended time.Time `json:"ended,omitzero"`
	// Expires is when a run that has ended may be removed (zero: kept until
	// deleted). It comes from the agent's keep rules; a run that hasn't
	// ended never expires.
	Expires time.Time `json:"expires,omitzero"`
	// Version counts the run's stored changes. Every change is a
	// compare-and-set on it.
	Version int64 `json:"version"`
}

// Call is a tool call as the model made it: the tool, and its input.
type Call struct {
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}

// Done is one call that acted and went through: a Write call that doesn't
// only read, which KIFF allowed and the vendor didn't fail.
type Done struct {
	CallID string `json:"call_id"`
	Tool   string `json:"tool"`
	// Input is the call's input, left out past MaxDoneBytes.
	Input json.RawMessage `json:"input,omitempty"`
	// Resource is what the call acted on, when KIFF named it (a payment's
	// id), and Invocation KIFF's key for the call in its Record.
	Resource   string `json:"resource,omitempty"`
	Invocation string `json:"invocation,omitempty"`
	// Status is where the thing the call acted on stands, as the app's own
	// answer says it: its top-level "status" field (StatusOf). Empty when the
	// answer has none, or one that isn't a short token.
	Status string `json:"status,omitempty"`
}

// statusToken is the shape a status is kept in: a short lower-case token, as
// apps name a state (under_review, needs_response, won, draft). Anything else
// (words, a sentence, an instruction) isn't kept: the status is handed to
// another taf, and an app's free text must never reach its task.
var statusToken = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// IsStatus reports whether s has a status's shape (statusToken), as StatusOf
// keeps one: what reads Done.Status back checks it again before it uses it.
func IsStatus(s string) bool { return statusToken.MatchString(s) }

// StatusOf is the status an app's answer gives the thing a call acted on: its
// answer read as one JSON object, and that object's top-level "status" string,
// kept only as a short token. The same for every app and every provider: no
// word list and no per-app rule. "" when the answer isn't a JSON object, has
// no such field, or its value isn't a token.
func StatusOf(answer string) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(answer), &obj) != nil {
		return ""
	}
	var status string
	if json.Unmarshal(obj["status"], &status) != nil || !IsStatus(status) {
		return ""
	}
	return status
}

// Requirement is one call KIFF holds for the owner: the call itself, KIFF's
// operation ID for it, and when the hold expires. KIFF resolves it, only
// KIFF: an answer is recorded from KIFF's signed alert or by asking KIFF,
// never from a request that claims it.
type Requirement struct {
	// CallID is the model's tool-use ID for the call, Tool and Input the call
	// as the model made it.
	CallID string          `json:"call_id"`
	Tool   string          `json:"tool"`
	Input  json.RawMessage `json:"input"`
	// Operation is the call's kiff_operation_id: repeating the identical
	// call with it collects the outcome from the gateway.
	Operation string `json:"operation"`
	// Exception is KIFF's ID for the owner's decision on the hold: what its
	// hold_answered alert names, and what withdrawing the call takes.
	Exception string `json:"exception,omitempty"`
	// Expires is when KIFF's hold expires. Expiry means refused: once it has
	// passed with no answer recorded, KIFF is asked for the call's outcome.
	Expires time.Time `json:"expires"`
	// Answered is when KIFF reported the hold answered; zero until then.
	Answered time.Time `json:"answered,omitzero"`
	// Answer is what KIFF reported: approved, refused, expired, or
	// invalidated (withdrawn). The outcome itself is collected from the
	// gateway (Operation).
	Answer string `json:"answer,omitempty"`
	// AnsweredBy is the person who answered a card in words on a run that no one asked for (its timetable's, or an app
	// event's): AnswerCardBy. Zero where the run's own requester answered, or KIFF did. Kept in the record, never read by
	// the taf.
	AnsweredBy Requester `json:"answered_by,omitzero"`
	// Kind is KindCard for a card shown to the owner that waits for their
	// answer (tool.StateAwaiting), empty for a call KIFF holds. A card is
	// answered here, through the API (AnswerCard), not by KIFF; Expires is
	// how long it waits (CardWait), and Result its answer.
	Kind string `json:"kind,omitempty"`
	// Result is a card's answer as the run reads it, the call's result:
	// {"answer": …, "words": "…"}, or {"wrote": "…", "words": "…"} when the
	// owner wrote a message instead; or, for an event's requirement, the
	// event's payload as it came.
	Result json.RawMessage `json:"result,omitempty"`
	// Key is the client's id (dedup_key) for the message the owner wrote
	// that answered this card, if it gave one: the same key sent again is
	// that answer, never a second message.
	Key string `json:"key,omitempty"`
	// Reply marks a card that is a taf's question (show.AskOwner): it waits
	// ReplyWait, not CardWait, and once that lapses with no answer the run
	// stops, saying it stopped waiting, rather than going on without one
	// (Lapsed).
	Reply bool `json:"reply,omitempty"`
	// Standing is when the run went on with this card still open, on a message
	// its person wrote while it waited (Stand): the card's call was answered
	// as still waiting (its answer comes later, as a message of its own), and
	// the card stands, answerable as before. Zero for a card the run never
	// went on past.
	Standing time.Time `json:"standing,omitzero"`
	// TakenBack is when the run took back a card that stood (TakeBack): it no longer fits, and it can't be answered after
	// that. Zero for any other.
	TakenBack time.Time `json:"taken_back,omitzero"`
	// UntilNextRun marks a question in a run a schedule started that waits
	// until that schedule's next firing (its Expires), not ReplyWait: the
	// job says how long it waits. Set only with Reply.
	UntilNextRun bool `json:"until_next_run,omitempty"`
	// Wait is what an event's requirement (KindEvent) waits for: the grant
	// and event the outcome comes on, and the key that event carries. The
	// event is matched to the run by (tenant, grant, event, key) and
	// answered through the API (AnswerWait); Expires is the connection's
	// timeout, after which the run goes on with a timed-out result.
	Wait *Wait `json:"wait,omitempty"`
}

// Wait is what an event's requirement waits for.
type Wait struct {
	Grant string `json:"grant,omitempty"`
	Event string `json:"event"`
	Key   string `json:"key"`
	// Words say what the wait is, as the connection's profile puts it.
	Words string `json:"words,omitempty"`
}

// KindEvent is a Requirement for a call the connection sent whose outcome
// comes later as an event of the vendor's app (the slow-tools design).
const KindEvent = "event"

// Event reports whether the requirement is an event's.
func (r Requirement) Event() bool { return r.Kind == KindEvent }

// WaitMax bounds how long an event's requirement waits, whatever the
// connection said: three days, within a paused run's week. WaitMin is the
// least.
const (
	WaitMin = time.Minute
	WaitMax = 3 * 24 * time.Hour
)

// WaitFor is how long a wait of timeoutS seconds is, bounded.
func WaitFor(timeoutS int) time.Duration {
	d := time.Duration(timeoutS) * time.Second
	if d < WaitMin {
		return WaitMin
	}
	if d > WaitMax {
		return WaitMax
	}
	return d
}

// KindCard is a Requirement for a card that waits for the owner's answer.
const KindCard = "card"

// KindResume is a Requirement for a call of the turn a crashed run was acting
// in: it went out, or was about to, before the run's invocation stopped. It
// is resolved from the start: continuing the run repeats it by its
// operation ID (Operation), and KIFF answers with its first outcome, so it is
// made once, never twice.
const KindResume = "resume"

// Resume reports whether the requirement is a crashed turn's call.
func (r Requirement) Resume() bool { return r.Kind == KindResume }

// Operation is the kiff_operation_id of the model's call callID in run run:
// the same every time that call is made, after a crash too, and no other
// call's.
func Operation(run, callID string) string {
	sum := sha256.Sum256([]byte(run + "\x00" + callID))
	return "op-" + hex.EncodeToString(sum[:])[:40]
}

// OperationArg is the argument KIFF's gateway reads a call's operation ID
// from.
const OperationArg = "kiff_operation_id"

// OperationOf is the kiff_operation_id the run run sends for the model's call
// callID with input: Operation of the call, or, when the model named an
// operation of its own in input (to repeat an action it made before, as
// KIFF's skill tells it), Operation of that name, within the run. Either
// way it's the run's, never another run's, and the same after a crash: the
// call and its input are in the stored turn.
func OperationOf(run, callID string, input json.RawMessage) string {
	var args map[string]json.RawMessage
	if json.Unmarshal(input, &args) == nil {
		var named string
		if json.Unmarshal(args[OperationArg], &named) == nil && named != "" {
			return Operation(run, "named\x00"+named)
		}
	}
	return Operation(run, callID)
}

// CardWait is how long a card waits for the owner's answer before the run
// goes on without it, so a card nobody answers never keeps its chat open.
const CardWait = 7 * 24 * time.Hour

// ReplyWait is how long a taf's question waits for the person's answer: the
// owner's 24 hours (study 2). Then the run stops. A question in a run a
// schedule started waits until that schedule's next firing instead
// (Requirement.UntilNextRun, runner.Runner.NextFiring), when it's known.
const ReplyWait = 24 * time.Hour

// Lapsed reports whether r is a taf's question that stopped waiting with no
// answer as of now: the run it paused stops there, and nothing it waited on
// is collected.
func (r Requirement) Lapsed(now time.Time) bool {
	return r.Reply && r.Card() && r.Answered.IsZero() && !r.Expires.IsZero() && !now.Before(r.Expires)
}

// HandExceptionPrefix starts the exception of a call paused on a hand-over
// in the person's own Chrome (planque's browse_hand): its answer comes signed
// by planque (server/planquehand), never from KIFF. No KIFF hold's id starts so.
const HandExceptionPrefix = "planque:"

// HandException is the exception a run pauses on for planque's hand-over hand.
func HandException(hand string) string { return HandExceptionPrefix + hand }

// Hand reports whether the requirement waits for a hand-over's answer.
func (r Requirement) Hand() bool { return strings.HasPrefix(r.Exception, HandExceptionPrefix) }

// Card reports whether the requirement is a card's, not a held call's.
func (r Requirement) Card() bool { return r.Kind == KindCard }

// Stands reports whether r is a card the run went on past, on its person's
// message, that still waits for its answer as of now (Standing).
func (r Requirement) Stands(now time.Time) bool {
	return r.Card() && !r.Standing.IsZero() && !r.Resolved(now)
}

// Resolved reports whether KIFF has resolved the requirement as of now: it
// was answered, or its hold has expired. A requirement with no expiry and no
// answer is not resolved: it fails closed, so a run paused before KIFF's
// expiry was recorded waits, visibly, rather than continuing unanswered.
func (r Requirement) Resolved(now time.Time) bool {
	return !r.Answered.IsZero() || !r.TakenBack.IsZero() || (!r.Expires.IsZero() && !now.Before(r.Expires))
}

// AsksKIFF reports whether KIFF can be asked for the answer the requirement
// still waits for as of now: a held call's, and not a card's, an event's, or a
// hand-over's, whose answer planque signs.
func (r Requirement) AsksKIFF(now time.Time) bool {
	return r.Exception != "" && !r.Hand() && !r.Resolved(now)
}

// Steering is one message the owner wrote to a run while it went.
type Steering struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
	// Said is Text as tafs cloud's masker leaves it (Run.Said), on a member's message to a member's run;
	// empty on any other.
	Said string `json:"said,omitempty"`
	// Taken is set when the run took the message, at a checkpoint.
	Taken bool `json:"taken,omitempty"`
	// Requester is who wrote it, if the caller said (#219): their flood
	// guard counts it.
	Requester Requester `json:"requester,omitzero"`
	// Key is the client's id for this message (dedup_key), if it gave one:
	// the same key sent again to the run is the same message, kept once.
	Key string `json:"key,omitempty"`
	// Woke marks a message that came while the run waited only on its
	// person's cards, and woke it (Stand): the run takes it after the cards'
	// results, as it takes any message written while it goes.
	Woke bool `json:"woke,omitempty"`
}

// Taken is each message the run has taken, in order.
func (r Run) Taken() []Steering { return r.steering(true) }

// Woken reports whether r, paused, has a message to answer that came while it
// waited only on cards (Steering.Woke), and every requirement it still waits
// on is such a card, standing: it may go on for that message, and its cards
// stand.
func (r Run) Woken(now time.Time) bool {
	if r.Status != Paused || !slices.ContainsFunc(r.Steering, func(s Steering) bool { return s.Woke && !s.Taken }) {
		return false
	}
	for _, q := range r.Requirements {
		if !q.Resolved(now) && !q.Stands(now) {
			return false
		}
	}
	return true
}

// Untaken is each message the run hasn't taken (yet), in order.
func (r Run) Untaken() []Steering { return r.steering(false) }

func (r Run) steering(taken bool) []Steering {
	var out []Steering
	for _, s := range r.Steering {
		if s.Taken == taken {
			out = append(out, s)
		}
	}
	return out
}

// Turn is the turn a run paused in: the model's message, with its tool calls,
// and the results of the calls KIFF didn't hold, in the order of the calls.
// The held calls' results are collected from KIFF when the run continues.
type Turn struct {
	Reply   model.Message `json:"reply"`
	Results []model.Block `json:"results,omitempty"`
	// Before is what the run did before the turn it paused in, since its
	// input: its earlier turns and their results, their thinking as it was
	// sent (see agent.Continue). Without them a continued run didn't know
	// what it had already done: it looked a payment up, the refund was held
	// and approved, and it then said it had refunded without looking
	// (kiff/tafs, the 755 device test). Empty for a run that paused in its
	// first turn.
	Before []model.Message `json:"before,omitempty"`
	// Read are the results the run read that Before doesn't hold as they were
	// read (cleared since, cut, or of a turn left out), each with its Tool: a
	// value from one, typed into a page after the pause, is still known as the
	// records' (agent.recordsIn). The model isn't sent them. Only a run with a
	// browser's tool keeps any, and they go with the turn once the run ends.
	Read []model.Block `json:"read,omitempty"`
	// ReadMore says that the run had read more than a turn keeps of it
	// (agent.ReadBytes): every value typed from then on is taken as the records'.
	ReadMore bool `json:"read_more,omitempty"`
	// Preface is what the run's input was first sent with (agent.Preface):
	// a continuation sends it as it was, so the conversation's start still
	// reads from the cache, and says what changed since after its results.
	// Kept with the turn, and gone with it once the run ends. Empty for a
	// turn stored before it was kept: that continuation makes its own.
	Preface []model.Block `json:"preface,omitempty"`
	// Tally counts the run's calls that act, by tool and by what came of
	// each, up to and including this turn's Results: the calls the run
	// still waits for aren't in it, and are counted as they ended when it
	// continues. Kept with the turn so the count the model is shown
	// (agent.TallyNote) carries on across a pause. Empty for a run that
	// hasn't acted, and for a turn stored before it was kept: that
	// continuation counts from there.
	Tally map[string]Tally `json:"tally,omitempty"`
	// Kept are the run's calls kept until it ends (agent.keeps), as the
	// model wrote them with the disclosure in: none was made yet. Kept with
	// the turn, so a run that pauses, or carries on after a crash, still
	// makes or holds them when it ends. Empty for a run that kept none.
	Kept []model.Block `json:"kept,omitempty"`
	// Inputs is what each of Reply's calls goes out with, by its ID, where
	// that isn't what the model wrote: with the line that an AI wrote it
	// (agent.Disclosure). The model reads its own words again, and a call
	// that is repeated, after its person's yes or a crash, is the one that
	// went: KIFF refuses another under its operation ID.
	Inputs map[string]json.RawMessage `json:"inputs,omitempty"`
	// Recorded says that what this turn's calls came to is on the run's record
	// already: the run went on from it once, and one that is restarted from it
	// records none of it a second time.
	Recorded bool `json:"recorded,omitempty"`
}

// InputOf is what call, one of t's Reply, goes out with (Inputs).
func (t Turn) InputOf(call model.Block) json.RawMessage {
	if in, ok := t.Inputs[call.CallID]; ok {
		return in
	}
	return call.Input
}

// Tally counts a run's calls of one tool that act, by what came of each:
// sent (it went through), held (KIFF holds it for the owner, who hasn't
// answered), refused (KIFF, or the owner, refused it, or its hold expired:
// not sent), failed (the vendor refused it or it failed, or its connection
// didn't take it), and unknown (sent, with no word on whether it took
// effect).
type Tally struct {
	Sent    int `json:"sent,omitempty"`
	Held    int `json:"held,omitempty"`
	Refused int `json:"refused,omitempty"`
	Failed  int `json:"failed,omitempty"`
	Unknown int `json:"unknown,omitempty"`
}

// NewID returns a new run ID.
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand.Read never fails on supported platforms
	return hex.EncodeToString(b)
}

// Tokens are a run's model tokens, by kind: what its cost was worked out from.
type Tokens struct {
	Input        int64 `json:"input,omitempty"`
	Output       int64 `json:"output,omitempty"`
	CacheRead    int64 `json:"cache_read,omitempty"`
	CacheWrite   int64 `json:"cache_write,omitempty"`
	CacheWrite1h int64 `json:"cache_write_1h,omitempty"`
}
