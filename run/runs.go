package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/model"
)

// LeaseGrace is how long past its invocation's own deadline a claim lasts. A
// healthy run can't outlive its invocation, so it needs no heartbeat: once the
// lease has run out, the run's invocation is gone.
const LeaseGrace = time.Minute

// LeaseSpan is how long a RUNNING run's lease reaches ahead of its last
// renewal: the invocation renews it on a heartbeat while it goes, so a
// dead one is seen by the sweep within LeaseSpan, not at its deadline.
const LeaseSpan = 2 * time.Minute

// LeaseUntil is when a lease renewed at now runs out: LeaseSpan ahead, and
// never past the invocation's deadline plus LeaseGrace.
func LeaseUntil(now, deadline time.Time) time.Time {
	until := now.Add(LeaseSpan)
	if end := deadline.Add(LeaseGrace); end.Before(until) {
		until = end
	}
	return until.UTC()
}

// PendingTimeout is how long a PENDING run may wait for an invocation to claim
// it; past it, the sweep marks it ERROR. It stays well inside
// session.MaxStartDelay, so a run that is claimed can always start recording.
const PendingTimeout = 5 * time.Minute

// ResolvedGrace is how long after its last requirement resolved a PAUSED run
// is due: time for KIFF to record a hold's expiry, so collecting finds it
// final, and for an alert's own continue to claim the run first.
const ResolvedGrace = time.Minute

// MaxRetryWait is the longest the sweep waits between continues of a
// resolved PAUSED run that stays paused.
const MaxRetryWait = time.Hour

// AskAfter is how long after a run paused on a held call the sweep first asks
// KIFF for its answer: an alert has come long before, and a run whose alert
// came is never asked for.
const AskAfter = 5 * time.Minute

// AskFailures is how many asks of one sweep KIFF may leave without an answer:
// past it the rest wait for the next look, so a sweep never spends its time on
// a KIFF that's down.
const AskFailures = 3

// PausedGiveUp is how long the sweep keeps continuing a resolved PAUSED run
// that stays paused (its agent is gone, or KIFF keeps saying "not final")
// before it marks the run ERROR.
const PausedGiveUp = 24 * time.Hour

// ErrNotFound means no such run for this tenant; ErrExists, that Create found
// one; ErrConflict, that the run changed since it was read (read it again);
// ErrTransition, that its status can't move as asked; ErrLeaseLost, that the
// invocation's lease ran out, so it may write nothing more; ErrNotReady, that a
// paused run still waits for a requirement; ErrCancelled, that a pending run
// was asked to stop, so it never starts (it is also ErrTransition).
var (
	ErrNotFound   = logsafe.Register(errors.New("run: not found"), "run.not_found")
	ErrExists     = errors.New("run: already exists")
	ErrChatRun    = errors.New("run: another message of the chat started its run")
	ErrConflict   = logsafe.Register(errors.New("run: changed meanwhile"), "run.conflict")
	ErrTransition = logsafe.Register(errors.New("run: status can't move so"), "run.transition")
	ErrLeaseLost  = errors.New("run: lease ran out")
	ErrNotReady   = errors.New("run: a requirement is still unresolved")
	ErrFixed      = errors.New("run: what it is can't change")
	ErrCancelled  = errors.New("run: asked to stop")
	// ErrFull means a run holds as many messages as it takes while it goes
	// (MaxSteering, or MaxSteeringBytes of text).
	ErrFull = errors.New("run: no room for another message")
	// ErrDedupConflict means a message's key (dedup_key) was already given to
	// another text on this run: a client's mistake, never a second message.
	ErrDedupConflict = errors.New("run: that key already names another message")
)

// MaxSteering and MaxSteeringBytes bound what one run takes while it goes:
// the messages, and their text together. Past either, the owner waits for
// the run to end, or stops it. The bytes keep a run well inside a store's
// item (DynamoDB's is 400 KB), with its input, output and requirements.
const (
	MaxSteering      = 20
	MaxSteeringBytes = 64_000
)

// Same reports whether two versions of a run are the same run: the same
// tenant, ID, agent, session, trigger, source, creation time and where it is
// announced. None of those ever changes; stores list runs by most of them.
func Same(a, b Run) bool {
	return a.Tenant == b.Tenant && a.ID == b.ID && a.Agent == b.Agent && a.Session == b.Session &&
		a.Trigger == b.Trigger && a.Source == b.Source && a.Created.Equal(b.Created) && a.Notify == b.Notify &&
		slices.Equal(a.Outcomes, b.Outcomes) // what a run may answer is its caller's, fixed at its start
}

// moves is a run's life: where each status may go. Final statuses go nowhere.
var moves = map[Status][]Status{
	Pending: {Running, Cancelled, Error},
	Running: {Completed, Error, Cancelled, Paused},
	Paused:  {Running, Cancelled},
}

