// Package runner executes runs, as the server's Runner: it starts a run in its
// session, claims it under a lease, builds its agent for its tenant, records
// it, runs the loop and stores where it stopped. A paused run continues here
// too, under the same run ID, once KIFF has resolved what it waits for.
//
// A run doesn't stop when its caller goes away: the stream can drop, and the
// run carries on to its next stop, which resume picks back up. It stops at
// its invocation's deadline, inside its lease.
package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/attach"
	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
	"github.com/kiff/agents/tool/workout"
	"github.com/kiff/agents/usage"
)

// MaxRun is how long a run may go when its caller set no deadline: Lambda's
// own limit.
const MaxRun = 15 * time.Minute

// StopTimeout bounds storing where a run stopped, which happens even when the
// run stopped because its deadline passed.
const StopTimeout = 10 * time.Second

// MaxHistory bounds how many finished runs of its session a run sees,
// whatever its definition asks.
const MaxHistory = 50

// What a run's Error says, for each way it fails. Run.Error is shown to the
// tenant, so it says what failed, never why: the cause can carry a backend's
// own diagnostics, and Execute returns it to its caller to log instead.
// tafs cloud words each of these in the person's language by its exact text
// (kiff/tafs runtime/src/cloud/work.ts, FAILED_WORDS): one reworded here is
// reworded there too, or it reads as a plain "It failed".
const (
	FailedBuild = "the agent could not be built"
	FailedStart = "the run could not be started"
	FailedRun   = "the run failed"
	FailedTime  = "the run reached its time limit"
	// FailedAIUnavailable: the AI provider refused a turn for our own
	// account's balance (model.ErrProviderBalance), or Bedrock has no cap
	// (model.ErrBackupOff): on our side either way, and none of the person's
	// credits used.
	FailedAIUnavailable = run.AIUnavailable
	// FailedAILimitAccount: the account's share of the day's AI spend is used
	// (model.ErrBackupShareSpent). The provider was serving; it goes on after
	// the day resets (run.ResetsAt).
	FailedAILimitAccount = run.AILimitAccount
	// FailedAILimitService: the whole day's AI spend is used
	// (model.ErrBackupCapped), for every account, until the day resets.
	FailedAILimitService = run.AILimitService
	// FailedSwitching: the agent began switching versions before the run
	// started (kiff/tafs#107).
	FailedSwitching = "the agent is switching versions, so the run didn't start"
	// FailedNoAccess: the member who asked may no longer use the agent
	// (#221), or the account couldn't say whether they may.
	FailedNoAccess = "the person who asked may no longer use this agent, so the run stopped"
	// FailedNoReply: the run waited on its question to the person
	// (show.AskOwner) for run.ReplyWait, and no answer came, so it stopped
	// waiting: never "done", and nothing it waited on was collected.
	FailedNoReply = "no one answered its question within 24 hours, so it stopped waiting"
	// FailedNoReplyNextRun: a run a schedule started waited on its question
	// until that schedule's next run (Runner.NextFiring), and no answer came
	// before it, so it stopped waiting; the next run goes on by itself.
	FailedNoReplyNextRun = "no one answered its question before the job's next run, so it stopped waiting"
	// FailedHalted: the agent, or its tenant, was halted before the run
	// started or went on from a pause.
	FailedHalted = "the agent is halted, so the run didn't go on"
	// FailedTools: the AI provider refused the tools the run offered
	// (model.ErrToolsRefused) before its first turn, so nothing ran.
	FailedTools = "the AI provider refused the agent's tools, so the run didn't start"
	// FailedFirstTurn: the run failed before its first turn came back, so it
	// made no call: told apart from FailedRun, which may have acted before.
	FailedFirstTurn = "the run failed before its first step, so nothing was done"
)

// ErrNoCollect means a paused run can't be continued: no Collect is set to get
// its held calls' outcomes from KIFF.
var ErrNoCollect = logsafe.Register(errors.New("runner: a paused run can't continue: nothing collects its held calls' outcomes"), "runner.no_collect")

// Runner starts and executes runs on its stores. It is a server.Runner.
type Runner struct {
	Runs     run.Runs
	Sessions session.Store
	// Builder builds a run's agent for its tenant, each time it executes.
	Builder *registry.Builder
	// RecordTotals turns on record totals for every run (agent.Agent.RecordTotals):
	// a read KIFF refused is counted, and the model gives no totals, since the
	// caller shows the run's count (run.Run.Tally). Off, the model reads the
	// count and the rule it always did. AGENTS_TOTALS=record turns it on.
	RecordTotals bool
	// KeepSends keeps, in every run with no person behind it, each call that
	// can't be undone until the run ends, and holds it for the owner when one
	// of the run's calls didn't go through (agent.Agent.KeepSends). It needs
	// a gateway that holds a call when asked (kiff.HoldCapability): with any
	// other, such a call isn't sent. AGENTS_KIFF_HOLD=on turns it on.
	KeepSends bool
	// Heartbeat is how often a going run renews its lease (run.Renew):
	// zero, DefaultHeartbeat. A test sets it short.
	Heartbeat time.Duration
	// Collect gets the outcome of each call a paused run waits for, from KIFF
	// by its operation ID: one result per requirement, none still held. Nil
	// until KIFF's operation IDs are recorded (step 4): a paused run can't
	// continue without it.
	Collect func(ctx context.Context, a agent.Agent, held []run.Requirement) ([]agent.ToolResultBody, error)
	// Settle, when set, is asked about each crashed turn's call whose
	// outcome came back unknown (sent, and the response lost): KIFF's
	// status lookup may prove it had no effect, and then it is sent once
	// more (kiff.Settle). Nil: an unknown outcome stays unknown.
	Settle func(ctx context.Context, a agent.Agent, q run.Requirement, res tool.Result) (tool.Result, error)
	// Sealer seals what a chat keeps of its reads for its next runs
	// (session.KeptRead), and opens it for them. Nil: nothing is kept.
	Sealer session.Sealer
	// Usage adds a counted run's cost to its period each time the run pauses
	// or ends (kiff/tafs#193). Nil: nothing is counted.
	Usage usage.Store
	// Days, when set, counts each run on its day's usage row (usage.Days):
	// what the owner watches the cost on.
	Days usage.Days
	// Files are the files people attach to their chat messages
	// (kiff/tafs#209). Nil: a message with files is refused.
	Files *attach.Service
	// Access answers whether a member may use the agent (#221). A member's
	// run starts only if they may, and stops at its next checkpoint once they
	// may not; no answer is no. Runs no member asked for aren't checked. Nil:
	// nothing is checked.
	Access run.AccessFunc
	// Allowance answers whether a new run of the tenant's agent may start:
	// KIFF's balance, asked with the agent's own key (kiff.AllowanceChecker).
	// A refusal is a *server.CreditsRefusal, with KIFF's code; KIFF not
	// answering fails the start, as any KIFF outage does. Nil asks nothing.
	// It also says the account's plan, which the run keeps (run.Run.Plan) for
	// its share of Bedrock's day (model.DailyCap.Share).
	// run is the run's id, which KIFF holds money under for a run it pays for.
	Allowance func(ctx context.Context, tenant, agent, run string) (allowed bool, why string, plan model.Plan, err error)
	// Unstarted tells KIFF that a run it said yes to never started (its usage
	// report, at nothing), so what it holds for it is let go. Nil tells nothing.
	Unstarted func(ctx context.Context, r run.Run) error
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// NextFiring, when set, is when the schedule that started a run fires
	// next after a time: the zero time when it's off, gone or never fires
	// again, or can't be read. A question in a run a schedule started waits
	// until then rather than run.ReplyWait (the owner's 8b: the job says how
	// long it waits, not a fixed 24 hours). Nil, or the zero time: ReplyWait.
	NextFiring func(ctx context.Context, tenant, agent, schedule string, after time.Time) time.Time
	// Timetable, when set, is what an agent is told of its own hours
	// (schedule.Timetable), read at each run beside today's date, whatever
	// started it: "" when it has none, or when they couldn't be read.
	Timetable func(ctx context.Context, tenant, agent string, now time.Time) string
	// Log, when set, gets one line per run that starts: where its start
	// went, step by step, in milliseconds, and whether it was this
	// process's first (cold). Never an id, an input or a word.
	Log *slog.Logger
}

var _ server.Runner = (*Runner)(nil)

// started is whether this process has started a run: the first is cold.
var started atomic.Bool

// steps times the steps of a run's start, in order (session.TurnTiming.Start).
type steps struct {
	now  func() time.Time
	last time.Time
	list []session.Span
}

func (s *steps) mark(name string) {
	t := s.now()
	s.list = append(s.list, session.Span{Name: name, MS: t.Sub(s.last).Milliseconds()})
	s.last = t
}

// add puts the build's own steps in, after the runner's, and marks what of
// the build they don't cover.
func (s *steps) add(name string, inner []session.Span) {
	t := s.now()
	total := t.Sub(s.last).Milliseconds()
	for _, sp := range inner {
		total -= sp.MS
	}
	s.list = append(append(s.list, inner...), session.Span{Name: name, MS: max(0, total)})
	s.last = t
}

// logStart writes a run's start to Log, when set.
func (rn *Runner) logStart(r run.Run, kind session.Kind, took time.Duration, spans []session.Span) {
	if rn.Log == nil {
		return
	}
	attrs := []any{"trigger", string(r.Trigger), "chat", kind == session.KindChat, "cold", !started.Swap(true), "start_ms", took.Milliseconds()}
	for _, sp := range spans {
		attrs = append(attrs, strings.ReplaceAll(sp.Name, " ", "_")+"_ms", sp.MS)
	}
	rn.Log.Info("run started", attrs...)
}

func (rn *Runner) now() time.Time {
	if rn.Now != nil {
		return rn.Now().UTC()
	}
	return time.Now().UTC()
}

