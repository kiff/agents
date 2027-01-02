package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/schedule"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool/show"
	"github.com/kiff/cloud/contract"
)

// MaxInput bounds what a run is asked, in bytes.
const MaxInput = 32_000

// MaxSaid bounds the person's words as masked (run.Run.Said, run.Steering.Said), in bytes: twice MaxInput, since a
// mask can be longer than what it hides.
const MaxSaid = 2 * MaxInput

// MaxAside bounds what the person had open with their message (run.Run.Aside), in bytes.
const MaxAside = 24_000

// checkAsideTools refuses aside_tools naming more than session.MaxOnlyTools tools, or a blank or repeated one.
func checkAsideTools(names []string) error {
	if len(names) > session.MaxOnlyTools {
		return fmt.Errorf("aside_tools names at most %d tools", session.MaxOnlyTools)
	}
	seen := map[string]bool{}
	for _, n := range names {
		if strings.TrimSpace(n) != n || n == "" || seen[n] {
			return fmt.Errorf("aside_tools names %q badly or twice", n)
		}
		seen[n] = true
	}
	return nil
}

// followEvery is how often a stream looks for more of a run.
const followEvery = 500 * time.Millisecond

// handOffWait is how long a resumed stream follows a paused run that nothing
// holds any more (its cards answered, its holds resolved) for the invocation
// it was handed to to claim it. Past it, the stream ends with the run as
// stored, and the sweep continues it.
const handOffWait = 30 * time.Second

// Run listing limits.
const (
	defaultRuns = 20
	maxRuns     = 100
)

// cancelTries bounds how often a cancel re-reads a run that changed under it:
// a running run is saved at every checkpoint, so a cancel can meet one.
const cancelTries = 3

// Runner starts and executes runs. The server owns HTTP, SSE and who the
// caller is; the Runner owns how a run is created, claimed, run and stored.
type Runner interface {
	// Start creates a PENDING run for the tenant's agent: in Session (an
	// existing conversation) or in a new session when it is empty. It
	// returns the run as stored; session.ErrNotFound when Session isn't the
	// tenant's, or is another agent's (a session is one agent's thread).
	Start(ctx context.Context, s Start) (run.Run, error)
	// Execute claims the run and runs it to its next stop (answered, a cap,
	// paused on a hold, cancelled, failed), passing each event to emit, nil
	// in the background. It returns the run as stored at that stop. ctx
	// bounds the run, not the client: the server detaches it from the
	// request, keeping the invocation's deadline, so a client that goes away
	// doesn't end the run.
	//
	// A cancel can change the run between two of its saves: the server sets
	// Cancel with a compare-and-set. run.Save re-reads the run for the
	// claimant and writes its change onto it; if the run it returns has
	// Cancel set, the claimant ends it CANCELLED at that checkpoint. If KIFF
	// holds a call, the run pauses with Cancel set: run.Claim takes it again
	// once KIFF has resolved it, and it ends CANCELLED at its first checkpoint.
	Execute(ctx context.Context, tenant, id string, emit func(agent.Event)) (run.Run, error)
}

// Start is what a run is started with.
type Start struct {
	Tenant, Agent, Session string
	Trigger                run.Trigger
	// Source is what started it within its trigger (run.Run.Source).
	Source string
	// Outcomes are what the run may answer its request with (run.Run.Outcomes).
	Outcomes []string
	// Requester is who asked (run.Run.Requester): a new session is theirs,
	// and an existing one must be theirs, or have no owner.
	Requester run.Requester
	// Zone is the time zone of the schedule that fired (run.Run.Zone).
	Zone string
	// OnePerson is whether the account is one person's own (run.Run.OnePerson).
	OnePerson bool
	// Grant is the account's run grant the requester came from (run.Run.Grant).
	Grant string
	Input string
	// Attachments are the files a person sends with Input, by id
	// (kiff/tafs#209): their own, not yet sent. Only a person's chat
	// message carries any.
	Attachments []string
	// Aside is what the person had open as they wrote Input (run.Run.Aside): only a person's own chat
	// message carries one, at most MaxAside bytes.
	Aside string
	// Said is the requester's own words in Input as tafs cloud's masker leaves them (run.Run.Said): kept only
	// when the requester is a member.
	Said string
	// DeliverTo is the one address the requester keeps for what they buy (run.Run.DeliverTo): kept only when the
	// requester is a member.
	DeliverTo *contract.CardAddress
	// AsideTools names the only tools a run with an Aside is offered (run.Run.AsideTools): required with
	// one, and none at all is a turn that only answers.
	AsideTools []string
	// NoTools makes the run a service turn offered no tool at all (run.Run.NoTools): only in an existing
	// session, with no requester, aside, attachments or limit.
	NoTools bool
	// Version is the agent's version a trial runs (kiff/tafs#107); 0 runs
	// the live one. Draft is the KIFF draft its writes are decided against.
	// Only a trial (Trigger run.ByTrial) has either.
	Version int
	Draft   string
	// Meter is the billing period the run's cost counts toward for AI fair
	// use (kiff/tafs#193); empty, it isn't counted.
	Meter string
	// Notify is where the run is announced when it ends or pauses
	// (kiff/tafs#206); zero, nowhere.
	Notify run.Notify
	// Skills are the agent's skills the session loads ("name@version"),
	// named on its first run: each must be one the
	// definition names, or the run is refused. On a later run they are
	// added to what the session holds, once.
	Skills []string
	// ID is the run's ID, when the caller names it; empty, a new one. A
	// caller that may start the same run more than once (a schedule's firing,
	// delivered at least once) names it, and the second Start returns the run
	// as stored with run.ErrExists. Never taken from a request as is: an
	// event's run ID is derived from its key (EventRunID).
	ID string
	// After is the thread's run still at work when this one came: it waits
	// for it (run.Run.After), one run at a time per thread.
	After string
	// InChat makes it the chat's one run of its person at work (run.Runs' CreateInChat), only while the chat's is still
	// ChatRun: *ChatTaken, or run.ErrChatRun with no ID, when another message was first.
	InChat  bool
	ChatRun string
	// Only limits the session this run opens (session.Only): only with no
	// Session. Never applied to a session that exists.
	Only *session.Only
	// Follows is the requester's chat that went quiet, when a live message
	// opens a new one (liveChat): the run that opens the session keeps it
	// (run.Run.Follows). Ignored when Session names one.
	Follows string
}

// ChatTaken is a named start refused because another message of the chat was first (run.ErrChatRun). KIFF may hold money
// under the start's name: LetGo frees it, once the message went into the other run and this one never comes.
type ChatTaken struct{ LetGo func() }

func (*ChatTaken) Error() string { return run.ErrChatRun.Error() }
func (*ChatTaken) Unwrap() error { return run.ErrChatRun }