// CanMove reports whether a run may go from one status to another. Staying in
// a status that isn't final is allowed: a running run records its cost, a
// paused one an answer.
func CanMove(from, to Status) bool {
	if from == to {
		return !from.Final()
	}
	for _, s := range moves[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Active reports whether the run holds one of its tenant's places: PENDING
// or RUNNING. A PAUSED run waits on KIFF and holds none.
func (r Run) Active() bool { return r.Status == Pending || r.Status == Running }

// AtWork is whether the run is active and somebody is still on it as of now: queued, waiting for a claim in its time, or
// claimed with its lease standing. One whose claimant died isn't, from the moment its lease ran out.
func (r Run) AtWork(now time.Time) bool {
	return r.Active() && (r.After != "" || now.Before(r.statusDue()))
}

// Due is when the sweep must look at the run, or zero: a RUNNING run when its
// lease runs out, a PENDING one when its wait for a claim does, and a PAUSED
// one ResolvedGrace after its last requirement is answered or expires, or at
// its Retry if the sweep has continued it already. A
// paused run with an unanswered requirement that never expires is never due:
// only an answer resolves it, one the sweep asks KIFF for among them (Ask, a
// queue of its own: DueAsk). A run that owes a note (NoteRetry) or its
// usage report (UsageRetry) is due when it's to be sent again, if that's
// sooner.
func (r Run) Due() time.Time {
	at := r.statusDue()
	// A note Notify didn't take, or a usage report KIFF didn't, is sent
	// again at its time, in any status.
	for _, again := range []time.Time{r.NoteRetry, r.UsageRetry} {
		if !again.IsZero() && (at.IsZero() || again.Before(at)) {
			at = again
		}
	}
	return at
}

// statusDue is Due by the run's status alone.
func (r Run) statusDue() time.Time {
	switch r.Status {
	case Running:
		return r.Lease
	case Pending:
		// Queued behind another run, or let go from the queue: its own time.
		if !r.Wait.IsZero() {
			return r.Wait
		}
		return r.Created.Add(PendingTimeout)
	case Paused:
		at := r.resolved()
		// A message woke it while its cards stood: it goes on for that, if what took it there didn't.
		if w := r.woke(); !w.IsZero() && (at.IsZero() || w.Before(at)) {
			at = w
		}
		if at.IsZero() {
			return time.Time{}
		}
		if due := at.Add(ResolvedGrace); !r.Retry.After(due) {
			return due
		}
		return r.Retry
	}
	return time.Time{}
}

// waitsOnKIFF reports whether r is paused on a held call that KIFF can be asked about.
func (r Run) waitsOnKIFF(now time.Time) bool {
	return r.Status == Paused && slices.ContainsFunc(r.Requirements, func(q Requirement) bool { return q.AsksKIFF(now) })
}

// holdsEnd is when the last held call that r waits on KIFF for runs out, or a
// day from now for one whose end nobody recorded.
func (r Run) holdsEnd(now time.Time) time.Time {
	var end time.Time
	for _, q := range r.Requirements {
		if !q.AsksKIFF(now) {
			continue
		}
		at := q.Expires
		if at.IsZero() {
			at = now.Add(PausedGiveUp)
		}
		if at.After(end) {
			end = at
		}
	}
	return end.UTC()
}

// askWait is how long after its nth ask the sweep asks KIFF about a run
// again: 5 minutes, 10, 20, 40, and then once an hour.
func askWait(n int) time.Duration {
	if n > 10 {
		return MaxRetryWait
	}
	return min(AskAfter<<n, MaxRetryWait)
}

// resolved is when the last of the run's requirements was answered or
// expires, or zero: no requirements, or one with neither.
// woke is when the first message that woke r, and that it hasn't taken yet, came (Steering.Woke); zero for none.
func (r Run) woke() time.Time {
	for _, s := range r.Steering {
		if s.Woke && !s.Taken {
			return s.At
		}
	}
	return time.Time{}
}

func (r Run) resolved() time.Time {
	if len(r.Requirements) == 0 && r.Resumes > 0 {
		return r.Updated // a crashed run whose acting turn had all its results
	}
	var last time.Time
	for _, q := range r.Requirements {
		at := q.Answered
		if at.IsZero() {
			at = q.Expires
		}
		if at.IsZero() {
			return time.Time{}
		}
		if at.After(last) {
			last = at
		}
	}
	return last
}

// retryWait is how long the sweep waits after its nth continue of a run.
func retryWait(n int) time.Duration {
	if n > 10 {
		return MaxRetryWait
	}
	return min(ResolvedGrace<<n, MaxRetryWait)
}

// Mark is a place in a list of runs, newest first: just past the run made at
// Created with this ID. It's the place and not the run, so a list goes on from
// it when that run has since gone on, or was deleted. The zero Mark is the
// list's beginning.
type Mark struct {
	Created time.Time
	ID      string
}

// MarkOf is the place just past r.
func MarkOf(r Run) Mark { return Mark{Created: r.Created, ID: r.ID} }

// String is m as a list's reader hands it back (ParseMark), "" for the zero Mark.
func (m Mark) String() string {
	if m.ID == "" {
		return ""
	}
	return strconv.FormatInt(m.Created.UnixNano(), 10) + "." + m.ID
}

// ParseMark reads a Mark as String wrote it, and says whether it is one.
func ParseMark(s string) (Mark, bool) {
	if s == "" {
		return Mark{}, true
	}
	at, id, _ := strings.Cut(s, ".")
	n, err := strconv.ParseInt(at, 10, 64)
	if err != nil || n < 0 || id == "" {
		return Mark{}, false
	}
	return Mark{Created: time.Unix(0, n).UTC(), ID: id}, true
}

// Runs keeps runs. Every call names the tenant, so one tenant never reaches
// another's runs, except Due, which the sweep uses across tenants.
//
// A Runs doesn't decide how a run moves; this package does, and stores every
// change as a compare-and-set through Put. What has expired (an ended run past
// its Expires) is gone as far as callers can tell, by the store's own clock.
type Runs interface {
	// Create stores a new run (ErrExists if its ID is taken).
	Create(ctx context.Context, r Run) error
	// CreateInChat is Create for a person's own message, in one write with their chat's run: r becomes it only while it is
	// still was ("" for none), as ChatRun answered, and nothing is stored otherwise (ErrChatRun). So of two messages at
	// once, one starts a run and the other is told.
	CreateInChat(ctx context.Context, r Run, was string) error
	// ChatRun is the run CreateInChat last stored in the session, "" when none is known. It says nothing of whether that
	// run is at work: its own record does (AtWork), so one that died holds nobody, and there is no lock to free.
	ChatRun(ctx context.Context, tenant, session string) (string, error)
	// Get returns a run.
	Get(ctx context.Context, tenant, id string) (Run, error)
	// Put replaces prev, as read, with next, if the stored run is still at
	// prev.Version (ErrConflict otherwise). next.Version is prev.Version+1,
	// and next is the Same run as prev (ErrFixed otherwise).
	Put(ctx context.Context, prev, next Run) error
	// List returns an agent's runs, newest first, at most limit (0 or
	// less: all of them), without their paused turn (Get has it).
	List(ctx context.Context, tenant, agent string, limit int) ([]Run, error)
	// ListSource returns the runs one source started, by trigger and
	// source (the runs a schedule started: BySchedule and its ID), newest
	// first, at most limit, without their paused turn. An empty source lists
	// nothing.
	ListSource(ctx context.Context, tenant string, trigger Trigger, source string, limit int) ([]Run, error)
	// ListAll returns runs across tenants, newest first, at most limit,
	// without their paused turn. It is for operators' read-only routes only:
	// every other read names its tenant.
	ListAll(ctx context.Context, limit int) ([]Run, error)
	// ListPaused is ListAll for PAUSED runs only.
	ListPaused(ctx context.Context, limit int) ([]Run, error)
	// ListTenantPaused returns the tenant's PAUSED runs past after (the zero
	// Mark: from the newest), newest first, at most limit, without their
	// paused turn: a whole account's in one list, whatever its agents'
	// histories. Fewer than limit come back only at the list's end.
	ListTenantPaused(ctx context.Context, tenant string, after Mark, limit int) ([]Run, error)
	// Due returns RUNNING and PENDING runs whose Due is before now, across
	// tenants, the oldest due first, at most limit, without their paused turn.
	Due(ctx context.Context, now time.Time, limit int) ([]Run, error)
	// DuePaused is Due for PAUSED runs.
	DuePaused(ctx context.Context, now time.Time, limit int) ([]Run, error)
	// DueAsk returns PAUSED runs whose Ask is before now, soonest first, at
	// most limit, across tenants: the sweep asks KIFF for their answers.
	DueAsk(ctx context.Context, now time.Time, limit int) ([]Run, error)
	// CountActive returns how many of the tenant's runs are Active: what
	// the server's per-tenant cap counts.
	CountActive(ctx context.Context, tenant string) (int, error)
	// Delete removes a run; DeleteAgent, all of an agent's runs.
	Delete(ctx context.Context, tenant, id string) error
	DeleteAgent(ctx context.Context, tenant, agent string) error
	// ByHold returns the tenant's run that paused on the call KIFF holds as
	// exception (a requirement's Exception), for as long as the run exists:
	// after it ended too, when its requirements are gone. ErrNotFound when
	// no run has held it (or not yet: its pause isn't stored).
	ByHold(ctx context.Context, tenant, exception string) (Run, error)
}

// New is a PENDING run, ready to Create.
func New(tenant, agent, session string, trigger Trigger, input string, now time.Time) Run {
	now = now.UTC()
	return Run{ID: NewID(), Tenant: tenant, Agent: agent, Session: session, Trigger: trigger, Status: Pending,
		Input: input, Created: now, Updated: now, Version: 1}
}

// Change applies change to r, as read, and stores the result with a
// compare-and-set. The status may move only as CanMove allows. Leaving
// RUNNING ends the claim, and a final status drops the paused turn: it holds
// what tools returned, and exists only to continue the run. It returns the run
// as stored.
func Change(ctx context.Context, runs Runs, r Run, now time.Time, change func(*Run) error) (Run, error) {
	next := r.clone() // the change can't reach r, so Put sees both as they are
	if err := change(&next); err != nil {
		return r, err
	}
	if !Same(r, next) {
		return r, ErrFixed
	}
	if !CanMove(r.Status, next.Status) {
		return r, fmt.Errorf("%w: %s to %s", ErrTransition, r.Status, next.Status)
	}
	if next.Status != Running {
		next.Claim, next.Lease, next.Acting = "", time.Time{}, nil
	}
	if next.Status != r.Status {
		// A note kept for the status it leaves is stale: the new one is noted on its own.
		next.NoteTries, next.NoteRetry = 0, time.Time{}
	}
	if next.Status.Final() {
		// A final run moves no more, so this is the change that ended it. What the person had open
		// (Aside), their words as masked (Said), and their address (DeliverTo) are kept no longer than the run.
		next.Paused, next.Ended, next.Aside, next.AsideTools, next.Said, next.DeliverTo = nil, now.UTC(), "", nil, "", nil
	}
	switch {
	case !next.waitsOnKIFF(now):
		next.Ask, next.Asks = time.Time{}, 0
	case next.Ask.IsZero():
		next.Ask, next.Asks = now.UTC().Add(AskAfter), 0
	}
	next.Holds = HoldsOf(r, next)
	next.ID, next.Tenant, next.Agent, next.Session, next.Created = r.ID, r.Tenant, r.Agent, r.Session, r.Created
	next.Updated, next.Version = now.UTC(), r.Version+1
	if err := runs.Put(ctx, r, next); err != nil {
		return r, err
	}
	return next, nil
}

// HoldsOf is every hold the runs have named: their Holds and their
// requirements' exceptions, in order, once each.
func HoldsOf(runs ...Run) []string {
	var out []string
	add := func(ex string) {
		if ex != "" && !slices.Contains(out, ex) {
			out = append(out, ex)
		}
	}
	for _, r := range runs {
		for _, ex := range r.Holds {
			add(ex)
		}
		for _, q := range r.Requirements {
			add(q.Exception)
		}
	}
	return out
}

// clone is r with its own copy of everything a change could edit in place:
// every slice it holds, with their inputs and results, and the paused turn.
// TestCloneSharesNothingAChangeCouldEdit checks it field by field.
func (r Run) clone() Run {
	c := r
	c.Attachments = slices.Clone(r.Attachments)
	c.Outcomes = slices.Clone(r.Outcomes)
	c.AsideTools = slices.Clone(r.AsideTools)
	if r.DeliverTo != nil {
		a := *r.DeliverTo
		c.DeliverTo = &a
	}
	c.Holds = slices.Clone(r.Holds)
	c.NotAgain = nil
	for _, k := range r.NotAgain {
		k.Input = bytes.Clone(k.Input)
		c.NotAgain = append(c.NotAgain, k)
	}
	c.Done = nil
	for _, d := range r.Done {
		d.Input = bytes.Clone(d.Input)
		c.Done = append(c.Done, d)
	}
	c.Withheld = nil
	for _, d := range r.Withheld {
		d.Input = bytes.Clone(d.Input)
		c.Withheld = append(c.Withheld, d)
	}
	c.Steering = slices.Clone(r.Steering)
	c.Tally = maps.Clone(r.Tally)
	c.Requirements = nil
	for _, q := range r.Requirements {
		q.Input, q.Result = bytes.Clone(q.Input), bytes.Clone(q.Result)
		if q.Wait != nil {
			w := *q.Wait
			q.Wait = &w
		}
		c.Requirements = append(c.Requirements, q)
	}
	// Every part of a turn, Before and Preface included: a copy without them
	// would give the continued run no memory of its earlier turns (the R-3005
	// test), or a first message other than the one its run sent.
	c.Paused, c.Acting = r.Paused.clone(), r.Acting.clone()
	return c
}

// clone is a deep copy of t, or nil.
func (t *Turn) clone() *Turn {
	if t == nil {
		return nil
	}
	// Its count too: a copy without it started a continued run's count from
	// nothing, so after a pause the model read only what came after it.
	c := Turn{Reply: model.Message{Role: t.Reply.Role, Blocks: cloneBlocks(t.Reply.Blocks)}, Results: cloneBlocks(t.Results), Preface: cloneBlocks(t.Preface), Tally: maps.Clone(t.Tally), Kept: cloneBlocks(t.Kept), Recorded: t.Recorded,
		Read: cloneBlocks(t.Read), ReadMore: t.ReadMore}
	for id, in := range t.Inputs {
		if c.Inputs == nil {
			c.Inputs = make(map[string]json.RawMessage, len(t.Inputs))
		}
		c.Inputs[id] = slices.Clone(in)
	}
	for _, m := range t.Before {
		c.Before = append(c.Before, model.Message{Role: m.Role, Blocks: cloneBlocks(m.Blocks)})
	}
	return &c
}

func cloneBlocks(blocks []model.Block) []model.Block {
	if blocks == nil {
		return nil
	}
	out := make([]model.Block, len(blocks))
	for i, b := range blocks {
		b.Input, b.Bytes = bytes.Clone(b.Input), bytes.Clone(b.Bytes)
		if b.Images != nil {
			images := make([]model.Image, len(b.Images))
			for j, img := range b.Images {
				images[j] = model.Image{MediaType: img.MediaType, Bytes: bytes.Clone(img.Bytes)}
			}
			b.Images = images
		}
		b.Files = slices.Clone(b.Files)
		for j := range b.Files {
			b.Files[j].Bytes = bytes.Clone(b.Files[j].Bytes)
		}
		out[i] = b
	}
	return out
}

// Claim takes a run for the invocation named claim, whose own deadline is
// deadline: a PENDING run, or a PAUSED one whose requirements KIFF has all
// resolved. The run is RUNNING under a lease that ends LeaseGrace past the
// deadline. Of two invocations claiming one run, one wins; the other gets
// ErrConflict, or ErrTransition once the run has moved on.
//
// A claim whose write loses to another write reads the run again and tries
// once more (ClaimTries in all): the write that won may be no claim at all,
// such as an answer recorded on the run in the same instant, and then nobody
// else would run it until the sweep. A claim that did win is seen on that read
// (RUNNING: ErrTransition), so trying again never takes a run another
// invocation holds.
func Claim(ctx context.Context, runs Runs, tenant, id, claim string, deadline, now time.Time) (Run, error) {
	for try := 1; ; try++ {
		r, err := claimOnce(ctx, runs, tenant, id, claim, deadline, now)
		if errors.Is(err, ErrConflict) && try < ClaimTries {
			continue
		}
		return r, err
	}
}

// ClaimTries bounds how many times Claim reads and writes a run that keeps
// changing under it.
const ClaimTries = 3

func claimOnce(ctx context.Context, runs Runs, tenant, id, claim string, deadline, now time.Time) (Run, error) {
	r, err := runs.Get(ctx, tenant, id)
	if err != nil {
		return Run{}, err
	}
	if r.Status == Paused && !r.Woken(now) {
		for _, q := range r.Requirements {
			if !q.Resolved(now) {
				return r, ErrNotReady
			}
		}
	}
	if r.Status != Pending && r.Status != Paused {
		return r, fmt.Errorf("%w: claiming a %s run", ErrTransition, r.Status)
	}
	// A pending run asked to stop never starts. A paused one still goes on
	// once KIFF has resolved it: its held calls' outcomes are recorded (a call
	// KIFF forwards always has a record here), and it stops at its first
	// checkpoint. Otherwise a run cancelled while KIFF came to hold one of its
	// calls could never move again.
	if r.Cancel && r.Status == Pending {
		return r, fmt.Errorf("%w: %w", ErrTransition, ErrCancelled)
	}
	return Change(ctx, runs, r, now, func(n *Run) error {
		n.Status, n.Claim, n.Lease = Running, claim, LeaseUntil(now, deadline)
		return nil
	})
}

// SaveTries bounds how many times Save writes a run that keeps changing
// under it while its claim still holds.
const SaveTries = 5

// Renew moves the lease of the run claim holds LeaseSpan ahead of now (never
// past its deadline plus LeaseGrace): the invocation's heartbeat. A run that
// isn't RUNNING under claim, or whose lease already ran out, is ErrLeaseLost:
// the invocation stops, since the sweep may have carried the run on. A write
// that loses to another (ErrConflict) is left for the next beat.
func Renew(ctx context.Context, runs Runs, tenant, id, claim string, deadline, now time.Time) (Run, error) {
	r, err := runs.Get(ctx, tenant, id)
	if err != nil {
		return r, err
	}
	if r.Status != Running || r.Claim != claim || !now.Before(r.Lease) {
		return r, ErrLeaseLost
	}
	return Change(ctx, runs, r, now, func(n *Run) error { n.Lease = LeaseUntil(now, deadline); return nil })
}

// Save is Change for the invocation that claimed r: it writes only while it
// holds the lease. A change it makes after its lease ran out, or after the run
// moved on without it, writes nothing (ErrLeaseLost).
//
// A run that changed since r was read but is still this invocation's is read
// again and change applied to it as stored, so change may run more than once,
// each time on the run as stored. Today the only writer that changes a RUNNING
// run under its claimant is a cancel or a message the owner wrote (Steer);
// answers are recorded on PAUSED runs, which hold no claim. The run Save returns shows what changed meanwhile: a
// claimant that finds Cancel set ends the run CANCELLED at its next
// checkpoint. A pause onto a run asked to stop is stored, Cancel set: KIFF
// holds a call, so the run waits for it, is claimed again once KIFF has
// resolved it (see Claim), records the call's outcome, and ends CANCELLED.
// A run that still changes after SaveTries writes is ErrConflict.
func Save(ctx context.Context, runs Runs, r Run, now time.Time, change func(*Run) error) (Run, error) {
	for try := 1; ; try++ {
		if r.Status != Running || r.Claim == "" || !now.Before(r.Lease) {
			return r, ErrLeaseLost
		}
		next, err := Change(ctx, runs, r, now, change)
		if !errors.Is(err, ErrConflict) || try == SaveTries {
			return next, err
		}
		stored, gerr := runs.Get(ctx, r.Tenant, r.ID)
		switch {
		case errors.Is(gerr, ErrNotFound):
			return r, fmt.Errorf("%w: the run is gone", ErrLeaseLost)
		case gerr != nil:
			return r, gerr
		case stored.Claim != r.Claim:
			return r, fmt.Errorf("%w: %w", ErrLeaseLost, err)
		}
		r = stored
	}
}

// SteeredWith is the message the run already holds under the client's key,
// if any.
func (r Run) SteeredWith(key string) (Steering, bool) {
	if key == "" {
		return Steering{}, false
	}
	for _, m := range r.Steering {
		if m.Key == key {
			return m, true
		}
	}
	return Steering{}, false
}

// SteerSaid gives a run that hasn't ended, and wasn't asked to stop, a
// message written while it goes, by q. The run takes it at its next
// checkpoint, before a model turn: a running run as it goes, a pending one
// when it starts, a paused one when it continues. A run that ended, or was
// asked to stop, is ErrTransition: the caller sends the text as a new run, as
// for any message. It returns the run as stored.
//
// key is the client's id for the message (its dedup_key; empty: none). The
// same key sent again with the same text is the message the run already
// holds: nothing is added, and repeat is true. The same key with another
// text is ErrDedupConflict. A key is the run's: another run never sees it.
//
// said is the message's words as tafs cloud's masker leaves them
// (Steering.Said): kept only when both the run's requester and the message's
// are members, and dropped on any other.
func SteerSaid(ctx context.Context, runs Runs, tenant, id, text, said, key string, q Requester, now time.Time) (next Run, repeat bool, err error) {
	for try := 1; ; try++ {
		r, err := runs.Get(ctx, tenant, id)
		if err != nil {
			return r, false, err
		}
		if m, ok := r.SteeredWith(key); ok {
			if m.Text != text || m.Requester != q {
				return r, false, ErrDedupConflict
			}
			return r, true, nil
		}
		next, err := Change(ctx, runs, r, now, func(n *Run) error {
			if n.Status.Final() || n.Cancel {
				return fmt.Errorf("%w: the run has ended, or was asked to stop", ErrTransition)
			}
			kept := ""
			if q.Kind == ByMember && n.Requester.Kind == ByMember {
				kept = said
			}
			if len(n.Steering) >= MaxSteering || steeringBytes(n.Steering)+len(text)+len(kept) > MaxSteeringBytes {
				return ErrFull
			}
			n.Steering = append(n.Steering, Steering{Text: text, Said: kept, At: now.UTC(), Requester: q, Key: key})
			return nil
		})
		if errors.Is(err, ErrConflict) && try < SaveTries {
			continue
		}
		return next, false, err
	}
}

// Stand keeps text, its person's message, on r, a run paused only on cards
// they answer that aren't a taf's question (Requirement.Reply), and has the
// run go on for it while those cards stand (Requirement.Standing): the run
// may be claimed for one turn on it (Woken), and each card keeps its id, its
// call and its wait, answerable as before. The message is the run's to take
// (Steering.Woke), never a card's answer. key is the client's id for it: the
// same key again is that message, kept once (repeat). A run that doesn't
// wait that way is ErrNotOpen, and its message starts a run of its own.
func Stand(ctx context.Context, runs Runs, tenant, id, text, key string, q Requester, now time.Time) (next Run, repeat bool, err error) {
	for try := 1; ; try++ {
		r, err := runs.Get(ctx, tenant, id)
		if err != nil {
			return r, false, err
		}
		if m, ok := r.SteeredWith(key); ok {
			if m.Text != text || m.Requester != q {
				return r, false, ErrDedupConflict
			}
			return r, true, nil
		}
		if !onCards(r, now) {
			return r, false, ErrNotOpen
		}
		next, err := Change(ctx, runs, r, now, func(n *Run) error {
			if !onCards(*n, now) {
				return ErrNotOpen
			}
			if len(n.Steering) >= MaxSteering || steeringBytes(n.Steering)+len(text) > MaxSteeringBytes {
				return ErrFull
			}
			for i, c := range n.Requirements {
				if !c.Resolved(now) && c.Standing.IsZero() {
					n.Requirements[i].Standing = now.UTC()
				}
			}
			n.Steering = append(n.Steering, Steering{Text: text, At: now.UTC(), Requester: q, Key: key, Woke: true})
			return nil
		})
		if errors.Is(err, ErrConflict) && try < SaveTries {
			continue
		}
		return next, false, err
	}
}

// onCards reports whether r is paused, not asked to stop, and waits only on
// cards its person answers that aren't a taf's question: at least one.
func onCards(r Run, now time.Time) bool {
	if r.Status != Paused || r.Cancel {
		return false
	}
	waits := false
	for _, q := range r.Requirements {
		if q.Resolved(now) {
			continue
		}
		if !q.Card() || q.Reply {
			return false
		}
		waits = true
	}
	return waits
}

// MaxDoneBytes bounds the inputs a run keeps with what it did (Done), all
// together, as MaxSteeringBytes bounds its messages: inside a store's item
// with the rest of the run. Past it, a call is still listed, without its
// input, so the list of what went through stays whole.
const MaxDoneBytes = 64_000

// AddDone is have with more after it, each keeping its input while the
// inputs together stay within MaxDoneBytes; past that, without it.
func AddDone(have []Done, more ...Done) []Done {
	n := 0
	for _, d := range have {
		n += len(d.Input)
	}
	for _, d := range more {
		if n+len(d.Input) > MaxDoneBytes {
			d.Input = nil
		}
		n += len(d.Input)
		have = append(have, d)
	}
	return have
}

func steeringBytes(s []Steering) int {
	n := 0
	for _, m := range s {
		n += len(m.Text) + len(m.Said)
	}
	return n
}

// Sweeper marks ended the runs nobody is left to end: a RUNNING run whose
// lease ran out (its invocation crashed or timed out, and can't write ERROR
// itself), and a PENDING run no invocation claimed within PendingTimeout. It
// continues a PAUSED run whose requirements have all resolved, in case no
// alert did (a hold that expired, or an alert's continue that failed), and
// marks one that is still paused PausedGiveUp later.
type Sweeper struct {
	Runs Runs
	// Ended ends what else a RUNNING or PAUSED run left open (its recording),
	// before the run is marked: if it fails, the run stays due, and the next
	// sweep tries again. It must accept a run whose recording has ended
	// already. A PENDING run has begun no recording, so it isn't called for one.
	Ended func(ctx context.Context, r Run) error
	// Continue executes a resolved PAUSED run, in the background: it claims
	// the run, collects its held calls' outcomes and carries on. Nil: paused
	// runs are left to their alerts until PausedGiveUp. A run that stays
	// paused is continued again, after a wait that doubles (Retry).
	Continue func(ctx context.Context, tenant, id string) error
	// Answers reads from KIFF, with the run's agent's own key, what it has
	// answered on each hold the run waits for, by exception: a hold still
	// waiting is left out. The sweep asks it for a run no alert has answered
	// (Run.Ask). Nil: only an alert, or a continue, brings an answer.
	Answers func(ctx context.Context, r Run) (map[string]string, error)
	// Expires is when a run the sweep ends may go, from its agent's keep
	// rules (nil, or zero: kept until deleted).
	Expires func(r Run) time.Time
	// Hold holds the recording of a RUNNING run whose invocation stopped
	// while it acted (its lease ran out with an Acting turn), so a continue
	// can resume it. With Hold and Continue both set, such a run is carried
	// on from its acting turn, up to MaxResumes times, instead of marked
	// ERROR. It must accept a recording held already.
	Hold func(ctx context.Context, r Run) error
	// Note sends a run's note again (Notifying.Again): one Notify didn't take
	// is kept and sent on NoteWaits, then given up. Nil: notes aren't kept.
	Note func(ctx context.Context, r Run) error
	// Usage sends a run's usage report again (Reporting.Again): one KIFF
	// didn't take is kept and sent on UsageWaits, then given up. Nil:
	// reports aren't kept.
	Usage func(ctx context.Context, r Run) error
	// Log gets one Warn line, "run swept", for each run the sweep ends ERROR,
	// with its reason's code (SweptReason) and its trigger: nothing else ends
	// those runs, so this line is how a stuck run is seen and alarmed on. One
	// Info line, "run restarted", is for each it carries on (resume), with
	// the step it goes on from ("acting", "pause" or "start"), which restart
	// it is and its trigger. No tenant, taf or input goes in either. Nil:
	// nothing is logged.
	Log *slog.Logger
}

// LeaseRanOut and NeverClaimed are the reasons the sweep writes on a RUNNING
// run whose lease ran out and on a PENDING run no invocation claimed. tafs
// cloud words them by their exact text, as runner's Failed* are: change them
// together, never one.
const (
	LeaseRanOut  = "its lease ran out: the invocation crashed or timed out"
	NeverClaimed = "no invocation claimed it in time"
)

// SweptReason is the short code the "run swept" line carries for a run the
// sweep ends with reason why: the four fixed reasons, or "other".
func SweptReason(why string) string {
	switch why {
	case LeaseRanOut:
		return "lease_ran_out"
	case NeverClaimed:
		return "never_claimed"
	case NeedsYou:
		return "needs_you"
	case NeverStarted:
		return "never_started"
	case CouldNotContinue:
		return "could_not_continue"
	}
	return "other"
}

// MaxResumes is how many times the sweep carries a crashed run on from its
// acting turn, after the wait ResumeWaits gives each: a turn that stops its
// invocation every time isn't restarted three times in a few minutes. Past
// it, the run ends ERROR with NeedsYou, for the owner to look at.
const MaxResumes = 3

// ResumeWaits is how long the sweep waits before each restart of a crashed
// run, from when it finds it stopped.
var ResumeWaits = [MaxResumes]time.Duration{5 * time.Minute, 20 * time.Minute, time.Hour}

// NeedsYou is the error of a run the sweep carried on MaxResumes times: its
// note says needs_you, with it as the reason. tafs cloud words it by its exact
// text, as runner's Failed* are.
const NeedsYou = "It stopped 3 times while it worked, and was restarted each time from its last safe step. It needs you to look at it."

// Restarted is the reason a crashed run's note gives while it waits for its
// next restart.
const Restarted = "It stopped while it worked. It carries on from its last safe step, and nothing it did is done twice."

// Stopped is the reason a run whose invocation is gone gives before the
// sweep has carried it on: its lease ran out, and the sweep is due.
const Stopped = "It stopped while it worked. It carries on from its last safe step shortly, and nothing it did is done twice."

// NeverStarted is the error of a run no invocation claimed after its
// dispatch was tried MaxResumes times: it needs the owner. tafs cloud words it
// by its exact text, as runner's Failed* are.
const NeverStarted = "It couldn't start: no invocation picked it up after 3 tries. It needs you to look at it."

// CouldNotContinue is the error of a PAUSED run that can't go on once KIFF
// resolved its held calls: the sweep gave up on it after PausedGiveUp, or
// KIFF refused its agent's key as it continued, which no retry mends
// (runner). tafs cloud words it by its exact text, as runner's Failed* are.
const CouldNotContinue = "it could not continue once KIFF resolved its held calls"

// Sweep looks at every run whose Due has passed: at most limit RUNNING and
// PENDING runs, which it marks ERROR (or CANCELLED if asked to stop), and
// then at most limit PAUSED ones, which it continues, or past PausedGiveUp
// marks. Last, it asks KIFF about at most limit PAUSED runs whose answer no
// alert has brought (asks). The three are read apart, so paused runs never
// keep crash recovery waiting, nor an ask a run that can go on. A run that
// moved on meanwhile is left alone. It returns how many runs it marked,
// continued or brought an answer to; errors are joined.
func (sw Sweeper) Sweep(ctx context.Context, now time.Time, limit int) (int, error) {
	var errs []error
	done := 0
	if usage := sw.Usage; usage != nil {
		// Once KIFF doesn't take a report, the rest wait for the next look:
		// one sweep never spends its time on a KIFF that's down.
		down := false
		sw.Usage = func(ctx context.Context, r Run) error {
			if down {
				return errLeftForNext
			}
			err := usage(ctx, r)
			if errors.Is(err, ErrNotTaken) {
				down = true
				return nil
			}
			return err
		}
	}
	for _, due := range []func(context.Context, time.Time, int) ([]Run, error){sw.Runs.Due, sw.Runs.DuePaused} {
		runs, err := due(ctx, now, limit)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, d := range runs {
			ok, err := sw.mark(ctx, d, now)
			if err != nil {
				errs = append(errs, fmt.Errorf("run %s: %w", d.ID, err))
			}
			if ok {
				done++
			}
		}
	}
	answered, err := sw.asks(ctx, now, limit)
	return done + answered, errors.Join(append(errs, err)...)
}

// errLeftForNext is a usage report the sweep didn't send, since KIFF didn't
// take one earlier in the same sweep: it's still owed, for the next look.
var errLeftForNext = errors.New("run: the usage report waits for the next sweep")

// SweepClaim is the claim the sweep holds on a PAUSED run it gives up on,
// while it ends the run's recording.
const SweepClaim = "sweep"

// mark ends one due run, read again whole: Due leaves out the paused turn,
// which a run continued from PAUSED still holds until its first Save.
func (sw Sweeper) mark(ctx context.Context, d Run, now time.Time) (bool, error) {
	r, err := sw.Runs.Get(ctx, d.Tenant, d.ID)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	case r.Due().IsZero() || !r.Due().Before(now):
		return false, nil // it moved on meanwhile
	case sw.Note != nil && !r.NoteRetry.IsZero() && r.NoteRetry.Before(now):
		return true, sw.Note(ctx, r)
	case sw.Usage != nil && !r.UsageRetry.IsZero() && r.UsageRetry.Before(now):
		if err := sw.Usage(ctx, r); errors.Is(err, errLeftForNext) {
			return false, nil
		} else if err != nil {
			return true, err
		}
		return true, nil
	case r.statusDue().IsZero() || !r.statusDue().Before(now):
		return false, nil // due only for a note or a report this sweep doesn't send
	case r.Status == Pending && r.After != "" && sw.Continue != nil:
		return sw.queued(ctx, r, now)
	case r.Status == Pending && !r.Cancel && sw.Continue != nil && r.Resumes < MaxResumes:
		return sw.redispatch(ctx, r, now)
	case r.Status == Paused && now.Before(r.resolved().Add(ResolvedGrace+PausedGiveUp)):
		return sw.retry(ctx, r, now)
	case r.Status == Paused && r.Woken(now) && now.Before(r.woke().Add(ResolvedGrace+PausedGiveUp)):
		return sw.retry(ctx, r, now)
	case r.Status == Running && !r.Cancel && sw.Hold != nil && sw.Continue != nil && r.Resumes < MaxResumes:
		return sw.resume(ctx, r, now)
	}
	paused := r.Status == Paused
	if paused {
		// Claimed first, as of the run read: a continue that claimed it
		// since wins, and its recording is never ended under it.
		r, err = Change(ctx, sw.Runs, r, now, func(n *Run) error {
			n.Status, n.Claim, n.Lease = Running, SweepClaim, now.UTC().Add(LeaseGrace)
			return nil
		})
		switch {
		case errors.Is(err, ErrConflict):
			return false, nil
		case err != nil:
			return false, err
		}
	}
	if r.Status != Pending && sw.Ended != nil {
		if err := sw.Ended(ctx, r); err != nil {
			return false, err // a paused run's claim runs out, and the next sweep marks it
		}
	}
	end := func(n *Run) error {
		switch {
		case r.Cancel:
			n.Status = Cancelled
		case paused:
			n.Status, n.Error = Error, CouldNotContinue
		case r.Status == Running && r.Resumes >= MaxResumes:
			n.Status, n.Error = Error, NeedsYou
		case r.Status == Running:
			// LeaseRanOut and NeverClaimed below are worded by tafs cloud by their
			// exact text, as runner's Failed* are.
			n.Status, n.Error = Error, LeaseRanOut
		case r.Resumes >= MaxResumes:
			n.Status, n.Error = Error, NeverStarted
		default:
			n.Status, n.Error = Error, NeverClaimed
		}
		if sw.Expires != nil {
			n.Expires = sw.Expires(r)
		}
		return nil
	}
	var marked Run
	if paused {
		marked, err = Save(ctx, sw.Runs, r, now, end)
	} else {
		marked, err = Change(ctx, sw.Runs, r, now, end)
	}
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrLeaseLost) {
		return false, nil // it moved on meanwhile: not ours to mark
	}
	if err == nil && sw.Log != nil && marked.Status == Error {
		sw.Log.Warn("run swept", "reason", SweptReason(marked.Error), "trigger", string(marked.Trigger))
	}
	return err == nil, err
}