// Start stores a PENDING run of the tenant's agent: in s.Session, which must
// be one of the agent's sessions (session.ErrNotFound otherwise), or in a new
// session when it is empty: a chat for the owner's runs, a job session for
// the others. A run named by s.ID that exists already is returned as stored,
// with run.ErrExists, and nothing new is stored.
func (rn *Runner) Start(ctx context.Context, s server.Start) (run.Run, error) {
	if s.Tenant == "" || s.Agent == "" || (s.Input == "" && len(s.Attachments) == 0) || s.Trigger == "" {
		return run.Run{}, errors.New("runner: a run needs a tenant, an agent, a trigger and an input")
	}
	if s.ID != "" { // named: started already, by an earlier delivery?
		switch r, err := rn.Runs.Get(ctx, s.Tenant, s.ID); {
		case err == nil:
			return r, run.ErrExists
		case !errors.Is(err, run.ErrNotFound):
			return run.Run{}, err
		}
	}
	// Nothing of a halted agent, or of one whose tenant is halted, starts:
	// not even a trial, whose reads still reach a vendor.
	if err := rn.notHalted(ctx, s.Tenant, s.Agent, time.Time{}); err != nil {
		return run.Run{}, err
	}
	if err := rn.mayUse(ctx, s.Tenant, s.Agent, s.Requester); err != nil {
		return run.Run{}, err
	}
	trial := s.Trigger == run.ByTrial
	if !trial && (s.Version != 0 || s.Draft != "") {
		return run.Run{}, errors.New("runner: only a trial runs a version or a draft")
	}
	if !trial {
		// Nothing of an agent that is switching versions runs (kiff/tafs#107).
		if err := rn.notSwitching(ctx, s.Tenant, s.Agent); err != nil {
			return run.Run{}, err
		}
	}
	// A person's files, theirs and unsent, read back and checked before
	// anything is stored: a file that isn't what was declared stops here.
	var files []attach.Attachment
	if len(s.Attachments) > 0 {
		if s.Trigger != run.ByOwner || s.Requester.Kind != run.ByMember || rn.Files == nil {
			return run.Run{}, fmt.Errorf("%w: only a person's own chat message carries files", attach.ErrInvalid)
		}
		var err error
		if files, err = rn.Files.Take(ctx, s.Tenant, s.Agent, s.Requester.Key(), s.Attachments); err != nil {
			return run.Run{}, err
		}
	}
	var d registry.Definition
	var err error
	if trial && s.Version > 0 {
		d, err = rn.Builder.Agents.GetVersion(ctx, s.Tenant, s.Agent, s.Version)
	} else {
		d, err = rn.Builder.Agents.Get(ctx, s.Tenant, s.Agent)
	}
	if err != nil {
		return run.Run{}, err
	}
	// The session's skills are the definition's, by name and version, or
	// nothing starts.
	if err := d.CheckSessionSkills(s.Skills); err != nil {
		return run.Run{}, err
	}
	if s.Session != "" {
		sess, _, err := rn.Sessions.Read(ctx, s.Tenant, s.Session)
		if err != nil {
			return run.Run{}, err
		}
		// Another agent's session, or another person's, is not found: the
		// service's turn offered no tool (NoTools) alone may say a line in a
		// person's chat, acting on nothing.
		if sess.Agent != s.Agent || !(sess.ContinuedBy(s.Requester.Key()) || (s.NoTools && s.Requester.Key() == "")) {
			return run.Run{}, session.ErrNotFound
		}
		// A later run adds no named-only skill, and none at all to a
		// session limited to its own (session.Only).
		if err := d.CheckAddSkills(sess.Skills, s.Skills, sess.Only != nil && sess.Only.Skills); err != nil {
			return run.Run{}, err
		}
	}
	id := s.ID
	if id == "" {
		id = run.NewID()
	}
	// No new run starts while the account's tafs wait for credits; a run
	// already going finishes. KIFF's answer is the agent's: Coach's within
	// its fair use goes on. Asked after every check of the start's own and
	// before anything is written: for a run KIFF pays for, a yes holds money until
	// it reports.
	var plan model.Plan
	if rn.Allowance != nil {
		ok, why, p, err := rn.Allowance(ctx, s.Tenant, s.Agent, id)
		plan = p
		if keyRefused(err) {
			if rn.Log != nil {
				rn.Log.Warn("KIFF refused the agent's key: its run doesn't start", "agent", s.Agent, logsafe.Attr(err))
			}
			return run.Run{}, tool.ErrKeyRefused
		}
		if err != nil {
			if rn.Log != nil {
				rn.Log.Warn("KIFF didn't say whether a run may start", logsafe.Attr(err))
			}
			return run.Run{}, server.KIFFUnanswered("KIFF didn't say whether a run may start")
		}
		if !ok {
			return run.Run{}, &server.CreditsRefusal{Why: why, Running: p.OthersHold}
		}
	}
	stored := false
	letGo := func() {
		if plan.RunMicroUSD <= 0 || rn.Unstarted == nil {
			return
		}
		now := rn.now().UTC()
		r := run.Run{ID: id, Tenant: s.Tenant, Agent: s.Agent, Trigger: s.Trigger, Requester: s.Requester, Status: run.Cancelled, Created: now, Updated: now, Plan: plan}
		if err := rn.Unstarted(context.WithoutCancel(ctx), r); err != nil && rn.Log != nil {
			rn.Log.Warn("what KIFF holds for a run that didn't start wasn't let go", logsafe.Attr(err))
		}
	}
	defer func() {
		// Never stored, so it reports nothing: what KIFF holds for it is let go here.
		// A named start isn't: its next delivery asks under the same name, and keeps
		// the one hold.
		if !stored && s.ID == "" {
			letGo()
		}
	}()
	opened := false // a session Start opens is removed again if the run can't be stored
	if s.Session == "" {
		rec, err := session.NewRecorderAt(rn.Sessions, d.Keep, rn.now)
		if err != nil {
			return run.Run{}, err
		}
		kind := session.KindRun
		switch s.Trigger {
		case run.ByOwner:
			kind = session.KindChat
		case run.ByTrial:
			kind = session.KindTrial
		}
		// A requester's new session is theirs (#219), with its limit, if the
		// run names one (session.Only), from the start.
		sess, err := rec.OpenLimited(ctx, s.Tenant, s.Agent, kind, s.Requester.Key(), s.Only)
		if err != nil {
			return run.Run{}, err
		}
		s.Session, opened = sess.ID, true
	}
	// The session's skills, once it is known to be this agent's and this
	// person's: a later run adds to what it holds, once.
	if len(s.Skills) > 0 {
		if _, err := rn.Sessions.AddSkills(ctx, s.Tenant, s.Session, s.Skills); err != nil {
			return run.Run{}, err
		}
	}
	r := run.New(s.Tenant, s.Agent, s.Session, s.Trigger, s.Input, rn.now())
	for _, f := range files {
		r.Attachments = append(r.Attachments, f.Ref())
	}
	r.Source = s.Source
	r.Plan = plan
	r.Aside = s.Aside
	if s.Requester.Kind == run.ByMember {
		r.Said, r.DeliverTo = s.Said, s.DeliverTo
	}
	r.AsideTools = slices.Clone(s.AsideTools)
	r.OnePerson = s.OnePerson
	r.Zone = s.Zone
	r.NoTools = s.NoTools
	r.Outcomes = s.Outcomes
	r.Requester = s.Requester
	r.Grant = s.Grant
	r.NewSession = opened
	if opened {
		r.Follows = s.Follows
	}
	r.Meter = s.Meter
	r.Notify = s.Notify
	if s.After != "" {
		// Queued behind the thread's run: the sweep lets it go (run.QueueLook).
		r.After, r.Wait = s.After, rn.now().UTC().Add(run.QueueLook)
	}
	r.AgentVersion = d.Version
	if trial {
		r.Draft = s.Draft
	}
	r.ID = id
	create := rn.Runs.Create
	if s.InChat {
		create = func(ctx context.Context, r run.Run) error { return rn.Runs.CreateInChat(ctx, r, s.ChatRun) }
	}
	if err := create(ctx, r); err != nil {
		if opened {
			if derr := rn.Sessions.Delete(context.WithoutCancel(ctx), s.Tenant, s.Session); derr != nil {
				err = errors.Join(err, fmt.Errorf("runner: removing the session it opened: %w", derr))
			}
		}
		if s.ID != "" && errors.Is(err, run.ErrExists) { // another delivery stored it meanwhile
			if stored, gerr := rn.Runs.Get(ctx, s.Tenant, s.ID); gerr == nil {
				return stored, err
			}
		}
		if errors.Is(err, run.ErrChatRun) && s.ID != "" {
			// The message may join the run that was first, and then this one never comes: its caller says so.
			err = &server.ChatTaken{LetGo: letGo}
		}
		return run.Run{}, err
	}
	if len(files) > 0 {
		// The files go when the message does: its keep rule's retention, or
		// with its session.
		expires := filesExpire(rn.now(), d.Keep)
		if err := rn.Files.Bind(ctx, files, s.Session, r.ID, expires); err != nil {
			// Sent meanwhile by another message: this one isn't stored.
			cleanup := context.WithoutCancel(ctx)
			err = errors.Join(err, rn.Runs.Delete(cleanup, s.Tenant, r.ID))
			if opened {
				err = errors.Join(err, rn.Sessions.Delete(cleanup, s.Tenant, s.Session))
			}
			return run.Run{}, err
		}
	}
	stored = true
	return r, nil
}

// Startable is registry.ErrHalted while the agent or its tenant is halted,
// registry.ErrSwitching while it is switching versions, and nil when a run of
// it could start now: what a schedule's check asks before it reads the app, so
// a read refused for a halt or a switch is kept as that, never as a read that
// failed.
func (rn *Runner) Startable(ctx context.Context, tenant, agent string) error {
	if err := rn.notHalted(ctx, tenant, agent, time.Time{}); err != nil {
		return err
	}
	return rn.notSwitching(ctx, tenant, agent)
}

// notSwitching is registry.ErrSwitching while the agent is switching
// versions (kiff/tafs#107), and nil otherwise.
func (rn *Runner) notSwitching(ctx context.Context, tenant, agent string) error {
	sw, on, err := registry.SwitchUnderWay(ctx, rn.Builder.Agents, tenant, agent, rn.now())
	if err != nil {
		return fmt.Errorf("runner: reading whether the agent is switching versions: %w", err)
	}
	if on {
		return fmt.Errorf("%w (to version %d)", registry.ErrSwitching, sw.N)
	}
	return nil
}

// mayUse is run.ErrNoAccess unless the requester may use the agent (#221):
// a member, as the account answers; anyone else, as before. An answer that
// couldn't be had is no.
func (rn *Runner) mayUse(ctx context.Context, tenant, agent string, q run.Requester) error {
	if rn.Access == nil || q.Kind != run.ByMember {
		return nil
	}
	a, err := rn.Access(ctx, tenant, agent, q.ID)
	if err != nil {
		return fmt.Errorf("%w: the account couldn't say: %v", run.ErrNoAccess, err)
	}
	if !a.Use {
		return errDenied
	}
	return nil
}

// errDenied is the account's "no", as against no answer.
var errDenied = fmt.Errorf("%w: the account says no", run.ErrNoAccess)