// runView is a run as the API shows it: no paused turn (it holds what tools
// returned, and exists only to continue the run) and no claim.
type runView struct {
	ID      string `json:"id"`
	Agent   string `json:"agent"`
	Session string `json:"session"`
	// After is the thread's run it waits for: it starts once that one is done.
	After string `json:"after,omitempty"`
	// Joined answers a message (startBody.Joins) that went into this run, at work in the chat already: it reads it before
	// its next step (Steering), and one it hasn't read when it ends is the caller's to send as the next message.
	Joined    bool          `json:"joined,omitempty"`
	Trigger   run.Trigger   `json:"trigger"`
	Source    string        `json:"source,omitempty"`
	Requester run.Requester `json:"requester,omitzero"`
	// Outcome is the outcome the run answered its request with, as
	// request_outcome accepted it (run.Run.Outcome).
	Outcome string `json:"outcome,omitempty"`
	// NewSession is whether the run opened its session (#219); always
	// present, so a client can rely on it.
	NewSession bool `json:"new_session"`
	// Follows is the person's quiet chat this run's new session follows on
	// from (run.Run.Follows): the agent read its last turns.
	Follows string     `json:"follows,omitempty"`
	Status  run.Status `json:"status"`
	Stop    string     `json:"stop,omitempty"`
	// StopWhy is "allowance_share" or "allowance_used" where cost_cap was what KIFF
	// held for the run, one of Coach's at KIFF's own cost (run.Run.StopWhy).
	StopWhy string `json:"stop_why,omitempty"`
	Refusal string `json:"refusal,omitempty"`
	Output  string `json:"output,omitempty"`
	Error   string `json:"error,omitempty"`
	// Code is Error's code when a client may treat it apart
	// (run.ErrorCode): "ai_unavailable", "ai_limit_account" or
	// "ai_limit_service".
	Code string `json:"code,omitempty"`
	// ResetsAt is when a run stopped at a daily AI limit (the two ai_limit
	// codes) may go on: the next midnight UTC (run.ResetsAt). Absent
	// otherwise; the client says it in the person's own time.
	ResetsAt     time.Time         `json:"resets_at,omitzero"`
	Cost         int64             `json:"cost_micro_usd"`
	Turns        int               `json:"turns"`
	Requirements []run.Requirement `json:"requirements,omitempty"`
	// Done are the calls that acted and went through in the run (#249): a
	// run that failed after one says what it did from these.
	Done []run.Done `json:"done,omitempty"`
	// Withheld are the run's calls it kept until it ended that weren't sent
	// (run.Run.Withheld): the owner sees what waited and didn't go.
	Withheld []run.Done `json:"withheld,omitempty"`
	// Sent counts the run's calls that act which may have reached the
	// vendor: those in Done, and those whose outcome isn't known (KIFF sent
	// one and lost the answer). Always written, so a caller tells 0, nothing
	// the run did can have changed anything, from a server that predates it.
	Sent int `json:"sent"`
	// Tally is the run's count of its calls, by tool, from their record
	// (run.Run.Tally): what a caller shows beside the run's words.
	Tally           map[string]run.Tally `json:"tally,omitempty"`
	CancelRequested bool                 `json:"cancel_requested,omitempty"`
	// Steering is what the owner wrote to the run while it went, each marked
	// once the run took it. One not taken when the run has ended is the
	// caller's to send as the next message.
	Steering []run.Steering `json:"steering,omitempty"`
	// AgentVersion is the agent's version the run ran, and Draft the KIFF
	// draft a trial's writes were decided against (kiff/tafs#107).
	AgentVersion int       `json:"agent_version,omitempty"`
	Draft        string    `json:"draft,omitempty"`
	Created      time.Time `json:"created"`
	Updated      time.Time `json:"updated"`
	// State is where its work stands when the status doesn't say (run.Work):
	// "retrying" (Try of Of, next at NextAt) or "needs_you", with Reason.
	State  string    `json:"state,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Try    int       `json:"try,omitempty"`
	Of     int       `json:"of,omitempty"`
	NextAt time.Time `json:"next_at,omitzero"`
}

// viewRun is viewRunAt as of the server's clock.
func (s *Server) viewRun(r run.Run) runView { return viewRunAt(r, s.now()) }

func viewRunAt(r run.Run, now time.Time) runView {
	w := r.WorkAt(now)
	return runView{State: w.State, Reason: w.Reason, Try: w.Try, Of: w.Of, NextAt: w.NextAt, ID: r.ID, Agent: r.Agent, Session: r.Session, After: r.After, Trigger: r.Trigger, Source: r.Source, Outcome: r.Outcome, Requester: r.Requester, NewSession: r.NewSession, Follows: r.Follows, Status: r.Status, Stop: r.Stop, StopWhy: r.StopWhy, Refusal: r.Refusal,
		Output: r.Output, Error: r.Error, Code: run.ErrorCode(r.Error), ResetsAt: run.ResetsAt(r), Cost: r.Cost, Turns: r.Turns, Requirements: r.Requirements, Done: r.Done, Withheld: r.Withheld, Sent: r.Sent, Tally: r.Tally,
		CancelRequested: r.Cancel && !r.Status.Final(), Steering: r.Steering, AgentVersion: r.AgentVersion, Draft: r.Draft,
		Created: r.Created, Updated: r.Updated}
}

// agentRun is the tenant's run of the agent in the path; a run of another
// agent is not found.
func (s *Server) agentRun(ctx context.Context, c Caller, r *http.Request) (run.Run, error) {
	var rn run.Run
	var err error
	if ex := r.PathValue("exception"); ex != "" {
		// …/holds/{exception}/…: the run that paused on that held call.
		rn, err = s.Runs.ByHold(ctx, c.Tenant, ex)
	} else {
		rn, err = s.Runs.Get(ctx, c.Tenant, r.PathValue("run_id"))
	}
	if err != nil {
		return run.Run{}, err
	}
	if rn.Agent != r.PathValue("id") {
		return run.Run{}, run.ErrNotFound
	}
	return rn, nil
}

// ActiveScanned bounds how many of an agent's newest runs GET
// /agents/{id}/runs?active=true looks through for the ones not ended.
const ActiveScanned = 200

// listRuns lists an agent's runs, newest first, at most limit (20 by
// default, 100 at most), without their paused turn. With active=true, only
// the PENDING, RUNNING and PAUSED ones among its ActiveScanned newest: what
// it is doing and waiting on (kiff/tafs#206). With state=retrying or
// state=needs_you, only those among its ActiveScanned newest (run.Work).
func (s *Server) listRuns(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	id := r.PathValue("id")
	if _, err := s.Agents.Get(ctx, c.Tenant, id); err != nil {
		return 0, nil, err
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			return 0, nil, bad("limit is 1 to 100")
		}
		limit = n
	}
	q, err := readerOf(r)
	if err != nil {
		return 0, nil, err
	}
	active := r.URL.Query().Get("active") == "true"
	state := r.URL.Query().Get("state")
	if state != "" && state != run.WorkRetrying && state != run.WorkNeedsYou {
		return 0, nil, bad("state is retrying or needs_you")
	}
	scan := limit
	if active || state != "" {
		scan = ActiveScanned
	}
	runs, err := s.Runs.List(ctx, c.Tenant, id, scan)
	if err != nil {
		return 0, nil, err
	}
	out := []runView{}
	for _, rn := range runs {
		if active && (rn.Status.Final()) || state != "" && rn.WorkAt(s.now()).State != state || !readBy(rn, q) {
			continue
		}
		if out = append(out, s.viewRun(rn)); len(out) == limit {
			break
		}
	}
	return http.StatusOK, map[string]any{"runs": out}, nil
}

func (s *Server) getRun(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	q, err := readerOf(r)
	if err != nil {
		return 0, nil, err
	}
	rn, err := s.agentRun(ctx, c, r)
	if err != nil {
		return 0, nil, err
	}
	if !readBy(rn, q) {
		return 0, nil, run.ErrNotFound // another person's run
	}
	return http.StatusOK, s.viewRun(rn), nil
}

// byKey is what GET /agents/{id}/runs/by-key answers: the run a client's
// message id (dedup_key) names, without the rest of the run. InputSHA256 is
// the hex SHA-256 of the message under that key: the run's input for a
// start, the message itself for a steer or a written answer. Steered says
// the key names a message steered into the run or one that answered its
// card, not the message that started it.
type byKey struct {
	ID          string     `json:"id"`
	Status      run.Status `json:"status"`
	SessionID   string     `json:"session_id"`
	InputSHA256 string     `json:"input_sha256"`
	Steered     bool       `json:"steered"`
}

func keyed(rn run.Run, text string, steered bool) byKey {
	h := sha256.Sum256([]byte(text))
	return byKey{ID: rn.ID, Status: rn.Status, SessionID: rn.Session, InputSHA256: hex.EncodeToString(h[:]), Steered: steered}
}

// runByKey answers the run a client's message id (dedup_key) names, scoped
// by tenant and agent as RequestRunID is: the run that key started, or one
// holding a message steered into it, or answering its card, under that key
// (found among the agent's latest runs, as the flood guard reads them). A
// caller asks before it spends anything on a message it may have sent
// already. Read as the service or as one requester, as an agent's runs are:
// another person's run is not found. Nothing: 404 run_not_found.
func (s *Server) runByKey(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	key := r.URL.Query().Get("dedup_key")
	if key == "" || len(key) > MaxEventKey {
		return 0, nil, bad("dedup_key is 1 to %d bytes", MaxEventKey)
	}
	q, err := readerOf(r)
	if err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	if _, err := s.Agents.Get(ctx, c.Tenant, id); err != nil {
		return 0, nil, err
	}
	switch rn, err := s.Runs.Get(ctx, c.Tenant, RequestRunID(c.Tenant, id, key)); {
	case err == nil && readBy(rn, q):
		return http.StatusOK, keyed(rn, rn.Input, false), nil
	case err != nil && !errors.Is(err, run.ErrNotFound):
		return 0, nil, err
	}
	runs, err := s.Runs.List(ctx, c.Tenant, id, floodScan)
	if err != nil {
		return 0, nil, err
	}
	for _, rn := range runs {
		if !readBy(rn, q) {
			continue
		}
		if m, ok := rn.SteeredWith(key); ok {
			return http.StatusOK, keyed(rn, m.Text, true), nil
		}
		for _, card := range rn.Requirements {
			if card.Card() && card.Key == key {
				var was show.Answered
				_ = json.Unmarshal(card.Result, &was)
				return http.StatusOK, keyed(rn, was.Wrote, true), nil
			}
		}
	}
	return 0, nil, notFoundError{"run_not_found", "no run of this agent has that dedup_key"}
}

// pausedRuns lists the caller tenant's PAUSED runs across its agents, newest
// first, from the tenant's own paused list, whatever its agents' histories
// (tafs cloud's sweep of the steps handed to owners). ?tool= keeps the runs
// waiting on a call of that tool. Read as the service or as one requester, as
// an agent's runs are.
//
// A page is what one read of the list holds (ActiveScanned) and at most limit.
// "next" says the list goes on, with a page that has few runs or none too: the
// caller asks again with after=<next> until none comes back.
func (s *Server) pausedRuns(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			return 0, nil, bad("limit is 1 to 100")
		}
		limit = n
	}
	q, err := readerOf(r)
	if err != nil {
		return 0, nil, err
	}
	after, ok := run.ParseMark(r.URL.Query().Get("after"))
	if !ok {
		return 0, nil, bad("after is the next a page of this list ended with")
	}
	tool := r.URL.Query().Get("tool")
	runs, err := s.Runs.ListTenantPaused(ctx, c.Tenant, after, ActiveScanned)
	if err != nil {
		return 0, nil, err
	}
	out := struct {
		Runs []runView `json:"runs"`
		Next string    `json:"next,omitempty"`
	}{Runs: []runView{}}
	if len(runs) == ActiveScanned {
		out.Next = run.MarkOf(runs[len(runs)-1]).String()
	}
	for i, rn := range runs {
		if rn.Tenant != c.Tenant || !readBy(rn, q) || tool != "" && !waitsOn(rn, tool) {
			continue
		}
		if out.Runs = append(out.Runs, s.viewRun(rn)); len(out.Runs) == limit {
			if i < len(runs)-1 {
				out.Next = run.MarkOf(rn).String()
			}
			break
		}
	}
	return http.StatusOK, out, nil
}

// waitsOn is whether a paused run waits on a call of tool.
func waitsOn(rn run.Run, tool string) bool {
	return slices.ContainsFunc(rn.Requirements, func(q run.Requirement) bool { return q.Tool == tool })
}

// readerOf is who reads a run: the person the requester parameter names
// (member:<subject>), or no one when the caller reads as the service
// (as=service). Neither is a bad request: a missing person never means
// everyone.
func readerOf(r *http.Request) (run.Requester, error) {
	v := r.URL.Query().Get("requester")
	if v == "" {
		return run.Requester{}, asService(r)
	}
	if r.URL.Query().Get("as") != "" {
		return run.Requester{}, bad("name the person (requester) or as=service, not both")
	}
	kind, id, _ := strings.Cut(v, ":")
	q := run.Requester{Kind: run.RequesterKind(kind), ID: id}
	if !q.Valid() {
		return run.Requester{}, bad("requester is a requester's kind and id, as in member:<subject>")
	}
	return q, nil
}

// readBy reports whether q reads rn: the service (no one) reads any run, a
// person only their own.
func readBy(rn run.Run, q run.Requester) bool {
	return q.Key() == "" || rn.Requester == q
}

// cancelRun asks a run to stop. A PENDING run is cancelled now; a RUNNING
// one stops at its next checkpoint. A PAUSED run's held calls are withdrawn
// in KIFF first (cancelPaused). A run saved meanwhile (a running run's
// checkpoint, an answer recorded) is read again, so the caller doesn't get a
// conflict it didn't cause.
func (s *Server) cancelRun(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	// requester, if the body names one (#219): a run another requester asked
	// for isn't theirs to stop.
	var body struct {
		Requester *run.Requester `json:"requester,omitempty"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &body); err != nil {
			return 0, nil, err
		}
	}
	q, err := requesterOf(body.Requester)
	if err != nil {
		return 0, nil, err
	}
	rn, err := s.agentRun(ctx, c, r)
	if err != nil {
		return 0, nil, err
	}
	if !theirs(rn, q) {
		return 0, nil, run.ErrNotFound // another person's run
	}
	next, err := s.cancel(ctx, rn)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, s.viewRun(next), nil
}

// requesterOf is a body's requester, checked; none when it names none.
func requesterOf(q *run.Requester) (run.Requester, error) {
	if q == nil {
		return run.Requester{}, nil
	}
	if !q.Valid() {
		return run.Requester{}, bad("requester is {kind: member, door, manager or agent; id}")
	}
	return *q, nil
}

// theirs reports whether q may stop rn (#219): a caller naming no one, a
// run no one asked for, or q's own.
func theirs(rn run.Run, q run.Requester) bool {
	return q.Key() == "" || rn.Requester.Key() == "" || rn.Requester == q
}

// own reports whether q may write into rn: a caller naming no one, or q's
// own run, exactly. A person never writes into a run someone else, or no
// one, asked for.
func own(rn run.Run, q run.Requester) bool {
	return q.Key() == "" || rn.Requester == q
}

// cancel is cancelRun for rn, as read: a run saved meanwhile is read again,
// up to cancelTries times.
func (s *Server) cancel(ctx context.Context, rn run.Run) (run.Run, error) {
	for try := 1; ; try++ {
		if try > 1 {
			var err error
			if rn, err = s.Runs.Get(ctx, rn.Tenant, rn.ID); err != nil {
				return run.Run{}, err
			}
		}
		switch rn.Status {
		case run.Paused:
			next, err := s.cancelPaused(ctx, rn)
			if errors.Is(err, run.ErrConflict) && try < cancelTries {
				continue
			}
			return next, err
		case run.Completed, run.Error, run.Cancelled:
			return rn, conflict("run_ended", "the run has ended")
		}
		var expires time.Time
		if rn.Status == run.Pending {
			var err error
			if expires, err = s.endedExpires(ctx, rn); err != nil {
				return run.Run{}, err
			}
		}
		next, err := run.Change(ctx, s.Runs, rn, s.now(), func(n *run.Run) error {
			if n.Status == run.Pending {
				n.Status, n.Expires = run.Cancelled, expires
			}
			n.Cancel = true
			return nil
		})
		if errors.Is(err, run.ErrConflict) && try < cancelTries {
			continue
		}
		return next, err
	}
}

// steerBody is what POST /agents/{id}/runs/{run_id}/messages takes.
type steerBody struct {
	Text string `json:"text"`
	// Requester is who wrote the message (#219): it counts toward their
	// flood guard, and a run another person asked for isn't theirs to steer.
	Requester *run.Requester `json:"requester,omitempty"`
	// DedupKey is the client's id for this message: the same key sent again
	// to the run is the message it already holds (202, nothing added), and
	// the same key with another text is 409 dedup_key_conflict. A key is
	// the run's: another run, or another tenant's, never sees it.
	DedupKey string `json:"dedup_key,omitempty"`
	// Said is Text as tafs cloud's masker leaves it (run.Steering.Said): kept only when the message and the
	// run are both a member's, and ignored otherwise; at most MaxSaid bytes.
	Said string `json:"said,omitempty"`
}