// redispatch starts a PENDING run no invocation claimed within its wait (a
// lost dispatch) once more, counting the try, with its next wait pushed out:
// the owner's ask isn't lost to one dropped invocation. Past MaxResumes
// tries the next sweep ends it NeverStarted. A run queued behind another
// (After) is the queue's (queued), not this.
func (sw Sweeper) redispatch(ctx context.Context, r Run, now time.Time) (bool, error) {
	r, err := Change(ctx, sw.Runs, r, now, func(n *Run) error {
		n.Resumes++
		n.Wait = now.UTC().Add(PendingTimeout)
		return nil
	})
	switch {
	case errors.Is(err, ErrConflict):
		return false, nil // it moved on meanwhile
	case err != nil:
		return false, err
	}
	if err := sw.Continue(ctx, r.Tenant, r.ID); err != nil {
		return false, err // still due at its new wait: the sweep tries again
	}
	return true, nil
}

// resume carries on a RUNNING run whose invocation stopped: its recording
// held, it is stored PAUSED on its last safe step, already resolved, with
// its next look (Retry) ResumeWaits away. Its note says it's retrying, and
// when. The sweep then continues it as any resolved paused run. That step is:
//   - its acting turn (resumeOf): continuing repeats the turn's calls that
//     have no result by their operation IDs;
//   - with none since it went on from a pause, that pause: its answers are
//     still on the run, and KIFF gives each held call's outcome again;
//   - with neither, its start: nothing was sent, and it is stored on an
//     empty turn, which agent.Continue restarts from the run's input, its
//     cost counted on with the run's.
func (sw Sweeper) resume(ctx context.Context, r Run, now time.Time) (bool, error) {
	if err := sw.Hold(ctx, r); err != nil {
		return false, err // still due: the next sweep tries again
	}
	from := "pause"
	r, err := Change(ctx, sw.Runs, r, now, func(n *Run) error {
		n.Status, n.Retries, n.Retry = Paused, 0, now.UTC().Add(ResumeWaits[n.Resumes])
		n.Resumes++
		switch {
		case n.Acting != nil:
			from = "acting"
			n.Paused, n.Requirements = resumeOf(*n.Acting, now)
		case n.Paused == nil:
			from = "start"
			n.Paused, n.Requirements = &Turn{}, nil
		}
		return nil
	})
	switch {
	case errors.Is(err, ErrConflict):
		return false, nil // it moved on meanwhile
	case err != nil:
		return false, err
	}
	if sw.Log != nil {
		sw.Log.Info("run restarted", "from", from, "restart", r.Resumes, "trigger", string(r.Trigger))
	}
	return true, nil
}