// notHalted is registry.ErrHalted while the agent or its tenant is halted,
// or for a run created at or before the latest halt
// (created zero: none to check), so what came before a halt never runs, even
// once resumed; nil otherwise.
func (rn *Runner) notHalted(ctx context.Context, tenant, agent string, created time.Time) error {
	h, err := registry.Halts(ctx, rn.Builder.Agents, tenant, agent)
	if err != nil {
		return fmt.Errorf("runner: reading whether the agent is halted: %w", err)
	}
	if h.On {
		return registry.ErrHalted
	}
	if !created.IsZero() && h.Before(created) {
		return fmt.Errorf("%w: the run is from before its latest halt", registry.ErrHalted)
	}
	return nil
}

// Execute claims the run and runs it to its next stop, passing each event to
// emit (nil: none). A PENDING run starts from its input; a PAUSED one, once
// KIFF has resolved all it waits for, continues from the turn it paused in
// with its held calls' outcomes. It returns the run as stored at that stop.
//
// A run that fails is stored ERROR, and Execute returns the cause too. A run
// another invocation claimed first is left alone: run.ErrConflict, or
// run.ErrTransition once it has moved on.
func (rn *Runner) Execute(ctx context.Context, tenant, id string, emit func(agent.Event)) (run.Run, error) {
	var worked atomic.Int64
	count := func(e agent.Event) {
		if e.Kind == agent.CallResult && e.Tool == workout.Name && e.Result != nil && !e.Result.IsError {
			worked.Add(1)
		}
		if e.Kind == agent.CallResult && e.Result != nil && len(e.Result.Refused) > 0 && rn.Log != nil {
			// Which of our own refusals it was, so that one that keeps coming is found without a run's words being read.
			rn.Log.Info("own tool refused", "tool", e.Tool, "why", e.Result.Refused)
		}
		if emit != nil {
			emit(e)
		}
	}
	r, err := rn.execute(ctx, tenant, id, count)
	// A card that stood, answered while the run answered its person's message, leaves the run paused with nothing to
	// wait for: nobody else goes on with it, so it goes on here, once.
	if err == nil && answeredWhileItWorked(r, rn.now()) {
		r, err = rn.execute(ctx, tenant, id, count)
	}
	// A run another invocation claimed, or one that had already ended, ended there: logged
	// there, never twice.
	if !errors.Is(err, run.ErrConflict) && !errors.Is(err, run.ErrTransition) {
		rn.logEnd(r, worked.Load(), errors.Is(err, agent.ErrNothingSaid))
	}
	return r, err
}

// answeredWhileItWorked reports whether r, paused, waits for nothing, a card of it having stood while it went on for its
// person's message, and been answered or run out meanwhile.
func answeredWhileItWorked(r run.Run, now time.Time) bool {
	if r.Status != run.Paused || len(r.Requirements) == 0 {
		return false
	}
	for _, q := range r.Requirements {
		if !q.Resolved(now) {
			return false
		}
	}
	return slices.ContainsFunc(r.Requirements, func(q run.Requirement) bool { return !q.Standing.IsZero() })
}

// logEnd writes a run's end to Log, when set and the run is final: what
// started it and how it ended, as codes only, beside "run started", and like it
// with no id and none of the run's input, output or error words. Every run an
// invocation executes ends here once, a scheduled one included, so how runs end
// can be counted from the logs. said is whether it ended in words (a failed run keeps those of its last pause). code is run.ErrorCode's: one of the AI's
// failures (unavailable, a daily limit), empty for any other error. worked is
// how many times the agent worked figures out with its own tool on the way to
// this end: that it did, and never a figure. nothingSaid is whether it failed for that alone (agent.ErrNothingSaid), which
// its stored error words don't tell apart from another failure.
func (rn *Runner) logEnd(r run.Run, worked int64, nothingSaid bool) {
	if rn.Log == nil || !r.Status.Final() {
		return
	}
	rn.Log.Info("run ended", "trigger", string(r.Trigger), "status", string(r.Status), "stop", r.Stop,
		"code", run.ErrorCode(r.Error), "refused", r.Refusal != "", "said", r.Status != run.Error && r.Output != "", "worked_out", worked,
		"nothing_said", nothingSaid)
}