// steerRun gives a run that hasn't ended a message the owner wrote while it
// goes (#102): it is taken at the run's next checkpoint, before a model
// turn, and streamed then as a delta (owner_message). It answers 202 with the
// run. A run that has ended, or was asked to stop, is a conflict: the caller
// starts a new run with the message, as for any message. So is one that has
// taken run.MaxSteering messages. With a requester, a run another requester
// asked for is not found, and the message counts toward their flood guard.
func (s *Server) steerRun(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	var body steerBody
	if err := decode(r, &body); err != nil {
		return 0, nil, err
	}
	if strings.TrimSpace(body.Text) == "" || len(body.Text) > MaxInput {
		return 0, nil, bad("the text is 1 to %d bytes", MaxInput)
	}
	if len(body.DedupKey) > MaxEventKey {
		return 0, nil, bad("dedup_key is 1 to %d bytes", MaxEventKey)
	}
	if len(body.Said) > MaxSaid {
		return 0, nil, bad("said is at most %d bytes", MaxSaid)
	}
	q, err := requesterOf(body.Requester)
	if err != nil {
		return 0, nil, err
	}
	if q.Key() == "" {
		// Writing into a run with no person: only as the service, by name.
		if err := asService(r); err != nil {
			return 0, nil, err
		}
	} else if err := notBoth(r); err != nil {
		return 0, nil, err
	}
	rn, err := s.agentRun(ctx, c, r)
	if err != nil {
		return 0, nil, err
	}
	if !own(rn, q) {
		return 0, nil, run.ErrNotFound // another person's run
	}
	if q.Kind == run.ByMember {
		if err := s.mayRead(ctx, c.Tenant, rn.Agent, q.Key()); err != nil {
			return 0, nil, err
		}
	}
	// Sent again (an app's retry): the message the run holds, answered as
	// the first send was, and not counted again by the flood guard.
	if m, ok := rn.SteeredWith(body.DedupKey); ok {
		if m.Text != body.Text || m.Requester != q {
			return 0, nil, dedupConflict()
		}
		return http.StatusAccepted, s.viewRun(rn), nil
	}
	if q.Key() != "" {
		if err := s.flood(ctx, c.Tenant, rn.Agent, q); err != nil {
			return 0, nil, err
		}
	}
	next, _, err := run.SteerSaid(ctx, s.Runs, c.Tenant, rn.ID, body.Text, body.Said, body.DedupKey, q, s.now())
	switch {
	case errors.Is(err, run.ErrDedupConflict):
		return 0, nil, dedupConflict()
	case errors.Is(err, run.ErrTransition):
		return 0, nil, conflict("run_ended", "the run has ended, or was asked to stop: send the message as a new run")
	case errors.Is(err, run.ErrFull):
		return 0, nil, conflict("steering_full", "the run holds as many messages as it takes while it goes: wait for it to end, or stop it")
	case err != nil:
		return 0, nil, err
	}
	return http.StatusAccepted, s.viewRun(next), nil
}

// cancelPaused records the cancel on a paused run first, then withdraws
// every call KIFF holds for it, so an answer that comes later sends nothing.
// The cancel comes first because each withdrawal makes KIFF announce the
// hold invalidated, and the alert may continue the run before this returns:
// a paused run with Cancel set can only end CANCELLED. What became of each
// call is then recorded (the alerts record the same), and once the run is
// resolved it is handed to Background: it is claimed, collects the outcomes
// (a withdrawn call comes back refused; one KIFF had already sent, its
// result) and ends CANCELLED at its first checkpoint. If Background fails,
// the sweep continues it. A withdrawal that fails leaves the cancel
// recorded; repeating it withdraws the rest.
func (s *Server) cancelPaused(ctx context.Context, rn run.Run) (run.Run, error) {
	if onCardsOnly(rn) {
		return s.cancelOnCards(ctx, rn)
	}
	if s.Withdraw == nil {
		return run.Run{}, conflict("paused_run", "a paused run can't be cancelled here: nothing withdraws the calls KIFF holds")
	}
	for _, q := range rn.Requirements {
		if q.Exception == "" && q.Answered.IsZero() {
			return run.Run{}, conflict("paused_run", "a paused run can't be cancelled: KIFF holds a call it gave no ID to withdraw it by")
		}
	}
	if !rn.Cancel {
		var err error
		if rn, err = run.Change(ctx, s.Runs, rn, s.now(), func(n *run.Run) error { n.Cancel = true; return nil }); err != nil {
			return run.Run{}, err
		}
	}
	for _, q := range rn.Requirements {
		if q.Exception == "" {
			continue // a card, answered already: KIFF holds nothing for it
		}
		status, err := s.Withdraw(ctx, rn, q.Exception)
		if err != nil {
			return run.Run{}, fmt.Errorf("withdrawing held call %s: %w", q.CallID, err)
		}
		if status == "" {
			continue // KIFF holds nothing for this key to withdraw: its answer is KIFF's to send
		}
		if _, err := run.AnswerOwn(ctx, s.Runs, rn.Tenant, rn.ID, q.Exception, status, s.now()); err != nil {
			return run.Run{}, fmt.Errorf("recording held call %s withdrawn: %w", q.CallID, err)
		}
	}
	next, err := s.Runs.Get(ctx, rn.Tenant, rn.ID)
	if err != nil {
		return run.Run{}, err
	}
	if s.Background != nil && next.Status == run.Paused && resolved(next, s.now()) {
		if err := s.Background(context.WithoutCancel(ctx), next.Tenant, next.ID); err != nil && s.Log != nil {
			s.Log.ErrorContext(ctx, "continuing a cancelled paused run; the sweep will", "run", next.ID, logsafe.Attr(err))
		}
	}
	return next, nil
}

// onCardsOnly reports whether rn waits only on cards: every requirement it
// still waits on is a card the owner answers here, and KIFF holds nothing
// for it. A card has no exception to withdraw, so there is nothing to ask
// KIFF before the run ends.
func onCardsOnly(rn run.Run) bool {
	waits := false
	for _, q := range rn.Requirements {
		if !q.Answered.IsZero() {
			continue
		}
		if q.Kind != run.KindCard {
			return false
		}
		waits = true
	}
	return waits
}

// cancelOnCards ends a run paused only on cards. A card has nothing to
// withdraw, and no card is answered: the cancel is recorded, each card
// stops waiting now (its Expires, as a card that waited its CardWait out),
// and the run, resolved, is handed to Background, which ends it CANCELLED at
// its first checkpoint and ends its recording, as for a withdrawn hold. If
// Background fails, the sweep continues it the same way.
func (s *Server) cancelOnCards(ctx context.Context, rn run.Run) (run.Run, error) {
	at := s.now()
	next, err := run.Change(ctx, s.Runs, rn, at, func(n *run.Run) error {
		if n.Status != run.Paused || !onCardsOnly(*n) {
			return run.ErrConflict // changed meanwhile: read again
		}
		n.Cancel = true
		for i, q := range n.Requirements {
			if q.Answered.IsZero() && (q.Expires.IsZero() || q.Expires.After(at)) {
				n.Requirements[i].Expires = at
			}
		}
		return nil
	})
	if err != nil {
		return run.Run{}, err
	}
	if s.Background != nil && resolved(next, at) {
		if err := s.Background(context.WithoutCancel(ctx), next.Tenant, next.ID); err != nil && s.Log != nil {
			s.Log.ErrorContext(ctx, "continuing a cancelled run paused on cards; the sweep will", "run", next.ID, logsafe.Attr(err))
		}
	}
	return next, nil
}

// askKIFF records what KIFF answered on rn's held calls that no alert has
// reported yet, as the alert would (run.Answer), and returns the run as
// stored. The answer comes from KIFF, read with the agent's own key, never
// from the caller: a continue only asks sooner (kiff/tafs#206). A run still
// paused on a hold KIFF hasn't answered stays as it is.
func (s *Server) askKIFF(ctx context.Context, rn run.Run) (run.Run, error) {
	if s.Answers == nil {
		return rn, nil
	}
	answers, err := s.Answers(ctx, rn)
	if err != nil {
		if s.Log != nil {
			s.Log.ErrorContext(ctx, "asking KIFF for held calls' answers", "run", rn.ID, logsafe.Attr(err))
		}
		return run.Run{}, unavailable("KIFF couldn't be asked for the held calls' answers: try again, or wait for its alert")
	}
	return run.RecordAnswers(ctx, s.Runs, rn, answers, s.now())
}

// resolved reports whether every requirement of r is resolved.
func resolved(r run.Run, now time.Time) bool {
	for _, q := range r.Requirements {
		if !q.Resolved(now) {
			return false
		}
	}
	return true
}

// endedExpires is when a run the server ends may go: its agent's keep rules,
// as the Recorder applies them to its session (zero: kept until deleted).
// Every run the server ends gets it, so none outlives what the rules keep.
func (s *Server) endedExpires(ctx context.Context, r run.Run) (time.Time, error) {
	d, err := s.Agents.Get(ctx, r.Tenant, r.Agent)
	if err != nil {
		return time.Time{}, err
	}
	if keep := d.Keep.SessionRetention(); keep > 0 {
		return s.now().Add(keep), nil
	}
	return time.Time{}, nil
}