// Work is where a run's work stands when its status alone doesn't say:
// what its note, the API's run and the runs list all give, from the run
// itself, so a caller keeps no copy of it.
type Work struct {
	// State is WorkRetrying for a crashed run waiting for restart Try of Of,
	// at NextAt, or WorkNeedsYou for one past its last; empty otherwise.
	State string
	// Reason says why, in words an app shows as they are.
	Reason string
	Try    int
	Of     int
	NextAt time.Time
}

// The states Work names.
const (
	WorkRetrying = "retrying"
	WorkNeedsYou = "needs_you"
)

// WorkAt is where r's work stands as of now (see Work); every caller passes
// its clock, so none reads the wall clock by mistake (a review's note on
// #309). A RUNNING run whose lease ran out stopped (its
// invocation is gone), and reads as retrying from the moment it did, not
// from the sweep that carries it on; one past its restarts says nothing,
// and ends shortly.
func (r Run) WorkAt(now time.Time) Work {
	switch {
	case r.Retrying():
		return Work{State: WorkRetrying, Reason: Restarted, Try: r.Resumes, Of: MaxResumes, NextAt: r.Retry}
	case r.Status == Running && !r.Lease.IsZero() && !now.Before(r.Lease) && r.Resumes < MaxResumes:
		return Work{State: WorkRetrying, Reason: Stopped, Try: r.Resumes + 1, Of: MaxResumes}
	case r.Status == Error && (r.Error == NeedsYou || r.Error == NeverStarted):
		return Work{State: WorkNeedsYou, Reason: r.Error}
	}
	return Work{}
}