func (rn *Runner) execute(ctx context.Context, tenant, id string, emit func(agent.Event)) (run.Run, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = rn.now().Add(MaxRun)
	}
	// Claiming and preparing the run have the whole deadline, as does the
	// lease. Only the loop stops StopTimeout short of it, so storing where it
	// stopped has time before the invocation is gone.
	ctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	loop, cancelLoop := context.WithDeadline(ctx, deadline.Add(-StopTimeout))
	defer cancelLoop()

	// Where the start goes, step by step, from this invocation's first read.
	sp := &steps{now: rn.now, last: rn.now()}
	r, err := rn.Runs.Get(ctx, tenant, id)
	if err != nil {
		return run.Run{}, err
	}
	if r.Status == run.Pending && r.After != "" {
		return r, run.ErrQueued // the sweep starts it once the thread's run before it is done
	}
	if !r.Created.IsZero() {
		// Before this invocation read it: the request that made it, and any wait.
		sp.list = append(sp.list, session.Span{Name: "before", MS: max(0, sp.last.Sub(r.Created).Milliseconds())})
	}
	sp.mark("run")
	paused := r.Status == run.Paused
	if holds, _, resumes := splitCards(r.Requirements); paused && len(holds)+len(resumes) > 0 && rn.Collect == nil {
		return r, ErrNoCollect // a run that waits only on cards has their answers already
	}
	x := &execution{rn: rn, tenant: tenant, id: id, claim: run.NewID(), sessionID: r.Session}
	if r, err = run.Claim(ctx, rn.Runs, tenant, id, x.claim, deadline, rn.now()); err != nil {
		return r, err
	}
	sp.mark("claim")
	// The lease reaches run.LeaseSpan ahead and is renewed on a heartbeat
	// while the invocation goes, a model turn or a tool call in flight
	// included: a dead invocation is seen by the sweep within that span,
	// not at its deadline, and a live one is never taken for dead. A beat
	// that finds the lease lost stops the invocation: the sweep may have
	// carried the run on.
	go x.heartbeat(ctx, cancel, deadline)
	// Checked once the run is claimed: a switch begins only while none of
	// the agent's runs is active, so either it saw this one, or this sees
	// the switch. A paused run goes back to waiting; a new one doesn't start.
	if r.Trigger != run.ByTrial {
		if err := rn.notSwitching(ctx, tenant, r.Agent); err != nil {
			return x.notRun(ctx, r, paused, nil, FailedSwitching, err)
		}
	}
	sp.mark("switching")

	// Checked once the run is claimed too, as the switch is: a halt cancels
	// the agent's active runs once it is stored, so either it saw this one,
	// or this sees the halt. A new run ends CANCELLED, never started. A
	// paused one isn't collected: collecting an approved hold is what has
	// KIFF send it, and a halt holds here even when KIFF can't be asked. It
	// records each held call as not sent and ends at its first checkpoint,
	// before any model turn.
	err = rn.notHalted(ctx, tenant, r.Agent, r.Created)
	sp.mark("halted")
	if err != nil {
		x.halted = paused
		if !paused {
			next, serr := x.saveStop(ctx, func(n *run.Run) error {
				n.Status, n.Cancel, n.Error, n.Expires = run.Cancelled, true, FailedHalted, expires(nil, rn.now())
				return nil
			})
			return next, errors.Join(err, serr)
		}
		if !r.Cancel {
			if r, err = x.save(ctx, func(n *run.Run) error { n.Cancel = true; return nil }); err != nil {
				return x.notRun(ctx, r, true, nil, "", err)
			}
		}
	}

	// A trial runs its own version, its tools marked so its writes are only
	// decided and its notes kept as they are (kiff/tafs#107); any other run
	// runs the live one.
	version := 0
	if r.Trigger == run.ByTrial {
		ctx = run.WithTrial(ctx, run.Trial{Draft: r.Draft, Run: r.ID})
		loop = run.WithTrial(loop, run.Trial{Draft: r.Draft, Run: r.ID})
		version = r.AgentVersion
	}
	// The member who asked must still be able to use the agent (#221): a run
	// of someone who lost it ends CANCELLED, never started; a paused one
	// stops at its first checkpoint, as a halted one does.
	err = rn.mayUse(ctx, tenant, r.Agent, r.Requester)
	sp.mark("access")
	if err != nil {
		x.noAccess = true
		if !paused {
			next, serr := x.saveStop(ctx, func(n *run.Run) error {
				n.Status, n.Cancel, n.Error, n.Expires = run.Cancelled, true, FailedNoAccess, expires(nil, rn.now())
				return nil
			})
			return next, errors.Join(err, serr)
		}
	}

	// A question to the person that lapsed with no answer (run.ReplyWait):
	// the run stops at its first checkpoint, before any model turn, saying it
	// stopped waiting. Like a halt, nothing it waited on is collected, so an
	// approved hold isn't sent. A run someone cancelled meanwhile ends as
	// cancelled, not as lapsed.
	if paused && !r.Cancel && !x.halted && !x.noAccess && slices.ContainsFunc(r.Requirements, func(q run.Requirement) bool { return q.Lapsed(rn.now()) }) {
		x.lapsed = true
		// A scheduled run's question that waited until the job's next run says so.
		x.lapsedNextRun = slices.ContainsFunc(r.Requirements, func(q run.Requirement) bool { return q.UntilNextRun && q.Lapsed(rn.now()) })
		if r, err = x.save(ctx, func(n *run.Run) error { n.Cancel = true; return nil }); err != nil {
			return x.notRun(ctx, r, true, nil, "", err)
		}
	}

	// Its tools know their run, and act for whoever asked: the memory tool
	// reads and writes that person's notes (#219).
	ctx = run.WithRef(ctx, run.Ref{Session: r.Session, Run: r.ID})
	loop = run.WithRef(loop, run.Ref{Session: r.Session, Run: r.ID})
	ctx, loop = run.WithDone(ctx, r.Done), run.WithDone(loop, r.Done)
	// One set of checks for this execution: a step answered "done" as it's collected waits for the run's read.
	checks := &run.Checks{}
	ctx, loop = run.WithChecks(ctx, checks), run.WithChecks(loop, checks)
	if r.Requester.Key() != "" {
		ctx = run.WithRequester(ctx, r.Requester)
		loop = run.WithRequester(loop, r.Requester)
	}
	if r.DeliverTo != nil && r.Requester.Kind == run.ByMember {
		ctx = run.WithDeliverTo(ctx, *r.DeliverTo)
		loop = run.WithDeliverTo(loop, *r.DeliverTo)
	}
	if r.Grant != "" {
		ctx = run.WithGrant(ctx, r.Grant)
		loop = run.WithGrant(loop, r.Grant)
	}
	a, d, err := rn.Builder.BuildVersion(ctx, tenant, r.Agent, r.ID, version)
	if err != nil {
		if paused && keyRefused(err) {
			return x.keyGone(ctx, r, fmt.Errorf("building the agent: %w", err))
		}
		return x.notRun(ctx, r, paused, d.Keep, FailedBuild, fmt.Errorf("building the agent: %w", err))
	}
	sp.add("build", a.StartSpans)
	// The plan KIFF said at the run's start: every turn's share of Bedrock's
	// day, a resumed run's too, is sized by it.
	a.Plan = r.Plan
	if held := r.Plan.RunMicroUSD; held > 0 && held < a.MaxCost {
		// KIFF holds this much for the run and no more: it stops there as at its
		// own cap, at a turn's end, and answers from what it read.
		a.MaxCost, x.heldCap = held, true
	}
	a.Tools = x.watchSkillReads(a.Tools)
	a.RecordTotals = rn.RecordTotals
	a.KeepSends = rn.KeepSends
	a.Cancel = x.cancelled
	a.Steer = x.steered
	a.SteerWaiting = x.steerWaiting
	// What the person said: this run's own words, and what they wrote at the set-up of the version it runs (ownSaid).
	x.said = append(saidOf(r), ownSaid(r, d)...)
	a.Said = func() []string { return slices.Clone(x.said) }
	a.Checkpoint = x.checkpoint
	a.Recorded = x.recorded
	a.Now = rn.now // a card waits run.CardWait from the runner's clock
	a.Attachments = r.Attachments
	a.Aside = r.Aside
	a.Service = r.Requester.Kind != run.ByMember
	if rn.Files != nil {
		a.Load = func(ctx context.Context, msgs []model.Message) error { return rn.Files.Load(ctx, tenant, msgs) }
		a.KeepFile = func(ctx context.Context, f tool.File) (model.GivenFile, error) {
			given, err := rn.Files.Keep(ctx, tenant, r.Agent, r.Session, r.ID, filesExpire(rn.now(), d.Keep), f)
			if errors.Is(err, attach.ErrNotKept) {
				// Our own store's word is for our log: the model hears what to do.
				slog.WarnContext(ctx, "runner: a file a call gave wasn't kept", slog.String("run", r.ID), logsafe.Attr(err))
				err = errors.New("it couldn't be opened just now; make the call again")
			}
			return given, err
		}
	}
	sess, events, err := rn.Sessions.Read(ctx, tenant, r.Session)
	if err != nil {
		return x.notRun(ctx, r, paused, d.Keep, FailedStart, fmt.Errorf("reading its session: %w", err))
	}
	sp.mark("session")
	// The session's skills, their bodies after the instructions in the
	// definition's order: one added mid-conversation is
	// read before each turn and appended, never inserted, so the cached
	// prefix holds; a tool's answer never carries one.
	if len(sess.Skills) > 0 {
		text, err := registry.SessionSkillText(ctx, rn.Builder.Skills, tenant, d, sess.Skills)
		if err != nil {
			return x.notRun(ctx, r, paused, d.Keep, FailedStart, fmt.Errorf("reading its skills: %w", err))
		}
		a.System += text
		sp.mark("session skills")
	}
	a.Reload = x.addedSkills(d, sess.Skills)
	if err := x.limit(ctx, &a, d, sess); err != nil {
		return x.notRun(ctx, r, paused, d.Keep, FailedStart, fmt.Errorf("limiting it to its session: %w", err))
	}
	if r.Aside != "" {
		a.Tools = asideTools(a.Tools, r.AsideTools)
	}
	if r.NoTools {
		// A turn offered no tool: none goes to the model, and a call it makes anyway is to no tool.
		a.Tools = nil
	}
	if sess.Kind == session.KindChat {
		a.System += "\n\n" + namesNote(a.Tools) // the same for each of the agent's chats, so it caches
	}
	p, err := rn.past(ctx, sess, events, r, d, a.Tools)
	if err != nil {
		return x.notRun(ctx, r, paused, d.Keep, FailedStart, fmt.Errorf("reading its history: %w", err))
	}
	sp.mark("history")
	a.Fast = fast(d, r.Trigger, events)
	rec, err := session.NewRecorderAt(rn.Sessions, d.Keep, rn.now)
	if err != nil {
		return x.notRun(ctx, r, paused, d.Keep, FailedStart, err)
	}
	rec.Sealing(rn.Sealer)

	if !paused {
		recording, err := rec.Start(ctx, sess, r.ID, r.Created)
		if err != nil {
			return x.notRun(ctx, r, false, d.Keep, FailedStart, fmt.Errorf("starting its recording: %w", err))
		}
		sp.mark("recording")
		if len(p.fold) > 0 {
			a.Spent = rn.fold(loop, a, recording, &p)
			sp.mark("fold")
		}
		history, _ := p.history()
		a.HistoryPrev = p.prevEnd(history)
		a.Preface = p.preface(loop, a.Tools, rn.today(loop, r))
		// From the run's creation to its first model turn: the claim, the
		// build, the session's read and any cold start, on that turn's Usage,
		// with where it went step by step (its spans), logged too.
		a.Started = rn.now().Sub(r.Created)
		sp.mark("preface")
		a.StartSpans = sp.list
		rn.logStart(r, sess.Kind, a.Started, sp.list)
		out, msgs, err := agent.Run(loop, a, recording, history, r.Input, emit)
		out, err = x.more(loop, a, recording, msgs, out, err, emit)
		return x.stop(ctx, recording, d.Keep, out, err)
	}
	// The recording resumes before KIFF is asked: collecting forwards an
	// approved call, once, so nothing may fail between it and recording
	// what it returned.
	recording, err := rec.Resume(ctx, sess, r.ID)
	if err != nil {
		return x.notRun(ctx, r, true, d.Keep, FailedStart, fmt.Errorf("resuming its recording: %w", err))
	}
	// Summarised before KIFF is asked, so nothing slow comes between
	// collecting and recording.
	if len(p.fold) > 0 {
		a.Spent = rn.fold(loop, a, recording, &p)
	}
	// A card's answer is on the run; only KIFF's holds are collected, and a
	// crashed turn's calls (resumes), each by its operation ID.
	holds, cards, resumes := splitCards(r.Requirements)
	var held []agent.ToolResultBody
	// Collecting an approved hold is what has KIFF send it: not for a halted
	// agent, nor for a member who may no longer use it (#221).
	switch {
	case len(holds) == 0:
	case r.Resumes > 0 && (x.halted || x.noAccess):
		// The run was cut off before: it may have collected them already, so
		// nobody says they weren't sent. A question that lapsed had lapsed
		// then too, so there nothing was.
		held = notCollected(holds, ResumeNotCollected)
	case x.halted:
		held = notCollected(holds, NotCollected)
	case x.noAccess:
		held = notCollected(holds, NotCollectedNoAccess)
	case x.lapsed:
		held = notCollected(holds, NotCollectedNoReply)
	default:
		if held, err = rn.Collect(ctx, a, holds); err != nil {
			return x.repause(ctx, recording, r, fmt.Errorf("collecting its held calls: %w", err))
		}
	}
	for i := range held {
		if x.halted || x.noAccess || x.lapsed {
			break // never asked of KIFF: not an outcome to explain
		}
		for _, q := range holds {
			if q.CallID == held[i].CallID {
				held[i].Result = HeldOutcome(q, held[i].Result)
				if held[i].Same {
					held[i].Text = AskedTwice + "\n\n" + held[i].Text
				}
			}
		}
	}
	// A call the owner didn't approve is theirs to ask for again, never the
	// run's: the identical call isn't sent again in this run.
	// Kept on the run across its pauses, so a later pause doesn't forget it.
	if !x.halted && !x.noAccess && !x.lapsed {
		x.notAgain = unapproved(r.NotAgain, holds, held)
	}
	for _, q := range cards {
		if q.Event() {
			held = append(held, waitResult(a, q))
			continue
		}
		if q.Stands(rn.now()) {
			held = append(held, StandsResult(q, rn.now()))
			continue
		}
		held = append(held, CardResult(q))
	}
	resumed, err := rn.resumed(ctx, a, r, resumes, x.halted || x.noAccess || x.lapsed)
	if err != nil {
		return x.repause(ctx, recording, r, fmt.Errorf("collecting its crashed turn's calls: %w", err))
	}
	held = append(held, resumed...)
	a.Tools = notAgain(a.Tools, x.notAgain) // once nothing is collected through them any more
	// A run restarted from its start (the sweep's resume with no acting
	// turn, and no pause before it) has its input on the record from its first start, unless that
	// start stopped before it got to recording it.
	a.Restarted = slices.ContainsFunc(events, func(e session.Event) bool { return e.Run == r.ID && e.Kind == session.OwnerMessage })
	history, _ := p.history()
	a.HistoryPrev = p.prevEnd(history)
	a.Source = sourceOf(r)
	a.Preface = p.preface(loop, a.Tools, rn.today(loop, r))
	if r.Paused != nil && len(r.Paused.Preface) > 0 {
		// The preface the run first sent, as it was: a state note that
		// appeared since, or a new minute in the date, would otherwise change
		// the conversation's first message, and nothing after it would read
		// from the cache. What changed goes after the continuation's results.
		a.Preface, a.Since = r.Paused.Preface, since(r.Paused.Preface, a.Preface)
	}
	if p.later.Text != "" {
		a.Since = append(a.Since, p.later)
	}
	a.TakeBack = func(ctx context.Context, call string) error {
		_, err := run.TakeBack(ctx, rn.Runs, r.Tenant, r.ID, call, rn.now())
		return err
	}
	out, msgs, err := agent.Continue(loop, a, recording, history, r, held, emit)
	out, err = x.more(loop, a, recording, msgs, out, err, emit)
	return x.stop(ctx, recording, d.Keep, out, err)
}

// answeredMeanwhile is reqs, a pause's requirements, with each card that
// stood answered as stored on n, the run before the pause: its person may
// answer it while the run answers their message (run.AnswerCard), and that
// answer is theirs, kept.
func answeredMeanwhile(n run.Run, reqs []run.Requirement) []run.Requirement {
	for i, q := range reqs {
		if q.Standing.IsZero() || !q.Answered.IsZero() {
			continue
		}
		for _, s := range n.Requirements {
			if s.CallID == q.CallID && s.Card() && !s.Answered.IsZero() {
				reqs[i].Answered, reqs[i].Answer, reqs[i].Result, reqs[i].Key = s.Answered, s.Answer, s.Result, s.Key
			}
		}
	}
	return reqs
}