// startBody is what POST /agents/{id}/runs takes.
type startBody struct {
	Input string `json:"input"`
	// Attachments are files the requester attached for this message, by
	// id (kiff/tafs#209): theirs, uploaded, not sent before. With any, the
	// input may be empty.
	Attachments []string `json:"attachments,omitempty"`
	// Aside is what the person had open as they wrote (the page in front, from the tafs panel): read by the
	// run after its input, fenced as data; the page itself is never recorded (run.Run.Aside). Only a person's own chat
	// message carries one, with an input, at most MaxAside bytes.
	Aside string `json:"aside,omitempty"`
	// Said is the person's own words in Input as tafs cloud's masker leaves them (run.Run.Said): only what
	// they typed, masked, never what tafs cloud adds around it. Kept only on a member's run, and ignored on
	// any other; at most MaxSaid bytes.
	Said string `json:"said,omitempty"`
	// DeliverTo is the one address the person keeps for what they buy, as tafs cloud reads it from their settings
	// (run.Run.DeliverTo). Kept only on a member's run, and ignored on any other. KIFF reads the address on the Card it
	// goes on, and refuses one it can't take.
	DeliverTo *contract.CardAddress `json:"deliver_to,omitempty"`
	// OnePerson is whether the account is one person's own (run.Run.OnePerson): with a member's message alone.
	OnePerson bool `json:"one_person,omitempty"`
	// Answers is the card, by its id (the call that showed it), that the person's words answer: a question that a run no
	// one asked for put to them, as the thread drew it (answerNobodys). Empty for any other message.
	Answers string `json:"answers,omitempty"`
	// AsideTools names the only tools the run is offered while it reads Aside, by the name the model sees:
	// required with aside ([] is none), refused without one. The page can steer a call as any input can,
	// so the sender says which tools a page may lead to, and a sender that forgets is refused rather than
	// left with all of them.
	AsideTools []string `json:"aside_tools,omitempty"`
	// NoTools is a service turn in an existing session offered no tool at all, this run only
	// (run.Run.NoTools). It's a flag, not a list, so nothing can widen it to one tool.
	NoTools    bool   `json:"no_tools,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	Background bool   `json:"background,omitempty"`
	// Joins says that the caller knows an answer that joined (runView.Joined). A chat then has one run of its person at
	// work: their message goes into the one there is, or, where it can't, waits for it. Only a member's own message.
	Joins bool `json:"joins,omitempty"`
	// AI counts the run's cost toward its account's AI fair use, and refuses
	// to start it past the bound (kiff/tafs#193). Nil: not counted.
	AI *aiBody `json:"ai,omitempty"`
	// Notify announces the run when it ends or pauses, at a URL the server
	// allows (Server.NotifyURLs), with the caller's ref (kiff/tafs#206).
	Notify *run.Notify `json:"notify,omitempty"`
	// Requester is who asks (#219): a new session is theirs, and a named
	// one must be theirs or have no owner.
	Requester *run.Requester `json:"requester,omitempty"`
	// Chat "live" goes on in the requester's live chat: their latest chat,
	// if its last message is within Server.LiveChat, else a new one, which
	// follows on from that quiet chat (run.Run.Follows). Chat "handed" is a
	// task handed over from another chat, such as Coach's: it goes on in the
	// live chat as "live" does, and where that chat has gone quiet its new
	// one follows none, since the person didn't write on there. Either needs
	// a requester and no session_id. Empty: session_id, or a new one.
	Chat string `json:"chat,omitempty"`
	// RunGrant is the account's grant for a member's run: the requester
	// is the person KIFF signed it for (Server.ResolveGrant).
	RunGrant string `json:"run_grant,omitempty"`
	// Skills are the agent's skills the session loads ("name@version"),
	// named on its first run: each one the definition
	// names, or 400. Later, they are added to what the session holds, once.
	Skills []string `json:"skills,omitempty"`
	// Only limits the new session this run opens, for good (session.Only):
	// its tools by name, and with skills, its skills to the ones it names.
	// Only with no session_id and no chat: 400 otherwise.
	Only *session.Only `json:"only,omitempty"`
	// DedupKey names the request at its origin (a door message's id, or an
	// app's id for one message): one key starts one run of the agent,
	// however often it is sent, and a second send gets the first run
	// (RequestRunID). In the background, the run as JSON; streamed, the
	// first run's stream from its start (repeatStream).
	DedupKey string `json:"dedup_key,omitempty"`
	// Source is where the request came from ("email", "whatsapp"): the
	// run's Source. Only with DedupKey.
	Source string `json:"source,omitempty"`
	// Outcomes are what the run may answer its request with, 1 to
	// MaxOutcomes names (a door from another application's): the run holds
	// request_outcome, which accepts only these (tool/outcome), and keeps the
	// one it answered as its outcome.
	Outcomes []string `json:"outcomes,omitempty"`
}

// MaxOutcomes is the most outcomes a run may be started with.
const MaxOutcomes = 10

// outcomeName is one outcome's form: lowercase letters, digits and '_', a
// letter first, at most 40.
var outcomeName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// RequestRunID is the ID of the run a request with a dedup key starts: one
// per tenant, agent and key, apart from events' (EventRunID).
func RequestRunID(tenant, agent, key string) string {
	h := sha256.Sum256(fmt.Appendf(nil, "request|%d:%s|%d:%s|%d:%s", len(tenant), tenant, len(agent), agent, len(key), key))
	return hex.EncodeToString(h[:16])
}

// DefaultLiveChat is Server.LiveChat's default: a chat the requester wrote
// in within the last half hour is the one their next message goes on in.
const DefaultLiveChat = 30 * time.Minute

// The flood guard's defaults (Server.FloodMessages, FloodWindow): ten
// messages in ten minutes, per requester and agent.
const (
	DefaultFloodMessages = 10
	DefaultFloodWindow   = 10 * time.Minute
)

// floodScan is how many of the agent's latest runs the flood guard reads. On
// an agent busier than that, it counts only what it reads, and lets through
// rather than refuses; so it does for a message steered into a run older
// than those.
const floodScan = 100

// flood refuses a requester's message past their flood guard: their own
// messages to the agent in the window, never anyone else's (#219). A
// message is a run they started, or one they steered into a run. A door's
// sender is held back by the door's own caps, before the message gets
// here: refusing it here would only have the delivery tried again.
func (s *Server) flood(ctx context.Context, tenant, agent string, q run.Requester) error {
	if q.Kind == run.ByDoor {
		return nil
	}
	limit, window := s.FloodMessages, s.FloodWindow
	if limit <= 0 {
		limit = DefaultFloodMessages
	}
	if window <= 0 {
		window = DefaultFloodWindow
	}
	runs, err := s.Runs.List(ctx, tenant, agent, floodScan)
	if err != nil {
		return err
	}
	since, n := s.now().Add(-window), 0
	for _, r := range runs {
		// An older run may hold a message steered in the window: read on.
		if r.Trigger == run.ByOwner && r.Requester == q && !r.Created.Before(since) {
			n++
		}
		for _, m := range r.Steering {
			if m.Requester == q && !m.At.Before(since) {
				n++
			}
		}
	}
	if n >= limit {
		return floodError{n: limit, window: window}
	}
	return nil
}

// liveChats is how many of a requester's latest sessions liveChat reads to
// find their latest chat among their trials and the sessions with no owner.
const liveChats = 20

// liveChat is the requester's live chat with the agent (#219): their
// latest chat, if its last message is recent enough; else empty, and the
// message starts a new one. Only a chat the requester owns is theirs: never
// another person's, nor one from before owners.
//
// quiet is their latest chat when it has gone quiet: the new one follows on
// from it (run.Run.Follows), so the agent reads its last turns, since the
// person sees one chat. A chat they put away (archived) is never followed.
func (s *Server) liveChat(ctx context.Context, tenant, agent string, q run.Requester) (live, quiet string, err error) {
	list, err := s.Sessions.ListOwned(ctx, tenant, agent, q.Key(), liveChats)
	if err != nil {
		return "", "", err
	}
	window := s.LiveChat
	if window <= 0 {
		window = DefaultLiveChat
	}
	for _, sess := range list {
		// A limited session (session.Only) is its own way in: a live message
		// never goes on in one, whatever came last.
		if sess.Owner != q.Key() || sess.Kind != session.KindChat || sess.Only != nil {
			continue
		}
		if sess.Archived {
			return "", "", nil // they put it away: a new chat, on its own
		}
		if s.now().Sub(sess.Updated) < window {
			return sess.ID, "", nil
		}
		return "", sess.ID, nil // their latest chat has gone quiet
	}
	return "", "", nil
}

// notify checks where a run asks to be announced (kiff/tafs#206): a URL the
// server allows, exactly, and a ref no one guesses. Nil is nowhere.
func (s *Server) notify(n *run.Notify) (run.Notify, error) {
	if n == nil {
		return run.Notify{}, nil
	}
	if !slices.Contains(s.NotifyURLs, n.URL) {
		return run.Notify{}, bad("notify.url is not one this server announces runs to")
	}
	if len(n.Ref) < MinRef || len(n.Ref) > MaxRef {
		return run.Notify{}, bad("notify.ref is %d to %d bytes", MinRef, MaxRef)
	}
	return *n, nil
}

// MaxRef bounds a notify ref; MinRef keeps it a value no one guesses.
const (
	MinRef = 16
	MaxRef = 128
)

// aiBody names the billing period a chat counts toward and its bound, in
// micro US dollars; 0 is no bound, the run is only counted.
type aiBody struct {
	Period string `json:"period"`
	Bound  int64  `json:"bound_micro_usd"`
}

// MaxPeriod bounds a billing period's name.
const MaxPeriod = 64

// The stream a run's start and resume share, as server-sent events:
//
//	event: run    the run as stored, once, first (start and continue only)
//	event: event  one recorded session event of the run, its id the event's
//	              Seq: the cursor resume?after= takes
//	event: delta  what the agent does as it does it (an agent.Event): text as
//	              it is written, a summary of its thinking when its definition
//	              shows it, tool calls as they are made, an owner's
//	              message as the run takes it (POST …/messages). No id: it is for
//	              showing, and the recorded events carry what is kept. Start
//	              and continue only, in the foreground
//	event: end    the run as stored at its stop; its status is empty when
//	              the run couldn't be read back, and the client reads it
//
// A client that loses the stream resumes after the last id it saw: the run's
// recorded events come again from there, none twice.

// startRun starts a run of the agent: streamed as SSE, or in the background,
// answering 202 once it is stored PENDING.
func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	c, err := s.caller(w, r)
	if err != nil {
		return
	}
	ctx := r.Context()
	var body startBody
	if err := decode(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	if (body.Input == "" && len(body.Attachments) == 0) || len(body.Input) > MaxInput {
		s.fail(w, r, bad("the input is 1 to %d bytes, or empty with attachments", MaxInput))
		return
	}
	if body.Background && s.Background == nil {
		s.fail(w, r, unavailable("this server doesn't run runs in the background"))
		return
	}
	switch {
	case body.DedupKey == "" && body.Source != "":
		s.fail(w, r, bad("source goes with a dedup_key"))
		return
	case body.DedupKey == "":
	case len(body.DedupKey) > MaxEventKey:
		s.fail(w, r, bad("dedup_key is 1 to %d bytes", MaxEventKey))
		return
	case body.Source != "" && !sourceName(body.Source):
		s.fail(w, r, bad("the source is 1 to %d of a-z, 0-9, '.', '_' and '-'", MaxEventSource))
		return
	}
	if len(body.Outcomes) > MaxOutcomes || slices.ContainsFunc(body.Outcomes, func(o string) bool { return !outcomeName.MatchString(o) }) ||
		len(slices.Compact(slices.Sorted(slices.Values(body.Outcomes)))) != len(body.Outcomes) {
		s.fail(w, r, bad("outcomes are 1 to %d different names of a-z, 0-9 and '_', a letter first", MaxOutcomes))
		return
	}
	var q run.Requester
	if body.Requester != nil {
		if q = *body.Requester; !q.Valid() {
			s.fail(w, r, bad("requester is {kind: member, door, manager or agent; id}"))
			return
		}
	}
	grant := strings.TrimSpace(body.RunGrant)
	if q, err = s.granted(r.Context(), c.Tenant, r.PathValue("id"), q, grant); err != nil {
		s.fail(w, r, err)
		return
	}
	// A turn offered no tool is a service's, in a session that exists, and nothing else rides on it.
	if body.NoTools && (body.SessionID == "" || q.Key() != "" || body.Aside != "" || body.Only != nil || len(body.Attachments) > 0 || body.Chat != "" || body.Input == "") {
		s.fail(w, r, bad("no_tools is a service turn in an existing session: a session_id and an input, as=service, and no aside, attachments, only or chat"))
		return
	}
	switch body.Chat {
	case "":
	case "live", "handed":
		if q.Key() == "" || body.SessionID != "" {
			s.fail(w, r, bad(`chat %q needs a requester, and no session_id`, body.Chat))
			return
		}
	default:
		s.fail(w, r, bad(`chat is "live", "handed", or left out`))
		return
	}
	if body.Only != nil {
		// A limit opens its session: never one that exists, whose runs had more.
		if body.SessionID != "" || body.Chat != "" {
			s.fail(w, r, bad("only opens a new session: no session_id, and no chat"))
			return
		}
		if err := body.Only.Check(); err != nil {
			s.fail(w, r, bad("%s", strings.TrimPrefix(err.Error(), "session: ")))
			return
		}
	}
	id := r.PathValue("id")
	if _, err := s.Agents.Get(ctx, c.Tenant, id); err != nil {
		s.fail(w, r, err)
		return
	}
	if body.DedupKey != "" && !body.Background {
		// Streamed and sent before (an app sending again after a stream that
		// failed before its answer): never a second run. The first run's
		// stream, from its start, as it was or as it goes on.
		switch rn, err := s.Runs.Get(ctx, c.Tenant, RequestRunID(c.Tenant, id, body.DedupKey)); {
		case err == nil:
			s.repeatStream(w, r, c, rn, body.Input, q)
			return
		case !errors.Is(err, run.ErrNotFound):
			s.fail(w, r, err)
			return
		}
	}
	if body.DedupKey != "" {
		// Sent before: the run it started, never a second one (its calls'
		// operation IDs are that run's). One still PENDING, whose hand-off
		// may have failed, is handed on once more: it's claimed once.
		switch rn, err := s.Runs.Get(ctx, c.Tenant, RequestRunID(c.Tenant, id, body.DedupKey)); {
		case err == nil && rn.Status == run.Pending && rn.After != "":
			// Queued behind the thread's run: the sweep starts it, not a resend.
			writeJSON(w, http.StatusAccepted, s.viewRun(rn))
			return
		case err == nil && rn.Status == run.Pending:
			if err := s.toBackground(ctx, rn); err != nil {
				s.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusAccepted, s.viewRun(rn))
			return
		case err == nil:
			writeJSON(w, http.StatusOK, s.viewRun(rn))
			return
		case !errors.Is(err, run.ErrNotFound):
			s.fail(w, r, err)
			return
		}
	}
	if body.DedupKey != "" && body.SessionID != "" && q.Kind == run.ByMember && len(body.Attachments) == 0 {
		// Sent again after it answered a waiting card in the owner's words
		// (wroteInstead): that answer, never a second message or run.
		rn, card, ok, err := s.wroteBefore(ctx, c.Tenant, id, body.SessionID, body.DedupKey)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !ok && body.Joins {
			// Or after it went into the run at work then, though another has come since (inChat).
			if rn, ok, err = s.joinedBefore(ctx, c.Tenant, id, body.SessionID, body.DedupKey, body.Input, q); err != nil {
				s.fail(w, r, err)
				return
			}
			if ok {
				s.answerJoined(w, r, c, rn, body.Background)
				return
			}
		}
		if ok {
			var was show.Answered
			_ = json.Unmarshal(card.Result, &was)
			switch {
			case was.Wrote != body.Input || !own(rn, q):
				s.fail(w, r, dedupConflict())
			case body.Background:
				writeJSON(w, http.StatusAccepted, s.viewRun(rn))
			default:
				sse := newStream(w)
				sse.send("run", s.viewRun(rn))
				s.follow(r, sse, c, rn, 0)
			}
			return
		}
	}
	if body.Answers != "" {
		// A person's line that answers the question a run no one asked for put to them: a path of its own, which answers that
		// one card or refuses, and never starts a run.
		s.answerNobodys(w, r, c, id, q, body)
		return
	}
	if body.SessionID != "" && q.Key() == "" {
		// Going on in a session with no person: only as the service, by name.
		if err := asService(r); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if q.Key() != "" {
		if err := notBoth(r); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if body.SessionID != "" {
		// A session is one agent's thread, and an owned one its owner's:
		// another agent's, or another person's, is not found. The one turn
		// the service may say in a person's chat is one offered no tool
		// (no_tools): it can say a line there, and act on nothing.
		sess, _, err := s.Sessions.Read(ctx, c.Tenant, body.SessionID)
		if err == nil && (sess.Agent != id || !(sess.ContinuedBy(q.Key()) || body.NoTools)) {
			err = session.ErrNotFound
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if q.Key() != "" {
		if err := s.flood(ctx, c.Tenant, id, q); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	var follows string // the requester's chat that went quiet, which a new live one follows on from
	if body.Chat == "live" || body.Chat == "handed" {
		live, quiet, err := s.liveChat(ctx, c.Tenant, id, q)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		body.SessionID = live
		if body.Chat == "live" {
			follows = quiet // a handed task starts from what it's handed: the quiet chat's turns were never its person's next words
		}
	}
	if len(body.Attachments) > 0 && q.Kind != run.ByMember {
		s.fail(w, r, bad("only a person's own chat message carries attachments: a door's never does"))
		return
	}
	switch {
	case body.Aside == "" && body.AsideTools != nil:
		s.fail(w, r, bad("aside_tools goes with aside, and only with it"))
		return
	case body.Aside == "":
	case body.AsideTools == nil:
		s.fail(w, r, bad("aside needs aside_tools: the tools the run may use while it reads the page ([] is none)"))
		return
	case checkAsideTools(body.AsideTools) != nil:
		s.fail(w, r, bad("%v", checkAsideTools(body.AsideTools)))
		return
	case q.Kind != run.ByMember:
		s.fail(w, r, bad("only a person's own chat message carries what they had open: a door's never does"))
		return
	case body.Input == "" || len(body.Aside) > MaxAside:
		s.fail(w, r, bad("what the person had open goes with their words, at most %d bytes of text", MaxAside))
		return
	}
	// The owner writing while a card of theirs waits in the chat answers it
	// in their words, and that run goes on: typing still works, and no
	// second line of thought starts beside the one waiting. Only their own
	// message does: a door's, or one with files, starts a run as before.
	// A message that answers a card this way goes on in the run that waits, with the person's words alone:
	// what they had open (Aside) isn't read there, and nothing of it is kept.
	if body.SessionID != "" && q.Kind == run.ByMember && len(body.Attachments) == 0 {
		if done := s.wroteInstead(w, r, c, body.SessionID, q, body.Input, body.DedupKey, body.Background); done {
			return
		}
	}
	if len(body.Said) > MaxSaid {
		s.fail(w, r, bad("said is at most %d bytes", MaxSaid))
		return
	}
	st := Start{Tenant: c.Tenant, Agent: id, Session: body.SessionID, Trigger: run.ByOwner, Input: body.Input, Requester: q, Grant: grant,
		Attachments: body.Attachments, Aside: body.Aside, AsideTools: body.AsideTools, NoTools: body.NoTools, Source: body.Source, Skills: body.Skills, Only: body.Only, Outcomes: body.Outcomes, Follows: follows}
	if q.Kind == run.ByMember {
		// A door's, a manager's or another agent's run has no words that count as the person's: a said sent
		// with one is ignored.
		st.Said, st.DeliverTo = body.Said, body.DeliverTo
		st.OnePerson = body.OnePerson
	}
	if len(st.Skills) > 0 {
		// The session's skills are the definition's, by name and version:
		// any other is refused here, before anything is stored.
		d, err := s.Agents.Get(ctx, c.Tenant, id)
		if err == nil {
			err = d.CheckSessionSkills(st.Skills)
		}
		// Going on in a session: no named-only skill, and none at all for a
		// session limited to its own (409), as the runner refuses them too.
		if err == nil && st.Session != "" {
			var sess session.Session
			if sess, _, err = s.Sessions.Read(ctx, c.Tenant, st.Session); err == nil {
				err = d.CheckAddSkills(sess.Skills, st.Skills, sess.Only != nil && sess.Only.Skills)
			}
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if body.DedupKey != "" {
		st.ID = RequestRunID(c.Tenant, id, body.DedupKey)
	}
	// A chat's AI bound (body.AI) is no more: KIFF's balance is asked as the
	// run starts. A tafs cloud from before still sends it, and it's ignored.
	if st.Notify, err = s.notify(body.Notify); err != nil {
		s.fail(w, r, err)
		return
	}
	// One run at a time per door thread: a door's message to a session whose
	// door run is still at work waits for it, and they run in the order they
	// came. A person's own message goes into their run at work (inChat).
	if body.SessionID != "" && q.Kind != run.ByMember && body.Source != "" {
		if st.After, err = s.threadAtWork(ctx, c.Tenant, body.SessionID, body.Source); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	var rn run.Run
	if body.Joins && q.Kind == run.ByMember {
		var joined bool
		if rn, joined, err = s.inChat(ctx, st, body.DedupKey); joined {
			s.answerJoined(w, r, c, rn, body.Background)
			return
		}
	} else {
		rn, err = s.start(ctx, st)
	}
	if errors.Is(err, run.ErrExists) && !body.Background {
		// Sent twice at once, streamed: the other send started it.
		s.repeatStream(w, r, c, rn, body.Input, q)
		return
	}
	if errors.Is(err, run.ErrExists) {
		// Sent twice at once: the other send started it.
		writeJSON(w, http.StatusOK, s.viewRun(rn))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rn.After != "" && body.Joins && !body.Background {
		sse := newStream(w)
		sse.send("run", s.viewRun(rn))
		s.follow(r, sse, c, rn, 0)
		return
	}
	if rn.After != "" {
		// Queued: the sweep starts it once the run before it is done.
		writeJSON(w, http.StatusAccepted, s.viewRun(rn))
		return
	}
	if body.Background {
		if err := s.toBackground(ctx, rn); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, s.viewRun(rn))
		return
	}
	s.execute(w, r, c, rn, 0)
}

// continueBody is what POST /agents/{id}/runs/{run_id}/continue takes, if
// anything.
type continueBody struct {
	Background bool `json:"background,omitempty"`
}

// continueRun continues a PAUSED run whose held calls KIFF has resolved:
// streamed as SSE, or in the background, answering 202. Any other run is a
// conflict: one not paused (it went on, or ended; read it), or one that
// still waits for KIFF. The run is claimed once, so a continue that races an
// alert's or the sweep's executes it once, and the other gets the run as
// stored.
func (s *Server) continueRun(w http.ResponseWriter, r *http.Request) {
	c, err := s.caller(w, r)
	if err != nil {
		return
	}
	ctx := r.Context()
	var body continueBody
	if r.ContentLength != 0 {
		if err := decode(r, &body); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if body.Background && s.Background == nil {
		s.fail(w, r, unavailable("this server doesn't run runs in the background"))
		return
	}
	rn, err := s.agentRun(ctx, c, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rn.Status != run.Paused {
		s.fail(w, r, conflict("not_paused", "the run isn't paused: read it"))
		return
	}
	if !resolved(rn, s.now()) {
		if rn, err = s.askKIFF(ctx, rn); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if !resolved(rn, s.now()) {
		s.fail(w, r, conflict("waiting_for_kiff", "the run still waits for KIFF to resolve its held calls"))
		return
	}
	s.goOn(w, r, c, rn, body.Background)
}

// goOn continues rn, a PAUSED run whose requirements have all resolved:
// streamed as SSE, or in the background, answering 202.
func (s *Server) goOn(w http.ResponseWriter, r *http.Request, c Caller, rn run.Run, background bool) {
	ctx := r.Context()
	// Continued, the run is active again. The sweep would continue it too,
	// uncapped: a 429 here only asks the caller not to add one more now.
	if err := s.room(ctx, c.Tenant); err != nil {
		s.fail(w, r, err)
		return
	}
	if background {
		// A failed hand-off leaves the run paused; the sweep continues it.
		if err := s.Background(ctx, rn.Tenant, rn.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, s.viewRun(rn))
		return
	}
	// The stream carries what the run records from here on: what it
	// recorded before it paused, the caller has (resume?after=0 replays it).
	st, err := s.Sessions.State(ctx, c.Tenant, rn.Session, rn.ID)
	if err != nil && !errors.Is(err, session.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	s.execute(w, r, c, rn, st.Seq)
}

// answerBody is what POST /agents/{id}/runs/{run_id}/cards/{card}/answer
// takes: the answer, in the card's type's shape (show.Answer), who answers,
// and whether the run goes on in the background. Who answers is the person
// whose run it is (Requester), or, for a card a service answers
// (show.ByService), that service by name (AnsweredBy), never both. A taf's
// question (show.AskOwner) also names the session the answer is sent from
// (SessionID): only the run's own, where it waits.
type answerBody struct {
	Answer     json.RawMessage `json:"answer"`
	Requester  *run.Requester  `json:"requester,omitempty"`
	AnsweredBy string          `json:"answered_by,omitempty"`
	SessionID  string          `json:"session_id,omitempty"`
	Background bool            `json:"background,omitempty"`
}

// servicePattern is a service's name as an answer names it.
var servicePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9 ._-]{0,63}$`)