// Retrying reports whether r is a crashed run waiting for its next restart:
// paused by the sweep, which sets its next look, and not by a hold or a card
// that still waits, which has none.
func (r Run) Retrying() bool {
	return r.Status == Paused && r.Resumes > 0 && !r.Retry.IsZero()
}

// resumeOf is the paused turn and requirements a crashed run carries on
// from, from its acting turn t: the results it stored stay results, and each
// call without one is a KindResume requirement, resolved at now.
func resumeOf(t Turn, now time.Time) (*Turn, []Requirement) {
	have := map[string]bool{}
	for _, b := range t.Results {
		have[b.CallID] = true
	}
	var reqs []Requirement
	for _, b := range t.Reply.Blocks {
		if b.Kind == model.ToolUse && !have[b.CallID] {
			reqs = append(reqs, Requirement{CallID: b.CallID, Tool: b.Tool, Input: t.InputOf(b), Kind: KindResume, Expires: now.UTC()})
		}
	}
	return &t, reqs
}

// asks asks KIFF for the answers that no alert has brought, about each run
// whose Ask has passed, at most limit of them, and says how many it brought.
// One KIFF gives no answer about is asked again later, and past AskFailures of
// them the rest wait for the next sweep. One KIFF refuses to be asked about is
// an answer about that run alone: it isn't counted, nor asked about again. Both
// are logged and no error: the alert may still come, and the hold's own end does.
func (sw Sweeper) asks(ctx context.Context, now time.Time, limit int) (int, error) {
	if sw.Answers == nil {
		return 0, nil
	}
	runs, err := sw.Runs.DueAsk(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	var errs []error
	brought, failed := 0, 0
	for _, r := range runs {
		if failed == AskFailures {
			break
		}
		ok, err := sw.ask(ctx, r, now)
		switch {
		case errors.Is(err, ErrAskRefused):
			if sw.Log != nil {
				sw.Log.Warn("a run's answers may not be asked for", "asks", r.Asks+1, "trigger", string(r.Trigger), logsafe.Attr(err))
			}
		case errors.Is(err, errUnanswered):
			failed++
			if sw.Log != nil {
				sw.Log.Warn("a run's answers couldn't be asked for", "asks", r.Asks+1, "trigger", string(r.Trigger), logsafe.Attr(err))
			}
		case err != nil:
			errs = append(errs, fmt.Errorf("run %s: %w", r.ID, err))
		case ok:
			brought++
		}
	}
	return brought, errors.Join(errs...)
}

// ErrAskRefused is an Answers that asking again won't change: KIFF refused the
// agent's own key, or the agent or its key is gone.
var ErrAskRefused = logsafe.Register(errors.New("run: KIFF may not be asked for this run's answers"), "run.ask_refused")

// errUnanswered is an ask that KIFF gave no answer to.
var errUnanswered = errors.New("run: KIFF couldn't be asked")

// ask asks KIFF for the answers that r, PAUSED, still waits for, and records
// what it says, as its alert would have (RecordAnswers): it says whether one
// came. The next ask is stored first, so a run nobody has answered, or that
// KIFF can't be asked about, waits longer each time. A run whose last answer
// this brings goes on as any resolved one, at the sweep's next look. One that
// ErrAskRefused answers is next asked about when its holds have run out, so
// never.
func (sw Sweeper) ask(ctx context.Context, r Run, now time.Time) (bool, error) {
	// Read again whole: DueAsk leaves out the paused turn.
	r, err := sw.Runs.Get(ctx, r.Tenant, r.ID)
	if err == nil {
		r, err = Change(ctx, sw.Runs, r, now, func(n *Run) error {
			n.Asks++
			n.Ask = now.UTC().Add(askWait(n.Asks))
			return nil
		})
	}
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrConflict):
		return false, nil // it's gone, or an alert or a cancel came meanwhile
	case err != nil:
		return false, err
	case !r.waitsOnKIFF(now):
		return false, nil // it went on, or its holds ran out: Change took its Ask away
	}
	answers, err := sw.Answers(ctx, r)
	switch {
	case errors.Is(err, ErrAskRefused):
		if _, kept := Change(ctx, sw.Runs, r, now, func(n *Run) error {
			n.Ask = r.holdsEnd(now)
			return nil
		}); kept != nil && !errors.Is(kept, ErrConflict) {
			return false, kept
		}
		return false, err
	case err != nil:
		return false, fmt.Errorf("%w: %w", errUnanswered, err)
	}
	next, err := RecordAnswers(ctx, sw.Runs, r, answers, now)
	if err != nil || next.Version == r.Version {
		return false, err
	}
	if sw.Log != nil {
		sw.Log.Info("run answered with no alert", "asks", r.Asks, "trigger", string(r.Trigger))
	}
	return true, nil
}