// NotCollected is a held call's result when the run's agent was halted before
// it was collected: nothing asked KIFF for it, so it
// wasn't sent.
const NotCollected = "The agent was halted before this call was collected. It was not sent."

// NotCollectedNoAccess is a held call's result when the member who asked
// may no longer use the agent (#221): it wasn't collected, so not sent.
const NotCollectedNoAccess = "The person who asked may no longer use this agent, so this call wasn't collected. It was not sent."

// NotCollectedNoReply is a held call's result when the run's question to
// the person lapsed with no answer: the run stopped, so it wasn't collected,
// and not sent.
const NotCollectedNoReply = "No one answered the run's question within 24 hours, so it stopped, and this call wasn't collected. It was not sent."

// notCollected is each requirement's result as text.
func notCollected(reqs []run.Requirement, text string) []agent.ToolResultBody {
	out := make([]agent.ToolResultBody, 0, len(reqs))
	for _, q := range reqs {
		out = append(out, agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: text, IsError: true}})
	}
	return out
}

// splitCards is reqs' held calls, then its cards and its events (both
// answered on the run itself), then a crashed turn's calls.
func splitCards(reqs []run.Requirement) (holds, cards, resumes []run.Requirement) {
	for _, q := range reqs {
		switch {
		case q.Card() || q.Event():
			cards = append(cards, q)
		case q.Resume():
			resumes = append(resumes, q)
		default:
			holds = append(holds, q)
		}
	}
	return holds, cards, resumes
}

// resumed is the result of each call of a crashed run's acting turn that had
// none (run.KindResume). A call through KIFF's gateway is repeated with its
// operation ID: KIFF gives back its first outcome if it went out, and makes it
// once if it didn't. Any other call is told it was cut off. With stop set (a
// halted agent, or a member who may no longer use it), nothing is repeated.
// Nor is a call the owner refused earlier in the run (Run.NotAgain): the run
// hadn't sent it, so KIFF would take it as a new one.
func (rn *Runner) resumed(ctx context.Context, a agent.Agent, r run.Run, resumes []run.Requirement, stop bool) ([]agent.ToolResultBody, error) {
	gateway := map[string]bool{}
	for _, t := range a.Tools {
		gateway[t.Spec().Name] = t.Gateway()
	}
	var out []agent.ToolResultBody
	var ask []run.Requirement
	for _, q := range resumes {
		switch {
		case refusedBefore(r.NotAgain, q.Tool, q.Input):
			out = append(out, agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: NotAgain, IsError: true}})
		case !gateway[q.Tool]:
			out = append(out, agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: CutOff, IsError: true}})
		case stop:
			out = append(out, agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: ResumeNotCollected, IsError: true}})
		default:
			q.Operation = run.OperationOf(r.ID, q.CallID, q.Input)
			ask = append(ask, q)
		}
	}
	if len(ask) == 0 {
		return out, nil
	}
	got, err := rn.Collect(ctx, a, ask)
	if err != nil {
		return nil, err
	}
	for i := range got {
		if rn.Settle != nil {
			for _, q := range ask {
				if q.CallID == got[i].CallID {
					if got[i].Result, err = rn.Settle(ctx, a, q, got[i].Result); err != nil {
						return nil, err
					}
				}
			}
		}
		got[i].Result = ResumedOutcome(got[i].Result)
	}
	return append(out, got...), nil
}

// CutOff is the result of a call of a crashed turn that isn't KIFF's: the run
// stopped before its result was kept.
const CutOff = "The run stopped before this call's result was kept, and it was restarted. Whether the call took effect is unknown: make it again only if it's still needed and safe to repeat."

// ResumeNotCollected is the result of a call that was out when its run was cut
// off, a crashed turn's or one its person had answered, when the agent was
// halted, or the member may no longer use it, before the call was checked.
const ResumeNotCollected = "The run stopped while this call was out, and it wasn't checked before the agent stopped: whether it went out is unknown. Don't repeat it; check first."

// ResumedOutcome is the outcome KIFF gave back for a crashed turn's call,
// repeated by its operation ID, as the run reads it.
func ResumedOutcome(res tool.Result) tool.Result {
	notSent := func(why string) tool.Result {
		res.Text = why + "\n\nKIFF said: " + res.Text
		res.IsError = true
		return res
	}
	const restarted = "The run stopped while this call was out, and was restarted. KIFF answered the call again by its operation ID"
	switch res.State {
	case tool.StateRefused:
		return notSent(restarted + ": it refused it, so it was not sent.")
	case "failed":
		return notSent(restarted + ": it could not send it, so it was not sent.")
	case "unknown":
		return notSent(restarted + ": it sent it, but the tool's response was lost, so whether it took effect is unknown. Don't repeat it; check first.")
	}
	if res.ConnectionRefused() {
		res.Text = restarted + ": its connection refused it before sending anything, so it was not sent.\n\nThe connection said: " + res.Text
		res.IsError = true
		return res
	}
	res.Text = restarted + ", so it was made once, not twice. The tool answered:\n\n" + res.Text
	return res
}

// NoAnswer is a card's result when it stopped waiting (run.CardWait) with
// no answer.
const NoAnswer = "The owner didn't answer this card: that's neither a yes nor a no, and nothing was approved by it. Don't assume an answer: ask again only if it's still needed."

// StandsOpen is a card's call's result as the model reads it when the run
// went on before its person answered it, for a message they wrote meanwhile
// (run.Requirement.Standing). It isn't an answer: the card stays open, and
// its answer comes later on its own.
const StandsOpen = "Not answered yet: the owner wrote to you while this card waited, and their message follows, as their own. The card stays open for them to answer, and approves nothing until they do; their answer comes to you later, on its own."

// StandsResult is q's call's result while its card stands: StandsOpen, and
// how long ago it was shown, as of now.
func StandsResult(q run.Requirement, now time.Time) agent.ToolResultBody {
	text := StandsOpen
	if !q.Expires.IsZero() {
		if ago := now.Sub(q.Expires.Add(-run.CardWait)).Round(time.Minute); ago >= time.Minute {
			text += " It was shown " + ago.String() + " ago."
		}
	}
	return agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: text}}
}

// CardResult is a card's answer as the show call's result: what the owner
// chose, as recorded on the run (run.AnswerCard), with what it means
// (show.WithMeans), or NoAnswer.
func CardResult(q run.Requirement) agent.ToolResultBody {
	if q.Answered.IsZero() || len(q.Result) == 0 {
		return agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: NoAnswer}}
	}
	// The owner wrote instead of answering: set aside, with none of their
	// words, which the run gives the model as their own turn (agent.OwnerWrote).
	// A taf's question is answered by what they wrote or chose: said so, never
	// set aside, and still with none of their words.
	if agent.OwnerWrote(q) != "" {
		if agent.IsReply(q) {
			return agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: agent.Replied}}
		}
		return agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: agent.SetAside}}
	}
	return agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: show.WithMeans(q.Input, q.Result)}}
}

// waitResult is an event's requirement as the call's result: the event's
// payload, read as any answer of its tool (agent.Read) and said to be the
// outcome that came later; or, with no event by
// the deadline, a timed-out result that says so and names the wait, in
// JSON the model can act on, never an error.
func waitResult(a agent.Agent, q run.Requirement) agent.ToolResultBody {
	event := ""
	if q.Wait != nil {
		event = q.Wait.Event
	}
	if q.Answered.IsZero() || len(q.Result) == 0 {
		body, _ := json.Marshal(map[string]any{"timed_out": true, "event": event})
		return agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: "The outcome of this call didn't come in time: no " + event + " event arrived before the wait ran out. Don't assume it happened or didn't; check with a read if one exists, or tell the owner.\n" + string(body)}}
	}
	came := a.Read(q.Tool, q.Input, tool.Result{Text: string(q.Result)})
	came.Text = "The outcome of this call came later, as the " + event + " event:\n" + came.Text
	return agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: came}
}

// AskedTwice opens the result of a call that its turn asked for twice: the
// answer after it is the other one's, so nobody reads two where one was made.
const AskedTwice = "This same call was asked for twice in one turn. KIFF asked the owner once for both, and at most one was sent: what follows is that one's outcome, and not a second one's."

// HeldOutcome is a collected held call's result, opening with what happened
// to the call. The model last saw KIFF hold it, and its Card, which the call
// was outside; a bare tool answer then reads as KIFF having sent a call it
// should have held. Two things are said apart: the owner's decision, from
// the answer recorded on the requirement, and the delivery, from KIFF's
// state on the collected result. The call is said to be sent only when KIFF
// forwarded it and its connection took it; an approved one that wasn't sent
// used up the owner's yes, so the run says why before it asks again. With no
// answer recorded (no alert came), a forwarded call was approved, as KIFF
// sends a held call only then.
func HeldOutcome(q run.Requirement, res tool.Result) tool.Result {
	notSent := func(why string) tool.Result {
		res.Text = why + "\n\nKIFF said: " + res.Text
		res.IsError = true
		return res
	}
	switch q.Answer {
	case "refused", "rejected":
		return notSent("KIFF held this call for the owner, who refused it. It was not sent. " + AskTheOwner)
	case "expired":
		return notSent("KIFF held this call for the owner, and the hold expired without an answer. It was not sent. " + AskTheOwner)
	case "invalidated", "withdrawn":
		return notSent("KIFF held this call for the owner, and it was withdrawn because the run was asked to stop. It was not sent.")
	}
	approved := q.Answer == "approved"
	held := "KIFF held this call for the owner"
	if approved {
		held += ", who approved it"
	}
	if res.ConnectionRefused() {
		res.Text = "KIFF held this call for the owner, who approved it, but its connection refused it before sending anything. It was not sent. " + SayWhyFirst + "\n\nThe connection said: " + res.Text
		res.IsError = true
		return res
	}
	switch res.State {
	case tool.StateRefused:
		if approved {
			return notSent(held + ", but KIFF refused it when it came to send it (its Card may have changed). It was not sent. " + SayWhyFirst)
		}
		return notSent(held + ", and it was not approved (refused, or the hold expired). It was not sent. " + AskTheOwner)
	case "failed":
		why := held + ". KIFF could not send it, so it was not sent."
		if approved {
			why += " " + SayWhyFirst
		}
		return notSent(why)
	case "unknown":
		res.Text = held + ". KIFF sent it, but the tool's response was lost: whether it took effect is unknown. Don't repeat it; check first.\n\nKIFF said: " + res.Text
		res.IsError = true
		return res
	}
	res.Text = "KIFF held this call for the owner, who approved it. KIFF then sent it, once. The tool answered:\n\n" + res.Text
	return res
}