// answerCard answers a card the run showed and waits on (tool.StateAwaiting,
// run.KindCard), as data: checked against the card, recorded on the run, and
// the call's result when the run goes on, never text in the chat. Only the
// person whose run it is answers, from their own app: a door's message or a
// tool's result never does. Once nothing else holds the run, it goes on, as
// continueRun does; until then, 202 with the run.
func (s *Server) answerCard(w http.ResponseWriter, r *http.Request) {
	c, err := s.caller(w, r)
	if err != nil {
		return
	}
	ctx := r.Context()
	var body answerBody
	if err := decode(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	if body.Background && s.Background == nil {
		s.fail(w, r, unavailable("this server doesn't run runs in the background"))
		return
	}
	service := body.AnsweredBy != ""
	var q run.Requester
	switch {
	case service && body.Requester != nil:
		s.fail(w, r, bad("a card is answered by the person (requester) or by a service (answered_by), not both"))
		return
	case service && !servicePattern.MatchString(body.AnsweredBy):
		s.fail(w, r, bad("answered_by is the service's name: 1 to 64 of a-z 0-9, space . _ -"))
		return
	case !service:
		var err error
		if q, err = requesterOf(body.Requester); err != nil {
			s.fail(w, r, err)
			return
		}
		if q.Kind != run.ByMember {
			s.fail(w, r, bad("a card is answered by the person whose run it is: requester {kind: member, id}"))
			return
		}
	}
	if err := notBoth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	rn, err := s.agentRun(ctx, c, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !service {
		if !own(rn, q) {
			s.fail(w, r, run.ErrNotFound) // another person's run
			return
		}
		if err := s.mayRead(ctx, c.Tenant, rn.Agent, q.Key()); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	card, ok := openCard(rn, r.PathValue("card"), s.now())
	if !ok {
		s.fail(w, r, conflict("card_not_waiting", "no card of this run waits for an answer by that id: it was answered, it stopped waiting, or the run went on"))
		return
	}
	shown, err := show.Parse(card.Input)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The owner never answers in a service's place, nor a service in theirs:
	// what the run and the Record say about who answered stays true.
	if err := show.TakesFrom(shown, body.Answer, service); err != nil {
		s.fail(w, r, bad("%s", err.Error()))
		return
	}
	// A taf's question is answered from the chat it waits in, by the person
	// the run acts for: an answer from another session, theirs too, isn't
	// one, and nothing is recorded.
	if shown.Type == show.AskOwner && body.SessionID != rn.Session {
		s.fail(w, r, conflict("other_session", "this question waits in another chat: it's answered there"))
		return
	}
	answered, err := show.Answer(shown, body.Answer)
	if err != nil {
		s.fail(w, r, bad("%s", err.Error()))
		return
	}
	answered.AnsweredBy = body.AnsweredBy
	if service {
		answered.Plan = s.planLeft(ctx, c.Tenant, rn)
	}
	result, _ := json.Marshal(answered)
	next, err := run.AnswerCard(ctx, s.Runs, c.Tenant, rn.ID, card.CallID, result, s.now())
	switch {
	case errors.Is(err, run.ErrNotOpen):
		s.fail(w, r, conflict("card_not_waiting", "the card was answered meanwhile, or the run went on: read it"))
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	// A card that stood, answered while its run answers its person's message, is read once that turn ends: the run is
	// at work, and goes on from it.
	if next.Status != run.Paused || !resolved(next, s.now()) {
		writeJSON(w, http.StatusAccepted, s.viewRun(next)) // it waits for KIFF, or another card, too
		return
	}
	s.goOn(w, r, c, next, body.Background)
}

// planLeft says which steps of the plan shown last in rn's chat aren't finished (show.Unfinished). A chat that can't be read
// says nothing: the result is answered all the same.
func (s *Server) planLeft(ctx context.Context, tenant string, rn run.Run) string {
	_, events, err := s.Sessions.Read(ctx, tenant, rn.Session)
	if err != nil {
		if s.Log != nil {
			s.Log.WarnContext(ctx, "plan not read for a result", "run", rn.ID, logsafe.Attr(err))
		}
		return ""
	}
	for _, e := range slices.Backward(events) {
		var c struct {
			Type string `json:"type"`
		}
		if e.Kind == session.Component && json.Unmarshal(e.Body, &c) == nil && c.Type == "steps" {
			return show.Unfinished(e.Body)
		}
	}
	return ""
}

// requesterAccess answers what the person who asked for the run may do now,
// as KIFF says when asked with the agent's own key, nothing kept: what a
// service checks before it acts for them (a result's hand-over). cards_manage
// is left out when KIFF didn't say. A run no member asked for has no one to
// ask about (409 no_requester); KIFF not answering is 502 kiff_unanswered.
func (s *Server) requesterAccess(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	rn, err := s.agentRun(ctx, c, r)
	if err != nil {
		return 0, nil, err
	}
	if rn.Requester.Kind != run.ByMember {
		return 0, nil, conflict("no_requester", "no person asked for this run: there is no one whose rights to check")
	}
	if s.AccessNow == nil {
		return 0, nil, kiffUnanswered{"this server doesn't ask KIFF"}
	}
	a, err := s.AccessNow(ctx, c.Tenant, rn.Agent, rn.Requester.ID)
	if err != nil {
		if s.Log != nil {
			s.Log.WarnContext(ctx, "requester access unanswered", "run", rn.ID, logsafe.Attr(err))
		}
		return 0, nil, kiffUnanswered{"KIFF didn't say what this person may do now"}
	}
	out := map[string]any{"requester": rn.Requester, "use": a.Use}
	if a.CardsManage != nil {
		out["cards_manage"] = *a.CardsManage
	}
	return http.StatusOK, out, nil
}

// openCard is rn's card shown with id that still waits for an answer.
func openCard(rn run.Run, id string, now time.Time) (run.Requirement, bool) {
	if rn.Status != run.Paused && rn.Status != run.Running {
		return run.Requirement{}, false
	}
	for _, q := range rn.Requirements {
		// While the run is at work, only a card that stands for its person's message waits: it's answered as before.
		if !q.Card() || q.Resolved(now) || rn.Status == run.Running && !q.Stands(now) {
			continue
		}
		var c struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(q.Input, &c) == nil && c.ID == id {
			return q, true
		}
	}
	return run.Requirement{}, false
}

// execute runs rn in this invocation, streamed to the caller as SSE: the run
// first, then what it does and the events it records after Seq after, then
// where it stopped.
func (s *Server) execute(w http.ResponseWriter, r *http.Request, c Caller, rn run.Run, after int64) {
	ctx := r.Context()
	sse := newStream(w)
	sse.send("run", s.viewRun(rn))
	f := &follower{s: s, sse: sse, tenant: c.Tenant, rn: rn, after: after}
	// The run's recorded events follow while it executes; the follower is
	// this request's, and ends before the stream does.
	done := make(chan struct{})
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		tick := time.NewTicker(followEvery)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				// The client went away: nothing more to send it. The run
				// carries on, and the client can resume from its cursor.
				return
			case <-tick.C:
				if sse.gone() {
					return // a write failed: the client went away
				}
				if err := f.catchUp(ctx); err != nil {
					s.logError(r, "following a run", err)
				}
			}
		}
	}()
	// The run is the invocation's, not the client's: a client that goes away
	// doesn't stop it. Its context keeps the invocation's deadline, which the
	// Runner's lease needs.
	runCtx := context.WithoutCancel(ctx)
	if dl, ok := ctx.Deadline(); ok {
		var cancelRun context.CancelFunc
		runCtx, cancelRun = context.WithDeadline(runCtx, dl)
		defer cancelRun()
	}
	end, err := s.Runner.Execute(runCtx, c.Tenant, rn.ID, func(e agent.Event) { sse.send("delta", e) })
	close(done)
	<-followed
	switch {
	case errors.Is(err, run.ErrConflict), errors.Is(err, run.ErrTransition), errors.Is(err, run.ErrNotReady):
		// Another invocation claimed the run first (an alert's, the
		// sweep's): expected, and the end below is the run as stored.
		if s.Log != nil {
			s.Log.InfoContext(ctx, "the run was claimed elsewhere", "run", rn.ID, logsafe.Attr(err))
		}
	case err != nil:
		s.logError(r, "run failed", err)
	}
	if err != nil {
		if got, gerr := s.Runs.Get(context.WithoutCancel(ctx), c.Tenant, rn.ID); gerr == nil {
			end = got
		} else {
			end.Status = "" // unknown: the client reads the run
		}
	}
	if ctx.Err() != nil || sse.gone() {
		return // nobody is left to read the rest
	}
	if err := f.catchUp(ctx); err != nil { // what was recorded since the last look
		s.logError(r, "following a run", err)
	}
	sse.send("end", s.viewRun(end))
}

// resumeRun picks a run's stream back up: its recorded events after the index
// the client last saw, then the rest as the run goes on, until it stops.
func (s *Server) resumeRun(w http.ResponseWriter, r *http.Request) {
	c, err := s.caller(w, r)
	if err != nil {
		return
	}
	ctx := r.Context()
	after := int64(0)
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			s.fail(w, r, bad("after is an event index, 0 or more"))
			return
		}
		after = n
	}
	q, err := readerOf(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rn, err := s.agentRun(ctx, c, r)
	if err == nil && !readBy(rn, q) {
		err = run.ErrNotFound // another person's run
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.follow(r, newStream(w), c, rn, after)
}

// repeatStream answers a streamed start sent again with the same dedup key:
// the run that key started, streamed from its start as a start's is (the run,
// its recorded events, the end), and never a second run. The same key with
// another input or requester is a client's mistake, refused with 409: it is
// never taken as the first message. A run no invocation has claimed yet (the
// first send went away before it began) is executed here; one at work is
// followed as it goes on, and one that has stopped is replayed to its end.
func (s *Server) repeatStream(w http.ResponseWriter, r *http.Request, c Caller, rn run.Run, input string, q run.Requester) {
	if rn.Input != input || rn.Requester.Key() != q.Key() {
		s.fail(w, r, dedupConflict())
		return
	}
	if rn.Status == run.Pending && rn.After == "" {
		s.execute(w, r, c, rn, 0)
		return
	}
	sse := newStream(w)
	sse.send("run", s.viewRun(rn))
	s.follow(r, sse, c, rn, 0)
}

// dedupConflict refuses a message whose dedup_key already names another one.
func dedupConflict() error {
	return conflict("dedup_key_conflict", "this dedup_key already names another message or requester")
}

// wroteBefore is the run whose card the requester already answered by
// writing, in the session, with this dedup_key: found among the agent's
// latest runs, as the flood guard reads them. ok is false if there is none.
func (s *Server) wroteBefore(ctx context.Context, tenant, agent, sessionID, key string) (run.Run, run.Requirement, bool, error) {
	runs, err := s.Runs.List(ctx, tenant, agent, floodScan)
	if err != nil {
		return run.Run{}, run.Requirement{}, false, err
	}
	for _, rn := range runs {
		if rn.Session != sessionID {
			continue
		}
		for _, q := range rn.Requirements {
			if q.Card() && q.Key == key {
				return rn, q, true, nil
			}
		}
	}
	return run.Run{}, run.Requirement{}, false, nil
}

// follow sends a run's recorded events after the index after, then the rest
// as the run goes on, until it stops, and then the end.
func (s *Server) follow(r *http.Request, sse *stream, c Caller, rn run.Run, after int64) {
	ctx := r.Context()
	f := &follower{s: s, sse: sse, tenant: c.Tenant, rn: rn, after: after}
	tick := time.NewTicker(followEvery)
	defer tick.Stop()
	handedOff := time.Now().Add(handOffWait) // a wait in real time, not the run's clock
	var err error
	for {
		if err := f.catchUp(ctx); err != nil {
			s.logError(r, "resume", err)
			return
		}
		// A paused run whose cards and holds are all answered is about to go
		// on: it stays paused until the invocation it was handed to claims
		// it. Ending there would end the stream before the run's answer.
		goingOn := rn.Status == run.Paused && len(rn.Requirements) > 0 && resolved(rn, s.now()) && time.Now().Before(handedOff)
		if rn.Status.Final() || rn.Status == run.Paused && !goingOn {
			f.sse.send("end", s.viewRun(rn))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if rn, err = s.Runs.Get(ctx, c.Tenant, rn.ID); err != nil {
			s.logError(r, "resume", err)
			return
		}
	}
}

// follower sends a run's recorded events as they are recorded, each once.
type follower struct {
	s      *Server
	sse    *stream
	tenant string
	rn     run.Run
	after  int64 // the last Seq sent
}

// catchUp sends what the run recorded since the last Seq sent. It reads the
// events only when the run's Seq has moved, so looking is one cheap read.
func (f *follower) catchUp(ctx context.Context) error {
	st, err := f.s.Sessions.State(ctx, f.tenant, f.rn.Session, f.rn.ID)
	if errors.Is(err, session.ErrNotFound) {
		return nil // nothing recorded yet
	}
	if err != nil || st.Seq <= f.after {
		return err
	}
	_, events, err := f.s.Sessions.ReadRun(ctx, f.tenant, f.rn.Session, f.rn.ID)
	if err != nil {
		return err
	}
	for _, e := range events {
		if e.Seq > f.after {
			if !session.RunnerOnly(e.Kind) {
				f.sse.event("event", strconv.FormatInt(e.Seq, 10), e)
			}
			f.after = e.Seq
		}
	}
	return nil
}

// caller verifies the request's caller for a route that writes its own
// response, writing the refusal if it isn't.
func (s *Server) caller(w http.ResponseWriter, r *http.Request) (Caller, error) {
	c, err := s.Auth(r)
	if err == nil && c.Tenant == "" {
		err = ErrUnauthorized
	}
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrUnauthorized, err)
		s.fail(w, r, err)
		return Caller{}, err
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	return c, nil
}

func (s *Server) logError(r *http.Request, msg string, err error) {
	if s.Log != nil {
		s.Log.ErrorContext(r.Context(), msg, "method", r.Method, "path", r.URL.Path, logsafe.Attr(err))
	}
}

// stream writes server-sent events. The run's own goroutines and the
// follower write to it, so each event is written whole, one at a time. It
// remembers a failed write: the client went away, on any server, even where
// the request's context isn't cancelled for it (a Lambda function URL).
type stream struct {
	mu     sync.Mutex
	w      http.ResponseWriter
	f      http.Flusher
	broken bool
}

// gone reports whether a write failed: nobody is left to read.
func (s *stream) gone() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.broken
}