// AskStanding gives an Ask to each PAUSED run that waits for KIFF and has
// none, since the version that stored it knew of none, and says how many.
func AskStanding(ctx context.Context, runs Runs, now time.Time) (int, error) {
	paused, err := runs.ListPaused(ctx, 0)
	if err != nil {
		return 0, err
	}
	var errs []error
	given := 0
	for _, r := range paused {
		if !r.Ask.IsZero() || !r.waitsOnKIFF(now) {
			continue
		}
		r, err := runs.Get(ctx, r.Tenant, r.ID)
		if err == nil {
			_, err = Change(ctx, runs, r, now, func(*Run) error { return nil })
		}
		switch {
		case err == nil:
			given++
		case !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrConflict):
			errs = append(errs, fmt.Errorf("run %s: %w", r.ID, err))
		}
	}
	return given, errors.Join(errs...)
}

// retry pushes a resolved PAUSED run's next look out, then hands it to
// Continue. The next look is stored first: if the run stays paused, or
// nothing continues it, it waits longer each time, and runs due after it
// are swept.
func (sw Sweeper) retry(ctx context.Context, r Run, now time.Time) (bool, error) {
	r, err := Change(ctx, sw.Runs, r, now, func(n *Run) error {
		n.Retries++
		n.Retry = now.Add(retryWait(n.Retries))
		return nil
	})
	switch {
	case errors.Is(err, ErrConflict):
		return false, nil // it moved on meanwhile
	case err != nil:
		return false, err
	case sw.Continue == nil:
		return false, nil
	}
	if err := sw.Continue(ctx, r.Tenant, r.ID); err != nil {
		return false, err
	}
	return true, nil
}