// Ended ends what a run left open when its invocation is gone: its recording,
// so what was kept only until the run's end is dropped, and its session's
// retention starts again. It is the sweep's run.Sweeper.Ended, and accepts a
// run whose recording has ended already, or never began.
func (rn *Runner) Ended(ctx context.Context, r run.Run) error {
	var keep session.Policy
	switch d, err := rn.Builder.Agents.Get(ctx, r.Tenant, r.Agent); {
	case err == nil:
		keep = d.Keep
	case !errors.Is(err, registry.ErrNotFound): // a removed agent's sessions go with it
		return err
	}
	err := rn.Sessions.EndRun(ctx, r.Tenant, r.Session, r.ID, expires(keep, rn.now()))
	if errors.Is(err, session.ErrEnded) || errors.Is(err, session.ErrNotFound) {
		return nil
	}
	return err
}

// Held holds the recording of a run whose invocation stopped while it acted,
// so continuing it resumes the recording: the sweep's run.Sweeper.Hold.
func (rn *Runner) Held(ctx context.Context, r run.Run) error {
	return rn.Sessions.Hold(ctx, r.Tenant, r.Session, r.ID)
}

// Expires is when a run the sweep ends at now may go: its agent's keep rules,
// as when the runner ends a run itself. It is the sweep's run.Sweeper.Expires,
// which can't fail, so an agent that can't be read (removed, or a failed
// read) gives UnknownKeep: the run is kept a bounded time, never for good.
func (rn *Runner) Expires(ctx context.Context, r run.Run, now time.Time) time.Time {
	d, err := rn.Builder.Agents.Get(ctx, r.Tenant, r.Agent)
	if err != nil {
		return expires(nil, now)
	}
	return expires(d.Keep, now)
}

// fold summarises the runs of p that no longer fit, after its summary, and
// records the new summary in rec, so later runs start from it. A summary
// that fails leaves those runs out, said so (DroppedNote). It returns what
// summarising cost.
func (rn *Runner) fold(ctx context.Context, a agent.Agent, rec *session.Recording, p *past) int64 {
	prior, runs := "", 0
	if p.summary != nil {
		prior, runs = p.summary.Text, p.summary.Runs
	}
	text, cost, err := agent.Summarize(ctx, a, rec, prior, flatten(p.fold))
	if err != nil {
		p.dropped, p.fold = true, nil
		return cost
	}
	s := session.SummaryBody{Text: text, Opening: p.opening, Through: p.fold[len(p.fold)-1].id, Runs: runs + len(p.fold)}
	// Not recorded, the summary still serves this run; the next one makes it again.
	_ = rec.Record(session.Summary, s)
	p.summary, p.fold = &s, nil
	return cost
}

// Own reports whether a run's error is one this runner stored itself: when it
// ended the run (FailedRun, FailedTime, FailedAIUnavailable, the two
// FailedAILimit reasons, FailedTools, FailedFirstTurn) or stopped it before its loop
// (FailedBuild, FailedStart, FailedSwitching). Never one the sweep set for a
// run nobody was left to end, whose stored turns may be behind what it did.
func Own(err string) bool {
	switch err {
	case FailedRun, FailedTime, FailedAIUnavailable, FailedAILimitAccount, FailedAILimitService, FailedBuild, FailedStart, FailedSwitching, FailedTools, FailedFirstTurn:
		return true
	}
	return false
}

// failed is what the Error of a run whose loop failed with err says. turns
// is how many of its model turns came back, from the run's start: with none,
// it made no call, and a failure that isn't the time limit or our balance
// says so, so the person can tell a run that never started from one that
// stopped partway.
func failed(err error, turns int) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return FailedTime
	// The account's share before the whole cap: a spent share is a capped error too.
	case errors.Is(err, model.ErrBackupShareSpent):
		return FailedAILimitAccount
	case errors.Is(err, model.ErrBackupCapped):
		return FailedAILimitService
	case errors.Is(err, model.ErrProviderBalance), errors.Is(err, model.ErrProviderLimit), errors.Is(err, model.ErrBackupOff):
		return FailedAIUnavailable
	case turns > 0:
		return FailedRun
	case errors.Is(err, model.ErrToolsRefused):
		return FailedTools
	}
	return FailedFirstTurn
}

// UnknownKeep is how long a run is kept once it has ended when its agent's
// keep rules are unknown (the agent was removed before the run executed), so
// nothing is kept for good by accident.
const UnknownKeep = 7 * 24 * time.Hour

// expires is when a run that ended at now may go, under keep (zero: kept
// until deleted); with no keep rules, after UnknownKeep.
func expires(keep session.Policy, now time.Time) time.Time {
	if keep == nil {
		return now.Add(UnknownKeep)
	}
	if d := keep.SessionRetention(); d > 0 {
		return now.Add(d)
	}
	return time.Time{}
}

// execution is one invocation's claim on a run.
type execution struct {
	// sessionID is the run's session, for the skills it gains mid-conversation.
	sessionID  string
	rn         *Runner
	tenant, id string
	claim      string
	// seen is the run as the last read left it, for the next use of it: the
	// steer check right after a checkpoint, or storing the stop right after
	// the check once the agent answered. One read for both.
	seen    run.Run
	hasSeen bool
	// said are the person's own words, as tafs cloud's masker left them, that the run has read so far: its
	// input's and those of the messages it took while it went (agent.Agent.Said).
	said []string
	// unread are the messages taken at the last checkpoint that no model
	// turn has read yet. A run that fails before one does gives them back
	// (stop), so the caller sends them on.
	unread []int
	// notAgain are the run's calls the owner didn't approve, this pause's
	// included: stored with whatever the run next saves (save), so a step
	// that takes the place of the pause they were answered in keeps them,
	// and they hold for all of it.
	// lapsedNextRun: the lapsed question waited until its schedule's next
	// run (run.Requirement.UntilNextRun), so the stop says so.
	lapsedNextRun bool
	// heldCap: the run's cost cap is what KIFF holds for it (run.StopShare).
	heldCap  bool
	notAgain []run.Call
	// halted: the agent was halted when this paused run was claimed, so its
	// held calls aren't collected, and it ends
	// CANCELLED saying so.
	halted bool
	// noAccess: the member who asked may no longer use the agent (#221), so
	// the run stopped at a checkpoint, saying so.
	noAccess bool
	// lapsed: the run's question to the person stopped waiting with no
	// answer (run.Requirement.Lapsed), so it stopped at its first
	// checkpoint, collecting nothing, saying so.
	lapsed bool
	// firstSkill is the first skill this invocation saw the run take up
	// (tookSkill), stored on the run with its next save (Run.FirstSkill).
	skillMu    sync.Mutex
	firstSkill string
}

// tookSkill notes a skill the run took up, "name" or "name@version": the
// first one is kept, the rest change nothing.
func (x *execution) tookSkill(ref string) {
	name, _, _ := strings.Cut(ref, "@")
	if name = strings.TrimSpace(name); name == "" {
		return
	}
	x.skillMu.Lock()
	defer x.skillMu.Unlock()
	if x.firstSkill == "" {
		x.firstSkill = name
	}
}

// tookFirst is the first skill tookSkill noted, or "".
func (x *execution) tookFirst() string {
	x.skillMu.Lock()
	defer x.skillMu.Unlock()
	return x.firstSkill
}

// cancelled is the loop's checkpoint: whether the run was asked to stop. A
// claim that no longer holds stops the run with run.ErrLeaseLost. A read that
// fails counts as not asked: a store's passing error shouldn't end a run, the
// next checkpoint reads again, and save still finds a lost lease.
func (x *execution) cancelled(ctx context.Context) (bool, error) {
	r, err := x.rn.Runs.Get(ctx, x.tenant, x.id)
	if err != nil {
		return false, nil
	}
	if r.Status != run.Running || r.Claim != x.claim || !x.rn.now().Before(r.Lease) {
		return false, run.ErrLeaseLost
	}
	// A turn ran since the last checkpoint: what it took has been read.
	x.seen, x.hasSeen, x.unread = r, true, nil
	// The member who asked may have lost the agent meanwhile (#221). A run
	// already going asks twice before it stops, so one passing failure to
	// answer doesn't end long work; a "no" stops it at once.
	if !x.noAccess {
		err := x.rn.mayUse(ctx, x.tenant, r.Agent, r.Requester)
		if err != nil && !errors.Is(err, errDenied) {
			err = x.rn.mayUse(ctx, x.tenant, r.Agent, r.Requester)
		}
		x.noAccess = err != nil
	}
	if x.noAccess {
		return true, nil
	}
	return r.Cancel, nil
}

// steerWaiting says whether the run holds a message the owner wrote that it hasn't taken, read from the
// store and taking nothing (the checkpoint's own read is left as it is). A message already taken doesn't
// count. A read that fails says yes: a call waiting on the owner then hands its pause to the model and sends
// nothing again, which is safe whatever the run holds, and the next checkpoint reads the run once more. A
// no could re-send a step planned on an instruction the owner has since corrected.
func (x *execution) steerWaiting(ctx context.Context) bool {
	r, err := x.rn.Runs.Get(ctx, x.tenant, x.id)
	return err != nil || len(r.Untaken()) > 0
}

// steered is the loop's other checkpoint: what the owner wrote to the run
// while it went and it hasn't taken, now marked taken, in order. It is
// marked taken before the loop records it, so a message is never taken
// twice; the run then sees it at its next model turn. A read or a write that
// fails otherwise (a passing store error, or the owner writing faster than
// the write's tries) takes nothing: the next checkpoint tries again. A lost
// claim stops the run, as at Cancel.
func (x *execution) steered(ctx context.Context) ([]run.Steering, error) {
	// The read just made: the checkpoint's, or the one once the agent answered.
	r, ok := x.take()
	if !ok {
		var err error
		if r, err = x.rn.Runs.Get(ctx, x.tenant, x.id); err != nil {
			return nil, nil
		}
	}
	if len(r.Untaken()) == 0 {
		return nil, nil
	}
	var took []run.Steering
	var said []string
	var at []int
	_, err := x.save(ctx, func(n *run.Run) error {
		took, said, at = nil, nil, nil // the change may be applied again, to the run as stored
		for i := range n.Steering {
			if !n.Steering[i].Taken {
				n.Steering[i].Taken = true
				took, at = append(took, n.Steering[i]), append(at, i)
				if w := steeredSaid(*n, n.Steering[i]); w != "" {
					said = append(said, w)
				}
			}
		}
		return nil
	})
	switch {
	case err == nil:
		x.unread = append(x.unread, at...)
		x.said = append(x.said, said...)
		return took, nil
	case errors.Is(err, run.ErrLeaseLost), errors.Is(err, run.ErrNotFound):
		return nil, err
	}
	return nil, nil
}