func newStream(w http.ResponseWriter) *stream {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	f, _ := w.(http.Flusher)
	return &stream{w: w, f: f}
}

func (s *stream) send(name string, v any) { s.event(name, "", v) }

// event writes one event: its name, its id when given, and v as one line of
// JSON (JSON has no raw newlines, so it is always one data line).
func (s *stream) event(name, id string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(map[string]string{"error": "the event could not be written"})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return
	}
	var werr error // the write's, apart from the encoding's: an event that
	// couldn't be encoded is still sent, as its fallback
	if id != "" {
		_, werr = fmt.Fprintf(s.w, "id: %s\n", id)
	}
	if werr == nil {
		_, werr = fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, b)
	}
	if werr != nil {
		s.broken = true
		return
	}
	if s.f != nil {
		s.f.Flush()
	}
}

// toBackground has another invocation execute rn. If it can't, nothing will
// claim the run: it is ended now, ERROR, rather than left to the sweep.
func (s *Server) toBackground(ctx context.Context, rn run.Run) error {
	err := s.Background(ctx, rn.Tenant, rn.ID)
	if err == nil {
		return nil
	}
	expires, eerr := s.endedExpires(ctx, rn)
	if _, cerr := run.Change(ctx, s.Runs, rn, s.now(), func(n *run.Run) error {
		// Worded by tafs cloud by its exact text, as runner's Failed* are.
		n.Status, n.Error, n.Expires = run.Error, "it could not be started in the background", expires
		return nil
	}); cerr != nil || eerr != nil {
		err = errors.Join(err, eerr, cerr)
	}
	return err
}