// ErrNotOpen means no card of the run waits for an answer by that call: it
// was answered already, it stopped waiting, or the run went on.
var ErrNotOpen = errors.New("run: no card waits for that answer")

// ErrAnsweredFirst means a card the run would take back was answered before it could be: the answer came first, and
// stands.
var ErrAnsweredFirst = errors.New("run: the card was answered first")

// TakeBack takes back the card of call, one that stands while its run answers its person's message: from then on it can't
// be answered, and the run doesn't wait for it. Of a yes and a take-back, whichever is stored first wins: a card answered
// first is ErrAnsweredFirst, and any other card that doesn't stand is ErrNotOpen.
func TakeBack(ctx context.Context, runs Runs, tenant, id, call string, now time.Time) (Run, error) {
	for try := 1; ; try++ {
		r, err := runs.Get(ctx, tenant, id)
		if err != nil {
			return r, err
		}
		i := slices.IndexFunc(r.Requirements, func(q Requirement) bool { return q.Card() && q.CallID == call })
		switch {
		case i >= 0 && !r.Requirements[i].Answered.IsZero():
			return r, ErrAnsweredFirst
		case i < 0 || r.Status != Running || !r.Requirements[i].Stands(now):
			return r, ErrNotOpen
		}
		next, err := Change(ctx, runs, r, now, func(n *Run) error {
			n.Requirements[i].TakenBack = now.UTC()
			return nil
		})
		if !errors.Is(err, ErrConflict) || try == SaveTries {
			return next, err
		}
	}
}

// AnswerCard records result as the answer to the run's card shown by call,
// once: the card's requirement is answered, and the run, paused, can go on.
// A card already answered, or a run no longer paused, is ErrNotOpen.
func AnswerCard(ctx context.Context, runs Runs, tenant, id, call string, result json.RawMessage, now time.Time) (Run, error) {
	return AnswerCardKeyed(ctx, runs, tenant, id, call, result, "", now)
}

// AnswerCardKeyed is AnswerCard for an answer the owner wrote as a message
// with the client's id for it (key, its dedup_key), kept on the card.
func AnswerCardKeyed(ctx context.Context, runs Runs, tenant, id, call string, result json.RawMessage, key string, now time.Time) (Run, error) {
	return AnswerCardBy(ctx, runs, tenant, id, call, result, key, Requester{}, now)
}

// AnswerCardBy is AnswerCardKeyed with who answered kept on the card (Requirement.AnsweredBy): a person answering a run that
// no one asked for. A zero by is the run's own requester, as AnswerCardKeyed.
func AnswerCardBy(ctx context.Context, runs Runs, tenant, id, call string, result json.RawMessage, key string, by Requester, now time.Time) (Run, error) {
	for try := 1; ; try++ {
		r, err := runs.Get(ctx, tenant, id)
		if err != nil {
			return r, err
		}
		i := slices.IndexFunc(r.Requirements, func(q Requirement) bool { return q.Card() && q.CallID == call })
		// A card that stands is answered while the run answers its person's
		// message too: kept now, and the run reads it once that turn ends.
		if i < 0 || r.Requirements[i].Resolved(now) || r.Status != Paused && (r.Status != Running || !r.Requirements[i].Stands(now)) {
			return r, ErrNotOpen
		}
		next, err := Change(ctx, runs, r, now, func(n *Run) error {
			n.Requirements[i].Answered, n.Requirements[i].Answer, n.Requirements[i].Result, n.Requirements[i].Key = now.UTC(), "answered", result, key
			n.Requirements[i].AnsweredBy = by
			return nil
		})
		if !errors.Is(err, ErrConflict) || try == SaveTries {
			return next, err
		}
	}
}