// saveStop is save for the writes a run's outcome depends on (where it
// stopped): an error that may pass (a throttled or dropped write) is tried
// again, backing off, until ctx ends. One that won't pass (the lease is lost,
// the run moved on or is gone) returns at once.
func (x *execution) saveStop(ctx context.Context, change func(*run.Run) error) (run.Run, error) {
	wait := 50 * time.Millisecond
	for {
		r, err := x.save(ctx, change)
		if err == nil || lasting(err) {
			return r, err
		}
		select {
		case <-ctx.Done():
			return r, err
		case <-time.After(wait):
		}
		wait = min(2*wait, time.Second)
	}
}

// lasting reports whether a save's error won't pass by trying again.
func lasting(err error) bool {
	for _, e := range []error{run.ErrLeaseLost, run.ErrConflict, run.ErrTransition, run.ErrNotFound, run.ErrFixed, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// take is the run as the last read left it, once: what the next step reads
// instead of reading again.
func (x *execution) take() (run.Run, bool) {
	r, ok := x.seen, x.hasSeen
	x.seen, x.hasSeen = run.Run{}, false
	return r, ok
}

// more gives the agent's answer one last look before the run stops (#102):
// a message the owner wrote while it answered is taken, and gets a turn. It
// reads the run once, and storing the stop uses that read, so a run that
// nobody steers reads no more than before. A message that comes after it is
// left on the run, not taken, for the caller to send.
func (x *execution) more(ctx context.Context, a agent.Agent, rec *session.Recording, msgs []model.Message, out agent.Outcome, err error, emit func(agent.Event)) (agent.Outcome, error) {
	for err == nil && out.Stop == agent.Answered {
		r, gerr := x.rn.Runs.Get(ctx, x.tenant, x.id)
		if gerr != nil {
			return out, nil
		}
		x.seen, x.hasSeen = r, true
		// Asked to stop while it answered: the answer stands, and a message
		// stays not taken, for the caller.
		if r.Cancel || len(r.Untaken()) == 0 {
			return out, nil
		}
		turns := out.Turns
		out, msgs, err = agent.More(ctx, a, rec, msgs, out, emit)
		if out.Turns == turns { // nothing taken (no turn left, or a passing failure)
			return out, err
		}
	}
	return out, err
}

// save stores change on the run while this invocation holds it. The
// execution keeps no copy of the run, so it reads it first, unless the step
// before it just did; run.Save then reads it again if a cancel or a message
// changes it before the write.
func (x *execution) save(ctx context.Context, change func(*run.Run) error) (run.Run, error) {
	r, ok := x.take()
	if !ok {
		var err error
		if r, err = x.rn.Runs.Get(ctx, x.tenant, x.id); err != nil {
			return r, err
		}
	}
	if r.Claim != x.claim {
		return r, run.ErrLeaseLost
	}
	// The first skill the run took up rides on whatever this save stores,
	// once: a run that took one up ends with it whichever way it stops. So do
	// the calls the owner didn't approve.
	first := x.tookFirst()
	return run.Save(ctx, x.rn.Runs, r, x.rn.now(), func(n *run.Run) error {
		if err := change(n); err != nil {
			return err
		}
		if n.FirstSkill == "" {
			n.FirstSkill = first
		}
		if x.notAgain != nil {
			n.NotAgain = x.notAgain
		}
		return nil
	})
}

// addedSkills is the agent's Reload: the bodies of the skills the session
// gained since loaded, in the order they were added, as text to follow the
// instructions, each addition after the last. A read that fails leaves the turn as it was: the next
// turn reads again.
func (x *execution) addedSkills(d registry.Definition, loaded []string) func(ctx context.Context) (string, error) {
	have := slices.Clone(loaded)
	return func(ctx context.Context) (string, error) {
		now, err := x.rn.Sessions.Skills(ctx, x.tenant, x.sessionID)
		if err != nil || len(now) <= len(have) {
			return "", err
		}
		var added []string
		for _, s := range now {
			if !slices.Contains(have, s) {
				added = append(added, s)
			}
		}
		if len(added) == 0 {
			return "", nil
		}
		x.tookSkill(added[0])
		return registry.AddedSkillText(ctx, x.rn.Builder.Skills, x.tenant, d, added)
	}
}

// DefaultHeartbeat is how often a going run renews its lease when its
// Runner sets no Heartbeat: well inside run.LeaseSpan.
const DefaultHeartbeat = 30 * time.Second

// heartbeat renews the run's lease every Heartbeat until ctx ends, and
// stops the invocation (lost) when a renewal finds the lease gone. A
// renewal that loses a write to another (run.ErrConflict), or can't read,
// is left for the next beat: the lease still has most of its span.
func (x *execution) heartbeat(ctx context.Context, lost context.CancelFunc, deadline time.Time) {
	every := x.rn.Heartbeat
	if every <= 0 {
		every = DefaultHeartbeat
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if _, err := run.Renew(ctx, x.rn.Runs, x.tenant, x.id, x.claim, deadline, x.rn.now()); errors.Is(err, run.ErrLeaseLost) {
			lost()
			return
		}
	}
}

// checkpoint stores turn as the run's last safe step (Run.Acting), under its
// lease: a run whose invocation crashes carries on from it. Where the run's
// turns ran is stored with it, so the run carried on goes on there
// (sourceOf): a run that crashed on the backup isn't a new run's first
// turn when the sweep carries it on.
func (x *execution) checkpoint(ctx context.Context, turn run.Turn, source, region string) error {
	_, err := x.save(ctx, func(n *run.Run) error {
		n.Acting = &turn
		ranOn(n, source, region)
		return nil
	})
	return err
}

// recorded stores that the answers the run went on with are on its record
// (Turn.Recorded), and with them the calls the owner didn't approve (save).
func (x *execution) recorded(ctx context.Context) error {
	_, err := x.save(ctx, func(n *run.Run) error {
		n.Paused.Recorded = true
		return nil
	})
	return err
}

// ranOn stores where n's turns ran: where the loop says, or where the record
// says already (a run that went on is seeded with it).
func ranOn(n *run.Run, source, region string) {
	n.ModelSource, n.ModelRegion = cmp.Or(source, n.ModelSource), cmp.Or(region, n.ModelRegion)
}

// stop stores where the loop stopped. The recording is paused or ended first:
// if that fails, the run stays RUNNING, and once its lease runs out the sweep
// ends the recording (Ended) and the run with it. A run is never stored as
// ended while what it kept only until its end is still kept.
//
// A run whose calls KIFF holds pauses even if the turn after them failed (the
// agent saying what it waits for, recorded as an Error event): the holds are
// real, and only a paused run can be continued once KIFF resolves them.
func (x *execution) stop(ctx context.Context, rec *session.Recording, keep session.Policy, out agent.Outcome, runErr error) (run.Run, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
	defer cancel()
	// A run asked once more after a silent turn (agent.CloseNudge), and what came of it: words, or nothing again. Codes
	// alone, like "run ended".
	if (out.Nudged > 0 || out.Stepped > 0) && x.rn.Log != nil {
		x.rn.Log.Info("run nudged", "nudged", out.Nudged, "stepped", out.Stepped, "said", out.Text != "", "nothing_said", errors.Is(runErr, agent.ErrNothingSaid))
	}
	now := x.rn.now()
	if out.Stop == agent.Paused && out.Turn != nil {
		if err := rec.Pause(ctx); err != nil {
			return x.current(ctx, fmt.Errorf("runner: pausing the recording: %w", err))
		}
		// Each requirement's hold expiry is KIFF's to report (step 4). Until
		// then it is zero, and the requirement resolves only once answered.
		var before run.Run
		r, err := x.saveStop(ctx, func(n *run.Run) error {
			before = *n
			n.Status, n.Stop, n.Output, n.Error = run.Paused, string(out.Stop), out.Text, ""
			n.Cost, n.Turns, n.Tokens, n.Requirements, n.Paused = out.Cost, out.Turns, out.Tokens, answeredMeanwhile(*n, x.rn.untilNextRun(ctx, *n, out.Requirements, now)), out.Turn
			ranOn(n, out.Source, out.Region)
			n.Retries, n.Retry = 0, time.Time{} // a new pause: the sweep's backoff starts again
			n.Done, n.Sent = run.AddDone(n.Done, out.Done...), n.Sent+out.Sent
			n.Withheld = run.AddDone(n.Withheld, out.Withheld...)
			if out.RequestOutcome != "" {
				n.Outcome = out.RequestOutcome // kept at a pause too, so a run that goes on later still has it
			}
			n.Refused, n.Declined = n.Refused+out.Refused, n.Declined+out.Declined
			if t := out.Count(); t != nil {
				n.Tally = t // counted on from the run's start, so it replaces
			}
			return nil
		})
		if err == nil {
			err = x.count(ctx, r, before, false)
		}
		return r, errors.Join(runErr, err) // a failed turn after the hold is still the caller's to log
	}
	if err := rec.End(ctx); err != nil {
		return x.current(ctx, errors.Join(runErr, fmt.Errorf("runner: ending the recording: %w", err)))
	}
	var before run.Run
	r, err := x.saveStop(ctx, func(n *run.Run) error {
		before = *n
		n.Cost, n.Turns, n.Tokens, n.Requirements, n.Expires = out.Cost, out.Turns, out.Tokens, nil, expires(keep, now)
		ranOn(n, out.Source, out.Region)
		n.Done, n.Sent = run.AddDone(n.Done, out.Done...), n.Sent+out.Sent
		n.Withheld = run.AddDone(n.Withheld, out.Withheld...)
		if out.RequestOutcome != "" {
			n.Outcome = out.RequestOutcome // kept at a pause too, so a run that goes on later still has it
		}
		n.Refused, n.Declined = n.Refused+out.Refused, n.Declined+out.Declined
		if t := out.Count(); t != nil {
			n.Tally = t // counted on from the run's start, so it replaces
		}
		switch {
		case runErr != nil:
			n.Status, n.Stop, n.Error = run.Error, "", failed(runErr, out.Turns)
			if errors.Is(runErr, model.ErrContextOverflow) {
				n.Stop = run.StopContextOverflow // its words stay FailedRun's, as tafs cloud reads them
			}
			// Taken, but no turn read them: given back, for the caller to send on.
			for _, i := range x.unread {
				if i < len(n.Steering) {
					n.Steering[i].Taken = false
				}
			}
		case out.Stop == agent.Cancelled:
			n.Status, n.Stop, n.Output = run.Cancelled, string(out.Stop), out.Text
			switch {
			case x.halted:
				n.Error = FailedHalted
			case x.noAccess:
				n.Error = FailedNoAccess
			case x.lapsed:
				n.Error = FailedNoReply
				if x.lapsedNextRun {
					n.Error = FailedNoReplyNextRun
				}
			}
		default:
			n.Status, n.Stop, n.Output, n.Refusal = run.Completed, string(out.Stop), out.Text, out.Refusal
			if out.Stop == agent.CostCap && x.heldCap {
				n.StopWhy = run.StopShare
				if n.Plan.RunLast {
					n.StopWhy = run.StopAllowance
				}
			}
		}
		return nil
	})
	if err == nil {
		err = x.count(ctx, r, before, r.Status.Final())
	}
	return r, errors.Join(runErr, err)
}

// count adds what the run spent since it was last stored (before) to its
// period, for AI fair use (kiff/tafs#193), and to the day's usage row (Days):
// once per pause or end, so a run continued after a pause is counted for each
// part, never twice. A run with no period isn't counted for fair use. The run
// itself and its credits go to the day's row once, at its end (ended). A
// failed add is logged by the caller; the run is stored either way.
func (x *execution) count(ctx context.Context, r, before run.Run, ended bool) error {
	var errs []error
	if spent := r.Cost - before.Cost; r.Meter != "" && spent > 0 && x.rn.Usage != nil {
		if err := x.rn.Usage.Add(ctx, r.Tenant, r.Meter, spent, x.rn.now().Add(server.UsageKeep)); err != nil {
			errs = append(errs, fmt.Errorf("runner: counting the run's AI use: %w", err))
		}
	}
	if x.rn.Days != nil {
		d := usage.Day{Turns: int64(r.Turns - before.Turns), CostMicroUSD: r.Cost - before.Cost,
			InputTokens: r.Tokens.Input - before.Tokens.Input, OutputTokens: r.Tokens.Output - before.Tokens.Output,
			CacheRead: r.Tokens.CacheRead - before.Tokens.CacheRead, CacheWrite: r.Tokens.CacheWrite - before.Tokens.CacheWrite,
			CacheWrite1h: r.Tokens.CacheWrite1h - before.Tokens.CacheWrite1h}
		if ended {
			d.Runs, d.CreditsList = 1, usage.Credits(r.Cost)
			if usage.Charged(r.Status, r.Trigger) {
				d.CreditsCharged = d.CreditsList
			}
		}
		if d != (usage.Day{}) {
			now := x.rn.now()
			if err := x.rn.Days.AddDay(ctx, dayKey(r, now), d, now.Add(usage.DaysKeep)); err != nil {
				errs = append(errs, fmt.Errorf("runner: counting the run on the day's usage row: %w", err))
			}
		}
	}
	return errors.Join(errs...)
}

// dayKey is the usage row a run's turns are counted on at now: the UTC day,
// where its turns ran ("anthropic" until a turn says otherwise), its agent,
// and its source ("" kept as "none").
func dayKey(r run.Run, now time.Time) usage.DayKey {
	provider, source := r.ModelSource, r.Source
	if provider == "" {
		provider = model.SourceAnthropic
	}
	if source == "" {
		source = "none"
	}
	return usage.DayKey{Day: now.UTC().Format(time.DateOnly), Provider: provider, Agent: r.Agent, Source: source}
}

// notRun stores a run that stopped before its loop began, because of cause. A
// paused one goes back to PAUSED, still waiting for what KIFF holds; a
// pending one is ERROR, saying public. Nothing was recorded either way.
func (x *execution) notRun(ctx context.Context, r run.Run, paused bool, keep session.Policy, public string, cause error) (run.Run, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
	defer cancel()
	if paused {
		next, err := x.saveStop(ctx, func(n *run.Run) error { n.Status = run.Paused; return nil })
		return next, errors.Join(cause, err)
	}
	next, err := x.saveStop(ctx, func(n *run.Run) error {
		n.Status, n.Error, n.Expires = run.Error, public, expires(keep, x.rn.now())
		return nil
	})
	return next, errors.Join(cause, err)
}

// keyRefused says KIFF refused the agent's own key, as its tools connected or
// where its run's start asked (tool.ErrKeyRefused): the key is gone, and continuing again can't mend it.
func keyRefused(err error) bool { return errors.Is(err, tool.ErrKeyRefused) }

// keyGone ends a PAUSED run whose agent's key KIFF refused as it continued
// (keyRefused), as the sweep ends one past run.PausedGiveUp: its recording
// ended, then ERROR, run.CouldNotContinue. Put back to PAUSED instead, the
// sweep would continue it again for a day (about 30 tries, each refused).
func (x *execution) keyGone(ctx context.Context, r run.Run, cause error) (run.Run, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
	defer cancel()
	if err := x.rn.Ended(ctx, r); err != nil {
		return x.notRun(ctx, r, true, nil, "", errors.Join(cause, err))
	}
	now := x.rn.now()
	next, err := x.saveStop(ctx, func(n *run.Run) error {
		n.Status, n.Error, n.Expires = run.Error, run.CouldNotContinue, x.rn.Expires(ctx, r, now)
		return nil
	})
	return next, errors.Join(cause, err)
}

// repause puts a resumed run back to PAUSED: its recording holds it again, and
// it waits as before.
func (x *execution) repause(ctx context.Context, rec *session.Recording, r run.Run, cause error) (run.Run, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
	defer cancel()
	if err := rec.Pause(ctx); err != nil {
		return x.current(ctx, errors.Join(cause, err))
	}
	return x.notRun(ctx, r, true, nil, "", cause)
}

// current is the run as stored, with err.
func (x *execution) current(ctx context.Context, err error) (run.Run, error) {
	r, gerr := x.rn.Runs.Get(ctx, x.tenant, x.id)
	return r, errors.Join(err, gerr)
}

// fast says whether a run's turns go at the fast speed: its agent is set to,
// someone waits on it (an owner's message, a trial, an eval; never a
// schedule or an event), and its conversation began fast and stayed so. The
// provider's cache is per speed, so a conversation never changes speed.
func fast(d registry.Definition, trigger run.Trigger, events []session.Event) bool {
	if d.Speed != registry.SpeedFast {
		return false
	}
	switch trigger {
	case run.ByOwner, run.ByTrial, run.ByEval:
	default:
		return false
	}
	speed := session.SpeedOf(events)
	return speed == "" || speed == session.SpeedFast
}

// sourceOf is where the run's earlier turns ran, so a run under way never
// moves (model.Sourced): its record's, stored at its first pause or its
// first turn that acted (checkpoint), or the Claude API for a run with turns
// from before runs kept it, paused or carried on from a crash (a paused turn
// with a reply). A run the sweep restarts from its start (an empty paused
// turn) sends none of its earlier turns: its next is a new run's first.
func sourceOf(r run.Run) string {
	if r.ModelSource == "" && (r.Turns > 0 || r.Paused != nil && len(r.Paused.Reply.Blocks) > 0) {
		return model.SourceAnthropic
	}
	return r.ModelSource
}

// saidOf is the person's own words in r that its model has read, as tafs cloud's masker left them: its
// input's, and those of the messages it has taken while it went. Only a member's run has any, and only
// a member's message to it adds any (run.SteerSaid keeps no other): a door's, a schedule's, a manager's or
// another agent's run has none, whatever was sent with it.
func saidOf(r run.Run) []string {
	if r.Requester.Kind != run.ByMember {
		return nil
	}
	var out []string
	if r.Said != "" {
		out = append(out, r.Said)
	}
	for _, m := range r.Steering {
		if w := steeredSaid(r, m); m.Taken && w != "" {
			out = append(out, w)
		}
	}
	return out
}

// ownSaid are the words d's person wrote at its set-up (registry.Definition.OwnWords), on a run of theirs: one that
// same person asked for (OwnWordsBy), or one nobody asked for (its schedule, its first run). Never on another member's run of a
// shared taf, nor on a door's, a manager's or another agent's,
// whose words are never the person's either (saidOf).
func ownSaid(r run.Run, d registry.Definition) []string {
	switch {
	case r.Requester.Kind == "":
	case r.Requester.Kind == run.ByMember && r.Requester.ID != "" && r.Requester.ID == d.OwnWordsBy:
	default:
		return nil
	}
	return d.TheirWords()
}

// steeredSaid is m's words as masked, when m is a member's message to a member's run, and "" otherwise.
func steeredSaid(r run.Run, m run.Steering) string {
	if r.Requester.Kind != run.ByMember || m.Requester.Kind != run.ByMember {
		return ""
	}
	return m.Said
}

// untilNextRun gives a scheduled run's open questions the wait the job says:
// until the schedule that started it fires next (NextFiring), marked
// UntilNextRun. A run started any other way, a schedule whose next firing
// isn't known or isn't later than now, or no NextFiring: as they are
// (run.ReplyWait). Cards and held calls are never changed.
func (rn *Runner) untilNextRun(ctx context.Context, r run.Run, reqs []run.Requirement, now time.Time) []run.Requirement {
	if rn.NextFiring == nil || r.Trigger != run.BySchedule || r.Source == "" {
		return reqs
	}
	if !slices.ContainsFunc(reqs, func(q run.Requirement) bool { return q.Reply && q.Card() && q.Answered.IsZero() }) {
		return reqs
	}
	next := rn.NextFiring(ctx, r.Tenant, r.Agent, r.Source, now)
	if next.IsZero() || !next.After(now) {
		return reqs
	}
	out := slices.Clone(reqs)
	for i := range out {
		if out[i].Reply && out[i].Card() && out[i].Answered.IsZero() {
			out[i].Expires, out[i].UntilNextRun = next.UTC(), true
		}
	}
	return out
}

// filesExpire is when a file kept with a chat's message goes: with its keep rule's retention, or, zero, with its session.
func filesExpire(now time.Time, keep session.Policy) time.Time {
	if rule := keep.Rule(session.OwnerMessage); rule.Keep == session.Kept && rule.Retention > 0 {
		return now.Add(rule.Retention)
	}
	return time.Time{}
}