// triggerSchedule fires a schedule now, by hand: an ordinary run of its agent
// with its input, tagged with the schedule like any firing, executed in the
// background. It answers 202 with the run. The schedule needn't be on. With a
// key, a firing asked for again starts nothing: 200 with the run it started,
// or 202 again if that run is still PENDING and is handed on once more.
func (s *Server) triggerSchedule(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	if s.Background == nil {
		return 0, nil, unavailable("this server doesn't run runs in the background")
	}
	var body triggerBody
	if r.ContentLength != 0 { // no body is a plain firing
		if err := decode(r, &body); err != nil {
			return 0, nil, err
		}
	}
	if len(body.Key) > MaxEventKey {
		return 0, nil, bad("the key is at most %d bytes", MaxEventKey)
	}
	notify, err := s.notify(body.Notify)
	if err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	sc, err := s.Schedules.Store.Get(ctx, c.Tenant, id)
	if err != nil {
		return 0, nil, err
	}
	var runID string
	if body.Key != "" {
		runID = TriggerRunID(c.Tenant, id, body.Key)
		// Asked for again: the run it started, before the check reads anything.
		switch rn, err := s.Runs.Get(ctx, c.Tenant, runID); {
		case err == nil:
			return s.handOn(ctx, rn)
		case !errors.Is(err, run.ErrNotFound):
			return 0, nil, err
		}
	}
	if len(sc.Checks) > 0 && s.Schedules.Probe != nil {
		// A schedule that checks first is fired as any firing: the read,
		// then a run only with something new in its input. With no run, the
		// answer says what the firing was kept as (quiet, halted…), and a
		// check that couldn't read says why, for whoever drafted it to fix.
		var rn run.Run
		outcome, err := s.Schedules.TriggerNow(ctx, c.Tenant, id, runID, func(ctx context.Context, f schedule.Firing) error {
			r, err := s.start(ctx, Start{Tenant: c.Tenant, Agent: sc.Agent, Trigger: run.BySchedule, Source: id, Input: f.Input, Zone: f.Zone, ID: f.Key(), Notify: notify})
			if runID != "" && (err == nil || errors.Is(err, run.ErrExists)) {
				return nil // handed on below, once its items are kept as handed over
			}
			if err != nil {
				return err
			}
			rn = r
			return s.toBackground(ctx, r)
		})
		if runID != "" && (err == nil || outcome == schedule.FiredCheckFailed) {
			// Its run, whichever of two at the same moment started it: the
			// other's check may have found nothing left to hand over.
			if rn, err := s.Runs.Get(ctx, c.Tenant, runID); err == nil {
				return s.handOn(ctx, rn)
			}
		}
		switch {
		case outcome == schedule.FiredCheckFailed:
			return 0, nil, conflict(schedule.FiredCheckFailed, err.Error())
		case err != nil:
			return 0, nil, err
		case outcome == schedule.FiredRun:
			return http.StatusAccepted, s.viewRun(rn), nil
		}
		return http.StatusOK, map[string]any{"outcome": outcome}, nil
	}
	rn, err := s.start(ctx, Start{Tenant: c.Tenant, Agent: sc.Agent, Trigger: run.BySchedule, Source: id, Input: sc.Input, Zone: sc.TimeZone, ID: runID, Notify: notify})
	if runID != "" && (err == nil || errors.Is(err, run.ErrExists)) {
		return s.handOn(ctx, rn)
	}
	if err != nil {
		return 0, nil, err
	}
	if err := s.toBackground(ctx, rn); err != nil {
		return 0, nil, err
	}
	return http.StatusAccepted, s.viewRun(rn), nil
}

// triggerBody is what POST /schedules/{id}/trigger takes; none of it is
// needed, nor a body at all.
type triggerBody struct {
	// Key names the firing: one key starts one run of the schedule, however
	// often it is asked for.
	Key string `json:"key"`
	// Notify is where its run is announced, as a run started by the API is.
	Notify *run.Notify `json:"notify"`
}

// TriggerRunID is the ID of the run a firing by hand with a key starts: one
// per tenant, schedule and key.
func TriggerRunID(tenant, schedule, key string) string {
	h := sha256.Sum256(fmt.Appendf(nil, "trigger|%d:%s|%d:%s|%d:%s", len(tenant), tenant, len(schedule), schedule, len(key), key))
	return hex.EncodeToString(h[:16])
}

// handOn answers a firing with a key with its run, handed on if it is still
// PENDING: a run is claimed once, so a second hand-off is harmless. If this
// one fails, the run stays PENDING for the key to be asked for again; the
// sweep ends it if it isn't.
func (s *Server) handOn(ctx context.Context, rn run.Run) (int, any, error) {
	if rn.Status != run.Pending {
		return http.StatusOK, s.viewRun(rn), nil
	}
	if err := s.Background(ctx, rn.Tenant, rn.ID); err != nil {
		return 0, nil, err
	}
	return http.StatusAccepted, s.viewRun(rn), nil
}

// Event limits: an event's key and its source's name.
const (
	MaxEventKey    = 256
	MaxEventSource = 64
)

// eventBody is what POST /agents/{id}/events takes: work that came in for
// the agent, as the caller verified it.
type eventBody struct {
	// Key names the event at its origin (Stripe's event ID, an e-invoice's
	// number): one key starts one run, however often it is delivered.
	Key string `json:"key"`
	// Source is where it came from ("stripe", "einvoice"): the run's Source.
	Source string `json:"source"`
	// Input is what the agent is asked to do with it.
	Input string `json:"input"`
}

// EventRunID is the ID of the run an event starts: one per tenant, agent and
// event key.
func EventRunID(tenant, agent, key string) string {
	h := sha256.Sum256(fmt.Appendf(nil, "event|%d:%s|%d:%s|%d:%s", len(tenant), tenant, len(agent), agent, len(key), key))
	return hex.EncodeToString(h[:16])
}

// startEvent starts the agent's run for work that came in, in the
// background: 202 with the run. The same event delivered again starts
// nothing: 200 with the run it started, or 202 again if that run is still
// PENDING and is handed on once more.
func (s *Server) startEvent(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	if s.Background == nil {
		return 0, nil, unavailable("this server doesn't run runs in the background")
	}
	var body eventBody
	if err := decode(r, &body); err != nil {
		return 0, nil, err
	}
	switch {
	case body.Key == "" || len(body.Key) > MaxEventKey:
		return 0, nil, bad("the key is 1 to %d bytes", MaxEventKey)
	case !sourceName(body.Source):
		return 0, nil, bad("the source is 1 to %d of a-z, 0-9, '.', '_' and '-'", MaxEventSource)
	case body.Input == "" || len(body.Input) > MaxInput:
		return 0, nil, bad("the input is 1 to %d bytes", MaxInput)
	}
	id := r.PathValue("id")
	if _, err := s.Agents.Get(ctx, c.Tenant, id); err != nil {
		return 0, nil, err
	}
	rn, err := s.start(ctx, Start{Tenant: c.Tenant, Agent: id, Trigger: run.ByEvent, Source: body.Source,
		Input: body.Input, ID: EventRunID(c.Tenant, id, body.Key)})
	switch {
	case errors.Is(err, run.ErrExists) && rn.Status != run.Pending:
		return http.StatusOK, s.viewRun(rn), nil // delivered again: the run it started
	case err != nil && !errors.Is(err, run.ErrExists):
		return 0, nil, err
	}
	// A new run, or one delivered again still PENDING (its hand-off may have
	// failed): hand it on. It is claimed once, so a second hand-off is
	// harmless. If this one fails, the run stays PENDING for a redelivery;
	// the sweep ends it if none comes.
	if err := s.Background(ctx, rn.Tenant, rn.ID); err != nil {
		return 0, nil, err
	}
	return http.StatusAccepted, s.viewRun(rn), nil
}

// start is how every route starts a run: through the tenant's cap
// (MaxActive). A named run already stored is returned with run.ErrExists, as
// Runner.Start would, before the cap: a delivery again of an event already
// started gets its run, cap or not. TestEveryStartIsCapped keeps routes from
// calling Runner.Start themselves.
func (s *Server) start(ctx context.Context, st Start) (run.Run, error) {
	if st.ID != "" {
		rn, err := s.Runs.Get(ctx, st.Tenant, st.ID)
		switch {
		case err == nil:
			return rn, run.ErrExists
		case !errors.Is(err, run.ErrNotFound):
			return run.Run{}, err
		}
	}
	if err := s.room(ctx, st.Tenant); err != nil {
		return run.Run{}, err
	}
	return s.Runner.Start(ctx, st)
}

// room refuses one more active run for tenant at its cap (MaxActive).
func (s *Server) room(ctx context.Context, tenant string) error {
	if s.MaxActive <= 0 {
		return nil
	}
	n, err := s.Runs.CountActive(ctx, tenant)
	if err != nil {
		return err
	}
	if n >= s.MaxActive {
		return tooManyError{n: n, max: s.MaxActive}
	}
	return nil
}