// AnswerWait records payload as the event that completes the run's call
// (an event's requirement, KindEvent), once: the requirement is answered,
// and the run, paused, can go on with the payload as the call's result.
// One already answered, or a run no longer paused, is ErrNotOpen.
func AnswerWait(ctx context.Context, runs Runs, tenant, id, call string, payload json.RawMessage, now time.Time) (Run, error) {
	for try := 1; ; try++ {
		r, err := runs.Get(ctx, tenant, id)
		if err != nil {
			return r, err
		}
		i := slices.IndexFunc(r.Requirements, func(q Requirement) bool { return q.Event() && q.CallID == call })
		if i < 0 || r.Status != Paused || r.Requirements[i].Resolved(now) {
			return r, ErrNotOpen
		}
		next, err := Change(ctx, runs, r, now, func(n *Run) error {
			n.Requirements[i].Answered, n.Requirements[i].Answer, n.Requirements[i].Result = now.UTC(), "answered", payload
			return nil
		})
		if !errors.Is(err, ErrConflict) || try == SaveTries {
			return next, err
		}
	}
}

// Answer records KIFF's answer on each requirement that waits on exception:
// when, and what (approved, refused, expired, invalidated). There may be
// several: KIFF makes one question of two equal calls, so one answer ends
// the wait of both. It returns the run as stored. Recording an answer again changes nothing, and so does an
// answer for a run that is no longer paused (it went on, or ended): the run
// moved on without it. A run that hasn't paused on that hold yet is
// ErrNotFound, so the alert is delivered again later.
func Answer(ctx context.Context, runs Runs, tenant, exception, answer string, now time.Time) (Run, error) {
	if exception == "" || answer == "" {
		return Run{}, errors.New("run: an answer names its hold and what KIFF answered")
	}
	for try := 1; ; try++ {
		r, err := runs.ByHold(ctx, tenant, exception)
		if err != nil {
			return r, err
		}
		next, err := answered(ctx, runs, r, exception, answer, now)
		if !errors.Is(err, ErrConflict) || try == SaveTries {
			return next, err
		}
	}
}

// RecordAnswers records what KIFF was read to have answered (answers, by
// exception) on each held call that r itself waits for, as its alert would,
// and returns r as stored. Another run may wait on the same hold, since KIFF
// joins a call to an equal one that's still held, and a hold names one run
// alone (ByHold): so r is read by its own ID, and never by its holds. A hold
// with no answer among them stays as it is, and so does a hand-over's, whose
// answer is planque's signed note.
func RecordAnswers(ctx context.Context, runs Runs, r Run, answers map[string]string, now time.Time) (Run, error) {
	next := r
	for _, q := range r.Requirements {
		a := answers[q.Exception]
		if q.Exception == "" || a == "" || q.Hand() {
			continue
		}
		stored, err := AnswerOwn(ctx, runs, r.Tenant, r.ID, q.Exception, a, now)
		if err != nil {
			return r, fmt.Errorf("recording KIFF's answer on held call %s: %w", q.CallID, err)
		}
		next = stored
	}
	return next, nil
}

// AnswerOwn is Answer on the run id itself, whichever run the hold names:
// what becomes of one run's wait is recorded on that run, and never on
// another that waits on the same hold.
func AnswerOwn(ctx context.Context, runs Runs, tenant, id, exception, answer string, now time.Time) (Run, error) {
	for try := 1; ; try++ {
		r, err := runs.Get(ctx, tenant, id)
		if err != nil {
			return r, err
		}
		next, err := answered(ctx, runs, r, exception, answer, now)
		if !errors.Is(err, ErrConflict) || try == SaveTries {
			return next, err
		}
	}
}

// answered is r with answer recorded on each of its requirements that waits
// on exception and has none yet: never over an answer that's there.
func answered(ctx context.Context, runs Runs, r Run, exception, answer string, now time.Time) (Run, error) {
	waits := func(q Requirement) bool { return q.Exception == exception && q.Answered.IsZero() }
	if r.Status != Paused || !slices.ContainsFunc(r.Requirements, waits) {
		// Nothing left to record it on: the run went on (resolved by
		// expiry, then claimed) or ended. Only a cancel changes a
		// running run under its claimant (Save).
		return r, nil
	}
	return Change(ctx, runs, r, now, func(n *Run) error {
		for i, q := range n.Requirements {
			if waits(q) {
				n.Requirements[i].Answered, n.Requirements[i].Answer = now.UTC(), answer
			}
		}
		return nil
	})
}

// ErrOtherRun means the hold an answer names is paused on in its tenant by
// another run than the one the answer names: nothing is recorded.
var ErrOtherRun = logsafe.Register(errors.New("run: the hold is another run's"), "run.other_run")

// AnswerOn is Answer for an answerer that names the run as well as the hold
// (planque's signed hand-over answers): the run paused on exception in tenant
// must be id, else ErrOtherRun and nothing is recorded. The rest is Answer's:
// a run that hasn't paused on it yet is ErrNotFound, and an answer recorded
// already, or a run no longer paused, changes nothing.
func AnswerOn(ctx context.Context, runs Runs, tenant, id, exception, answer string, now time.Time) (Run, error) {
	if id == "" || exception == "" || answer == "" {
		return Run{}, errors.New("run: an answer on a run names the run, its hold and the answer")
	}
	for try := 1; ; try++ {
		r, err := runs.ByHold(ctx, tenant, exception)
		if err != nil {
			return r, err
		}
		if r.ID != id {
			return Run{}, ErrOtherRun
		}
		next, err := answered(ctx, runs, r, exception, answer, now)
		if !errors.Is(err, ErrConflict) || try == SaveTries {
			return next, err
		}
	}
}

// QueueLook is how often the sweep looks at a run waiting for another in
// its thread (Run.After).
const QueueLook = time.Minute

// ErrQueued: the run waits for another in its thread (Run.After) and isn't
// started yet; the sweep lets it go once that run is no longer at work.
var ErrQueued = logsafe.Register(errors.New("run: it waits for the thread's run before it"), "run.queued")

// queued looks at a run waiting for another in its thread: still at work,
// it looks again in QueueLook; otherwise the run is let go (After cleared,
// a claim's wait from now) and sent to Continue, which starts it.
func (sw Sweeper) queued(ctx context.Context, r Run, now time.Time) (bool, error) {
	before, err := sw.Runs.Get(ctx, r.Tenant, r.After)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, err
	}
	if err == nil && before.Active() {
		_, err = Change(ctx, sw.Runs, r, now, func(n *Run) error { n.Wait = now.UTC().Add(QueueLook); return nil })
		if errors.Is(err, ErrConflict) {
			return false, nil
		}
		return false, err
	}
	// Two messages that came together both queued behind the same run: the
	// older goes first, and this one waits for it. The thread runs in the
	// order its messages came, whatever After said when each was queued.
	ahead, err := sw.ahead(ctx, r)
	if err != nil {
		return false, err
	}
	if ahead != "" {
		_, err = Change(ctx, sw.Runs, r, now, func(n *Run) error { n.After, n.Wait = ahead, now.UTC().Add(QueueLook); return nil })
		if errors.Is(err, ErrConflict) {
			return false, nil
		}
		return false, err
	}
	r, err = Change(ctx, sw.Runs, r, now, func(n *Run) error {
		n.After, n.Wait = "", now.UTC().Add(PendingTimeout)
		return nil
	})
	switch {
	case errors.Is(err, ErrConflict):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, sw.Continue(ctx, r.Tenant, r.ID)
}

// ahead is the latest run of r's thread (its session and source) still at
// work, or still queued, that came before r: the one r waits for. "" when
// none did.
func (sw Sweeper) ahead(ctx context.Context, r Run) (string, error) {
	recent, err := sw.Runs.ListSource(ctx, r.Tenant, r.Trigger, r.Source, 20)
	if err != nil {
		return "", err
	}
	var last *Run
	for i := range recent {
		o := &recent[i]
		// One that waits for r is behind it, whatever their times say.
		if o.ID == r.ID || o.After == r.ID || o.Session != r.Session || !o.Active() || !cameBefore(*o, r) {
			continue
		}
		if last == nil || cameBefore(*last, *o) {
			last = o
		}
	}
	if last == nil {
		return "", nil
	}
	return last.ID, nil
}

// cameBefore orders a thread's runs by when they came, then by ID.
func cameBefore(a, b Run) bool {
	if !a.Created.Equal(b.Created) {
		return a.Created.Before(b.Created)
	}
	return a.ID < b.ID
}