// sourceName reports whether name is an event source's name.
func sourceName(name string) bool {
	if name == "" || len(name) > MaxEventSource {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// scheduleRuns lists the runs one of the tenant's schedules started, newest
// first.
func (s *Server) scheduleRuns(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	id := r.PathValue("id")
	if _, err := s.Schedules.Store.Get(ctx, c.Tenant, id); err != nil {
		return 0, nil, err
	}
	limit := defaultRuns
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxRuns {
			return 0, nil, bad("limit is 1 to %d", maxRuns)
		}
		limit = n
	}
	list, err := s.Runs.ListSource(ctx, c.Tenant, run.BySchedule, id, limit)
	if err != nil {
		return 0, nil, err
	}
	out := make([]runView, len(list))
	for i, rn := range list {
		out[i] = s.viewRun(rn)
	}
	return http.StatusOK, map[string]any{"runs": out}, nil
}

// scheduleFirings is a schedule's history, newest first: each firing, when it
// was due and came, and what came of it (its run, or skipped as missed or
// busy).
func (s *Server) scheduleFirings(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	id := r.PathValue("id")
	if _, err := s.Schedules.Store.Get(ctx, c.Tenant, id); err != nil {
		return 0, nil, err
	}
	limit := schedule.MaxHistory
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > schedule.MaxHistory {
			return 0, nil, bad("limit is 1 to %d", schedule.MaxHistory)
		}
		limit = n
	}
	fired, err := s.firings(ctx, c.Tenant, id, limit)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"firings": fired}, nil
}

// firings is a schedule's history as the API answers it, an empty list for none.
func (s *Server) firings(ctx context.Context, tenant, id string, limit int) ([]schedule.Fired, error) {
	fired := []schedule.Fired{}
	if s.Schedules.History == nil {
		return fired, nil
	}
	got, err := s.Schedules.History.Firings(ctx, tenant, id, limit)
	return append(fired, got...), err
}

// CreditsRefusal refuses a run KIFF's balance doesn't allow: the account's
// tafs wait for credits, and no new run starts until they go on; a run
// already going finishes. Why is KIFF's code (credits_used_up,
// limit_reached, no_plan or making_paused), which the 409 carries. making_paused
// is Coach's alone, and about neither credits nor a plan: KIFF pays for making a
// taf up to a day's ceiling, and it goes on the next day. Running, beside it, says
// other runs hold what's left of the day: a short wait may be enough.
type CreditsRefusal struct {
	Why     string
	Running bool
}

func (e *CreditsRefusal) Error() string {
	if e.Why == makingPaused {
		return e.Why + ": the day's ceiling for making tafs is reached; Coach goes on the next day (UTC)"
	}
	return e.Why + ": the account's tafs wait for credits; no new run starts until they go on"
}

// creditsCodes are the codes a credits refusal carries; any other KIFF
// sends reads as credits_used_up's kind: waiting.
var creditsCodes = []string{"credits_used_up", "limit_reached", "no_plan", makingPaused}

const makingPaused = "making_paused"

// getAIUsage answers the period's spend.
func (s *Server) getAIUsage(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	period := r.URL.Query().Get("period")
	if !sourceName(period) || len(period) > MaxPeriod {
		return 0, nil, bad("period is 1 to %d of a-z, 0-9, '.', '_' or '-'", MaxPeriod)
	}
	if s.Usage == nil {
		return 0, nil, unavailable("this server doesn't count AI use")
	}
	p, err := s.Usage.Get(ctx, c.Tenant, period)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, p, nil
}

// UsageKeep is how long a period's spend is kept after its last change:
// past any billing period's end.
const UsageKeep = 70 * 24 * time.Hour

// granted is the run's requester given its grant: the member KIFF signed
// the grant for. A requester in the body must be that member. Without a
// grant, the requester stands as asserted, unless the server requires
// grants for members (RequireGrant).
func (s *Server) granted(ctx context.Context, tenant, agent string, q run.Requester, grant string) (run.Requester, error) {
	if grant == "" {
		if s.RequireGrant && q.Kind == run.ByMember {
			return q, fmt.Errorf("%w: a member's run needs the account's run grant", run.ErrNoAccess)
		}
		return q, nil
	}
	if s.ResolveGrant == nil {
		// Grants aren't taken yet: the requester stands as asserted, so a
		// caller may send grants before this server takes them.
		return q, nil
	}
	subject, err := s.ResolveGrant(ctx, tenant, agent, grant)
	if err != nil {
		return q, fmt.Errorf("%w: the run grant: %v", run.ErrNoAccess, err)
	}
	granted := run.Requester{Kind: run.ByMember, ID: subject}
	if q.Key() != "" && q != granted {
		return q, bad("requester isn't the person the run grant is for")
	}
	if !granted.Valid() {
		return q, fmt.Errorf("%w: the run grant names no person", run.ErrNoAccess)
	}
	return granted, nil
}

// wroteInstead takes what the owner wrote to a run of the session that waits on a card, and goes on with that run; it
// reports whether it answered the request. A run that waits only on cards its person answers, none a taf's own question,
// goes on for the message while its cards stand (run.Stand): the message is never a card's answer. A taf's question is
// answered by what they wrote, and a run that waits on a held call too has the card set aside by it, as before. With no
// card waiting, or one answered meanwhile, it does nothing, and the message starts a run as any other.
func (s *Server) wroteInstead(w http.ResponseWriter, r *http.Request, c Caller, sessionID string, q run.Requester, text, key string, background bool) bool {
	ctx := r.Context()
	sess, _, err := s.Sessions.Read(ctx, c.Tenant, sessionID)
	if err != nil {
		return false
	}
	for _, id := range sess.Held {
		rn, err := s.Runs.Get(ctx, c.Tenant, id)
		if err != nil || !own(rn, q) {
			continue
		}
		card, ok := firstOpenCard(rn, s.now())
		if !ok {
			continue
		}
		// A taf's own question is answered by what its person writes, whichever card came first.
		if q, ok := openQuestion(rn, s.now()); ok {
			card = q
		}
		if !card.Reply {
			stood, repeat, err := run.Stand(ctx, s.Runs, c.Tenant, rn.ID, text, key, q, s.now())
			switch {
			case err == nil && repeat:
				writeJSON(w, http.StatusAccepted, s.viewRun(stood)) // the same message again, kept once
				return true
			case err == nil:
				s.goOn(w, r, c, stood, background)
				return true
			case errors.Is(err, run.ErrDedupConflict):
				s.fail(w, r, dedupConflict()) // another text under the key of the message kept
				return true
			case errors.Is(err, run.ErrFull):
				s.fail(w, r, conflict("steering_full", "the run holds as many messages as it takes while it goes: wait for it to answer, or stop it"))
				return true
			case !errors.Is(err, run.ErrNotOpen):
				s.fail(w, r, err) // the store failed: said, never a run of its own
				return true
			}
			// What a person writes answers a card only beside a held call, which no message goes on past. A run that
			// waits on cards alone, and that went on for another message since it was read, isn't answered by this one.
			if !slices.ContainsFunc(rn.Requirements, func(h run.Requirement) bool { return !h.Card() && !h.Resolved(s.now()) }) {
				continue
			}
		}
		result, _ := json.Marshal(show.Answered{Answer: json.RawMessage("null"), Words: "In your words: “" + text + "”", Wrote: text})
		next, err := run.AnswerCardKeyed(ctx, s.Runs, c.Tenant, rn.ID, card.CallID, result, key, s.now())
		if err != nil {
			continue // answered meanwhile, or the run went on
		}
		if !resolved(next, s.now()) {
			writeJSON(w, http.StatusAccepted, s.viewRun(next))
			return true
		}
		s.goOn(w, r, c, next, background)
		return true
	}
	return false
}

// openQuestion is rn's first question of a taf's own that still waits for an answer (Requirement.Reply), on a paused run.
func openQuestion(rn run.Run, now time.Time) (run.Requirement, bool) {
	if rn.Status != run.Paused {
		return run.Requirement{}, false
	}
	i := slices.IndexFunc(rn.Requirements, func(q run.Requirement) bool { return q.Card() && q.Reply && !q.Resolved(now) })
	if i < 0 {
		return run.Requirement{}, false
	}
	return rn.Requirements[i], true
}

// firstOpenCard is rn's first card that still waits for an answer.
func firstOpenCard(rn run.Run, now time.Time) (run.Requirement, bool) {
	if rn.Status != run.Paused {
		return run.Requirement{}, false
	}
	for _, q := range rn.Requirements {
		if q.Card() && !q.Resolved(now) {
			return q, true
		}
	}
	return run.Requirement{}, false
}

// threadAtWork is the last of a session's runs from source still at work
// (PENDING, queued too, or RUNNING): the one no other of them waits for, so a
// new message joins the end of the thread's queue. "" when none is at work. A
// run paused for its owner isn't at work, so it doesn't hold the thread.
func (s *Server) threadAtWork(ctx context.Context, tenant, sessionID, source string) (string, error) {
	recent, err := s.Runs.ListSource(ctx, tenant, run.ByOwner, source, 20)
	if err != nil {
		return "", err
	}
	var working []run.Run
	waitedFor := map[string]bool{}
	for _, r := range recent {
		if r.Session == sessionID && r.Active() {
			working = append(working, r)
			if r.After != "" {
				waitedFor[r.After] = true
			}
		}
	}
	for _, r := range working { // newest first
		if !waitedFor[r.ID] {
			return r.ID, nil
		}
	}
	return "", nil
}

// askedByNoOne says rn is a run no one asked for whose words went to its taf's own people: its timetable's, or an app
// event's. A door's run answered whoever wrote in, and another agent's run is that agent's.
func askedByNoOne(rn run.Run) bool {
	return rn.Requester.Key() == "" && (rn.Trigger == run.BySchedule || rn.Trigger == run.ByEvent)
}

// answerNobodys takes a person's line as their answer to the question a run no one asked for put to them (askedByNoOne),
// where body.Answers names that question's card as the thread drew it. It answers only:
//   - a person's own line, with no files and nothing they had open, in the session of that run, of this taf;
//   - on an account that is one person's (body.OnePerson), as that person hears such a run whole (runner's did): on an
//     account of several, who may answer one isn't decided, and none is taken;
//   - the card that waits now, by its id: one answered, changed or run out takes no words meant for it;
//   - a taf's own question (Requirement.Reply), never a held call, which KIFF's own answer alone resolves.
//
// The person is kept on the answer (Requirement.AnsweredBy). Anything else is card_not_waiting, and nothing starts: the
// line is the caller's to send to the person's chat instead.
func (s *Server) answerNobodys(w http.ResponseWriter, r *http.Request, c Caller, agent string, q run.Requester, body startBody) {
	ctx := r.Context()
	notWaiting := func() {
		s.fail(w, r, conflict("card_not_waiting", "no question of a run no one asked for waits on this card for this person: send the line to their chat"))
	}
	switch {
	case q.Kind != run.ByMember || body.SessionID == "" || body.Input == "":
		s.fail(w, r, bad("answers goes with a person's own words, in the session of the run whose card it answers"))
		return
	case len(body.Attachments) > 0 || body.Aside != "" || body.Chat != "":
		s.fail(w, r, bad("a line that answers a card carries the person's words alone"))
		return
	case !body.OnePerson:
		notWaiting()
		return
	}
	sess, _, err := s.Sessions.Read(ctx, c.Tenant, body.SessionID)
	if err != nil || sess.Agent != agent || sess.Kind != session.KindRun || sess.Owner != "" {
		notWaiting()
		return
	}
	for _, held := range sess.Held {
		rn, err := s.Runs.Get(ctx, c.Tenant, held)
		if err != nil || rn.Agent != agent || !askedByNoOne(rn) {
			continue
		}
		card, ok := openQuestion(rn, s.now())
		if !ok || card.CallID != body.Answers {
			continue
		}
		result, _ := json.Marshal(show.Answered{Answer: json.RawMessage("null"), Words: "In your words: “" + body.Input + "”", Wrote: body.Input})
		next, err := run.AnswerCardBy(ctx, s.Runs, c.Tenant, rn.ID, card.CallID, result, body.DedupKey, q, s.now())
		if err != nil {
			break // answered meanwhile, or the run went on
		}
		if !resolved(next, s.now()) {
			writeJSON(w, http.StatusAccepted, s.viewRun(next))
			return
		}
		s.goOn(w, r, c, next, body.Background)
		return
	}
	notWaiting()
}
