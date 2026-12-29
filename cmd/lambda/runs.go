package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	lambdasvc "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	sm "github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/schedule"
	"github.com/kiff/agents/schedule/eventbridge"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/server/reqlog"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// runEvent is what a background invocation is sent: the run to execute. The
// run is already stored PENDING; the event names it and carries nothing else,
// so a repeated or made-up event can only execute a run that exists, once.
type runEvent struct {
	Run struct {
		Tenant string `json:"tenant"`
		ID     string `json:"id"`
		// Trace is the traceparent of the request that queued the run, so
		// the run's lines carry the same trace (server/reqlog).
		Trace string `json:"trace,omitempty"`
	} `json:"run"`
}

// invoker is the part of the Lambda client background uses.
type invoker interface {
	Invoke(context.Context, *lambdasvc.InvokeInput, ...func(*lambdasvc.Options)) (*lambdasvc.InvokeOutput, error)
}

// background has another invocation of function execute the run: an
// asynchronous invoke, which returns once Lambda has queued the event. The
// server marks the run ERROR when this fails, so nothing waits on a run no
// invocation will claim.
func background(api invoker, function string) func(ctx context.Context, tenant, id string) error {
	return func(ctx context.Context, tenant, id string) error {
		var e runEvent
		e.Run.Tenant, e.Run.ID = tenant, id
		if t, ok := reqlog.TraceFrom(ctx); ok {
			e.Run.Trace = t.Header()
		}
		payload, err := json.Marshal(e)
		if err != nil {
			return err
		}
		return queue(ctx, api, function, "a background run", payload)
	}
}

// again has another invocation of function try a held firing
// (schedule.Service.Again), with the event EventBridge sent for it: a run may
// take as long as an invocation does, so the sweep never makes one itself.
func again(api invoker, function string) func(ctx context.Context, tenant, id string, due time.Time) error {
	return func(ctx context.Context, tenant, id string, due time.Time) error {
		payload, err := eventbridge.Again(tenant, id, due)
		if err != nil {
			return err
		}
		return queue(ctx, api, function, "a held firing", payload)
	}
}

// queue invokes function with payload and doesn't wait for it: it returns
// once Lambda has queued the event.
func queue(ctx context.Context, api invoker, function, what string, payload []byte) error {
	out, err := api.Invoke(ctx, &lambdasvc.InvokeInput{
		FunctionName:   &function,
		InvocationType: lambdatypes.InvocationTypeEvent,
		Payload:        payload,
	})
	if err != nil {
		return fmt.Errorf("lambda: queueing %s: %w", what, err)
	}
	if out.StatusCode != 202 {
		return fmt.Errorf("lambda: queueing %s: status %d", what, out.StatusCode)
	}
	return nil
}

// execute runs a background run to its next stop. Whatever happens, the run's
// state is what the runner stored, so execute never fails the invocation:
// that would only have Lambda retry an event the runner already answered.
//   - A run already claimed, ended or gone (a repeated event) is left alone.
//   - A run that failed is stored ERROR by the runner; its cause is logged.
//   - A run that couldn't be claimed at all stays PENDING, and the sweep marks
//     it ERROR once nobody has claimed it in time.
func (f *function) execute(ctx context.Context, tenant, id string) error {
	if tenant == "" || id == "" {
		return errors.New("lambda: a run event names no run")
	}
	f.executed(ctx, tenant, id)
	return nil
}

// executed executes the run, logs how it went, frees its agent's waiting
// firing once it's no longer at work, and returns the run as it stands.
func (f *function) executed(ctx context.Context, tenant, id string) run.Run {
	r, err := f.runner.Execute(ctx, tenant, id, nil)
	if r.Agent != "" && !r.Active() && f.schedules != nil {
		// Its agent may be free now: a firing kept waiting for it runs.
		if err := f.schedules.Free(ctx, tenant, r.Agent); err != nil {
			f.log.ErrorContext(ctx, "freeing the agent's waiting firing", "tenant", tenant, "agent", r.Agent, logsafe.Attr(err))
		}
	}
	switch {
	case err == nil:
		f.log.InfoContext(ctx, "run", "tenant", tenant, "run", id, "status", r.Status, "stop", r.Stop, "trace", traceID(ctx))
	case errors.Is(err, run.ErrConflict), errors.Is(err, run.ErrTransition), errors.Is(err, run.ErrNotFound):
		f.log.WarnContext(ctx, "run not executed", "tenant", tenant, "run", id, logsafe.Attr(err))
	case errors.Is(err, runner.ErrNoCollect):
		f.log.WarnContext(ctx, "paused run can't continue yet", "tenant", tenant, "run", id)
	case errors.Is(err, run.ErrQueued):
		f.log.InfoContext(ctx, "run waits for its thread", "tenant", tenant, "run", id)
	default:
		f.log.ErrorContext(ctx, "run", "tenant", tenant, "run", id, "status", r.Status, "code", "run_failed", logsafe.Attr(err))
	}
	return r
}

// traceID is the trace the run's work carries (reqlog.Continue), or "".
func traceID(ctx context.Context) string {
	t, _ := reqlog.TraceFrom(ctx)
	return t.ID
}

// unworked reports whether r failed before any turn: the model refused its
// first call (for want of credits, say), or it stopped before its loop. It
// did nothing, so a firing that handed it items hasn't used them up. Only a
// run never carried on by the sweep, with an error the runner stored itself:
// a run the sweep ended may have acted with its turns not yet stored.
func unworked(r run.Run) bool {
	return r.Status == run.Error && r.Turns == 0 && r.Resumes == 0 && runner.Own(r.Error)
}

// unfinished reports whether r, a firing's run that did some work, ended
// without finishing what it was handed: it failed, or was cut short by its
// turn or cost cap, or by its reply running out of room (a reply cut off
// before its next call looks just like that). One that ended with an answer
// finished. One paused holds its work and carries on from there. One its
// owner stopped isn't one to start again.
func unfinished(r run.Run) bool {
	switch r.Status {
	case run.Error:
		return !unworked(r)
	case run.Completed:
		return r.Stop == "turn_cap" || r.Stop == "cost_cap" || r.Stop == "max_token"
	}
	return false
}

// overflowed reports whether r did some work, then failed because its
// context grew past the model's window (run.StopContextOverflow).
func overflowed(r run.Run) bool {
	return r.Status == run.Error && r.Stop == run.StopContextOverflow && !unworked(r)
}

// declined reports whether r stopped because a turn of it was declined (a
// safety classifier): it didn't finish either, and a new run with the same
// items would only be declined again.
func declined(r run.Run) bool {
	return r.Status == run.Completed && r.Stop == "refused"
}

// unsent reports whether nothing r did can have changed anything outside
// it: no call that acts may have reached the vendor (run.Run.Sent, from
// KIFF's word on each call, never its error mark), none went through (Done),
// the sweep never carried the run on, and its failure is one the runner
// stored itself. Only then can what r was handed go to another run with
// nothing done twice: a run the sweep ended may have acted with its turns
// not yet stored.
func unsent(r run.Run) bool {
	return r.Sent == 0 && len(r.Done) == 0 && r.Resumes == 0 && (r.Status != run.Error || runner.Own(r.Error))
}

// ended is what a firing's run means for the firing once it has stopped:
//   - it did nothing, stopped by a switch: the switch's skip;
//   - it did nothing: nothing it was handed is used up;
//   - it didn't finish, and changed nothing: what it was handed can go to
//     another run;
//   - it didn't finish, and may have changed something: never handed again;
//   - a turn of it was declined: never handed again either, so the owner
//     hears that its items were dropped;
//   - it did some work, then outgrew the model's context window: one of the
//     two above, by the same rule, and a failure the schedule counts, a
//     plain schedule's too (schedule.ErrContextOverflow);
//   - anything else is a run that started, as it always was: one that
//     answered, one its owner stopped, and one still at work or paused for
//     its owner, which holds what it was handed.
func ended(r run.Run) error {
	switch {
	case unworked(r) && r.Error == runner.FailedSwitching:
		return schedule.ErrSwitching
	case unworked(r):
		return schedule.ErrUnworked
	case overflowed(r) && unsent(r):
		return errors.Join(schedule.ErrContextOverflow, schedule.ErrUnfinished)
	case overflowed(r):
		return errors.Join(schedule.ErrContextOverflow, schedule.ErrNotAgain)
	case unfinished(r) && unsent(r):
		return schedule.ErrUnfinished
	case unfinished(r), declined(r):
		return schedule.ErrNotAgain
	}
	return nil
}

// handedEnded says how the run id, started by hand with a check's items,
// ended: not yet, or what a firing's own run would have returned for it
// (ended). A run that is gone is let go.
func handedEnded(ctx context.Context, runs interface {
	Get(ctx context.Context, tenant, id string) (run.Run, error)
}, tenant, id string) (bool, error) {
	r, err := runs.Get(ctx, tenant, id)
	switch {
	case errors.Is(err, run.ErrNotFound):
		return true, nil
	case err != nil:
		return false, err
	case !r.Status.Final():
		return false, nil
	}
	return true, ended(r)
}

// fire starts the run a schedule's firing asks for, and executes it in this
// invocation, which EventBridge Scheduler already started in the background.
// The run's ID is the firing's key, so a repeated delivery finds the run
// stored (run.ErrExists) and starts no other. A stored run still PENDING is
// one whose first invocation died before claiming it, and it gets run here.
// Any other is left as it is: going, ended, or paused until KIFF answers,
// which is for the answer to continue, not a repeated firing.
func (f *function) fire(ctx context.Context, fi schedule.Firing) error {
	r, err := f.runner.Start(ctx, server.Start{Tenant: fi.Tenant, Agent: fi.Agent, Trigger: run.BySchedule,
		Source: fi.Schedule, Input: fi.Input + f.lastWorked(ctx, fi), Zone: fi.Zone, ID: fi.Key()})
	var credits *server.CreditsRefusal
	switch {
	case errors.Is(err, run.ErrExists):
		if r.Status != run.Pending {
			f.log.InfoContext(ctx, "firing repeated", "tenant", r.Tenant, "run", r.ID, "status", r.Status)
			// What the run a first delivery started came to, said again: a
			// repeat uses up, and counts, nothing more.
			return ended(r)
		}
	case errors.Is(err, registry.ErrSwitching):
		// Skipped, not retried: a retry could start it on the version
		// the owner is leaving, or late on the next one (kiff/tafs#107).
		// The schedule keeps it as skipped_switching, never as a run: no
		// run was made, and a check's cursor stays for the new version.
		f.log.InfoContext(ctx, "firing skipped: the agent is switching versions", "tenant", fi.Tenant, "schedule", fi.Schedule, "agent", fi.Agent)
		return schedule.ErrSwitching
	case errors.Is(err, registry.ErrHalted):
		// Skipped, not retried: a retry would run it once resumed, and
		// nothing from before a halt runs. The schedule keeps it as
		// skipped_halted, never as a run.
		f.log.InfoContext(ctx, "firing skipped: the agent is halted", "tenant", fi.Tenant, "schedule", fi.Schedule, "agent", fi.Agent)
		return schedule.ErrHalted
	case errors.Is(err, tool.ErrKeyRefused):
		// Over, not retried: KIFF answered, and it doesn't take this agent's
		// key. It counts toward the schedule's failing, so its owner hears.
		f.log.InfoContext(ctx, "firing refused: KIFF doesn't take the agent's key", "tenant", fi.Tenant, "schedule", fi.Schedule, "agent", fi.Agent)
		return schedule.ErrRefused
	case errors.As(err, &credits):
		// Skipped, not retried: KIFF answered, and the account's tafs wait
		// for credits. What the firing was handed waits for the next one
		// that runs (skipped_credits). KIFF not answering is an error, and
		// the firing is held for the sweep to try again (schedule.Helds).
		f.log.InfoContext(ctx, "firing skipped: the account's tafs wait for credits", "tenant", fi.Tenant, "schedule", fi.Schedule, "agent", fi.Agent, "why", credits.Why)
		return &schedule.CreditsError{Why: credits.Why}
	case err != nil:
		return err
	}
	// What the run came to, for the firing: one that did nothing hands back
	// what it was given (schedule.FiredUnworked; a switch's skip when a
	// switch stopped it before it began, never a failure), and so does one
	// that didn't finish and changed nothing. One still at work or paused
	// holds what it was given.
	return ended(f.executed(ctx, r.Tenant, r.ID))
}

// checkRead is a schedule's check read. A halted or switching agent's check
// reads nothing (startable says which): that skip (schedule.ErrHalted,
// ErrSwitching), with no call to the app. A read that fails is asked again,
// since a halt or a switch may have begun meanwhile: that skip too, never a
// read that failed, so neither counts toward the schedule's failing. Either
// way the check's cursor stays where it was.
func checkRead(startable func(ctx context.Context, tenant, agent string) error,
	read func(ctx context.Context, tenant, agent string, c schedule.Check) (string, error)) func(ctx context.Context, tenant, agent string, c schedule.Check) (string, error) {
	skip := func(ctx context.Context, tenant, agent string) error {
		switch st := startable(ctx, tenant, agent); {
		case errors.Is(st, registry.ErrHalted):
			return schedule.ErrHalted
		case errors.Is(st, registry.ErrSwitching):
			return schedule.ErrSwitching
		}
		return nil
	}
	return func(ctx context.Context, tenant, agent string, c schedule.Check) (string, error) {
		if err := skip(ctx, tenant, agent); err != nil {
			return "", err
		}
		result, err := read(ctx, tenant, agent, c)
		if err == nil {
			return result, nil
		}
		if skipped := skip(ctx, tenant, agent); skipped != nil {
			return "", skipped
		}
		return "", err
	}
}

// lastLook is how many of a schedule's newest runs lastWorked reads.
const lastLook = 10

// lastWorked is what a firing's run is told of its schedule's last run that
// did any work, from the runtime and not from its notes: when it ended and how
// (answered; stopped at its turn or cost cap, so cut short; out of room; a
// declined turn; failed; cancelled), with the start of its last answer. A run
// still at work or paused for its owner hasn't ended, and is passed over. None
// among the newest: it's told so, so it never guesses where the last one
// stopped. Empty when the runs can't be read: the firing goes on without it.
func (f *function) lastWorked(ctx context.Context, fi schedule.Firing) string {
	if f.runs == nil {
		return ""
	}
	recent, err := f.runs.ListSource(ctx, fi.Tenant, run.BySchedule, fi.Schedule, lastLook)
	if err != nil {
		f.log.WarnContext(ctx, "reading the schedule's last runs", "tenant", fi.Tenant, "schedule", fi.Schedule, logsafe.Attr(err))
		return ""
	}
	for _, r := range recent {
		if r.ID == fi.Key() || r.Turns == 0 || (r.Status != run.Completed && r.Status != run.Error && r.Status != run.Cancelled) {
			continue
		}
		return handOver(r)
	}
	return "\n\n[From the runtime, not your notes: this schedule has no earlier run that did any work.]"
}

// handOver is the line lastWorked adds for r.
func handOver(r run.Run) string {
	how := "it answered and finished"
	switch {
	case r.Status == run.Error && r.Stop == run.StopContextOverflow:
		how = "it failed after doing some work, when what it had to read outgrew the model's context"
	case r.Status == run.Error:
		how = "it failed after doing some work"
	case r.Status == run.Cancelled:
		how = "it was stopped by its owner before it finished"
	case r.Stop == "turn_cap":
		how = "it stopped at its turn limit, cut short before it finished"
	case r.Stop == "cost_cap":
		how = "it stopped at its cost limit, cut short before it finished"
	case r.Stop == "max_token":
		how = "it ran out of room mid-answer, cut short"
	case r.Stop == "refused":
		how = "a turn was declined, so it stopped before it finished"
	case r.Stop != "" && r.Stop != "answered":
		how = "it stopped (" + r.Stop + ") before it finished"
	}
	line := "\n\n[From the runtime, not your notes: your last run on this schedule that did any work ended " +
		endedAt(r).UTC().Format("2006-01-02 15:04 UTC") + "; " + how + "."
	if out := strings.Join(strings.Fields(r.Output), " "); out != "" {
		if len(out) > handOverOutput {
			cut := handOverOutput
			for cut > 0 && !utf8.RuneStart(out[cut]) {
				cut--
			}
			out = out[:cut] + "…"
		}
		line += " Its last answer began, in its own words, not the runtime's: \"" + out + "\""
	}
	return line + "]"
}

// endedAt is when r ended: its Ended, or its last change for a run stored
// before Ended was kept.
func endedAt(r run.Run) time.Time {
	if !r.Ended.IsZero() {
		return r.Ended
	}
	return r.Updated
}

// handOverOutput bounds how much of the last run's answer handOver quotes, in
// bytes.
const handOverOutput = 400

// sweepLimit bounds the runs one sweep reads, of each kind. The sweep runs
// every minute, so this ends up to 100 runs a minute that nobody else is left
// to end, and continues up to 100 paused ones.
const sweepLimit = 100

// sweeping is the sweep the function runs on each sweep event: across tenants,
// it marks ended the runs nobody is left to end (run.Sweeper). Each run's
// recording is ended by the runner first, and its expiry comes from its
// agent's keep rules, read under the sweep's own context.
//
// A paused run whose held calls KIFF has all resolved (cmd/kiffalerts records
// the answers) is sent to cont, another invocation, as a background run is:
// one sweep doesn't wait on a hundred runs. One whose alert never came is
// asked for at KIFF (answers, as a continue asks).
func sweeping(runs run.Runs, rn *runner.Runner, cont func(ctx context.Context, tenant, id string) error, answers func(ctx context.Context, r run.Run) (map[string]string, error)) func(ctx context.Context, now time.Time) (int, error) {
	standing := false
	return func(ctx context.Context, now time.Time) (int, error) {
		// Runs that paused before the sweep asked KIFF, once for each copy of
		// the function. It goes once none is left: a hold lasts 7 days at most.
		if !standing && answers != nil {
			n, err := run.AskStanding(ctx, runs, now)
			if standing = err == nil; rn.Log != nil && (n > 0 || err != nil) {
				rn.Log.InfoContext(ctx, "runs that paused before the sweep asked KIFF", "given", n, "ok", err == nil)
			}
		}
		sw := run.Sweeper{Runs: runs, Ended: rn.Ended, Continue: cont, Hold: rn.Held, Answers: answers,
			// A note tafs cloud didn't take is sent again (run.NoteWaits), when runs keeps notes,
			// and so is a usage report KIFF didn't take (run.UsageWaits).
			Note:    noteAgain(runs),
			Usage:   usageAgain(runs),
			Expires: func(r run.Run) time.Time { return rn.Expires(ctx, r, now) },
			// "run swept": the line a stuck run is alarmed on (kiff-agents-run-stuck).
			Log: rn.Log}
		return sw.Sweep(ctx, now, sweepLimit)
	}
}

// sweep handles a sweep event. A run it couldn't end stays due, and the next
// sweep tries again; the error fails this invocation so it shows.
func (f *function) sweep(ctx context.Context) error {
	now := time.Now().UTC()
	if f.now != nil {
		now = f.now().UTC()
	}
	n, err := f.sweeper(ctx, now)
	if err != nil {
		f.log.ErrorContext(ctx, "sweep", "ended", n, logsafe.Attr(err))
		return err
	}
	if n > 0 {
		f.log.InfoContext(ctx, "sweep", "ended", n)
	}
	// A waiting firing whose agent's run ended where nobody freed it (a
	// chat, a run this sweep ended) runs now; one still busy keeps waiting.
	if f.schedules != nil {
		// A firing whose run couldn't begin, KIFF not answering say, is
		// tried again.
		if n, err := f.schedules.FireHeld(ctx, sweepLimit); err != nil {
			f.log.ErrorContext(ctx, "trying held firings again", "tried", n, logsafe.Attr(err))
		} else if n > 0 {
			f.log.InfoContext(ctx, "trying held firings again", "tried", n)
		}
		if err := f.schedules.FreeAll(ctx, sweepLimit); err != nil {
			f.log.ErrorContext(ctx, "freeing waiting firings", logsafe.Attr(err))
		}
	}
	// Attached files go when due: an upload no message named within an
	// hour, and a file whose message has gone (kiff/tafs#209). What's left
	// is removed by the next sweep.
	if f.files != nil {
		n, err := f.files.Sweep(ctx, sweepLimit)
		if err != nil {
			f.log.ErrorContext(ctx, "sweeping attachments", "removed", n, logsafe.Attr(err))
		} else if n > 0 {
			f.log.InfoContext(ctx, "sweeping attachments", "removed", n)
		}
	}
	// Delivered files go 30 days after their run delivered them.
	if f.delivered != nil {
		n, err := f.delivered.Sweep(ctx, sweepLimit)
		if err != nil {
			f.log.ErrorContext(ctx, "sweeping delivered files", "removed", n, logsafe.Attr(err))
		} else if n > 0 {
			f.log.InfoContext(ctx, "sweeping delivered files", "removed", n)
		}
	}
	// Data exports go 24 hours after they were made.
	if f.exports != nil {
		n, err := f.exports.Sweep(ctx, sweepLimit)
		if err != nil {
			f.log.ErrorContext(ctx, "sweeping data exports", "removed", n, logsafe.Attr(err))
		} else if n > 0 {
			f.log.InfoContext(ctx, "sweeping data exports", "removed", n)
		}
	}
	// Trials idle for a week end too (kiff/tafs#173). One KIFF can't end now
	// is tried again on the next sweep, so its error doesn't fail this one.
	if f.api == nil {
		return nil
	}
	trials, err := f.api.SweepTrials(ctx)
	if err != nil {
		f.log.ErrorContext(ctx, "sweeping trials", "ended", len(trials), logsafe.Attr(err))
	}
	if len(trials) > 0 {
		f.log.InfoContext(ctx, "sweeping trials", "ended", len(trials))
	}
	return nil
}

// secretAPI is the part of the Secrets Manager client modelKey uses.
type secretAPI interface {
	GetSecretValue(context.Context, *sm.GetSecretValueInput, ...func(*sm.Options)) (*sm.GetSecretValueOutput, error)
}

// modelKey reads the model provider's key from the secret named name. The
// key is kept in memory only, and no error carries it.
func modelKey(ctx context.Context, api secretAPI, name string) (string, error) {
	out, err := api.GetSecretValue(ctx, &sm.GetSecretValueInput{SecretId: &name})
	if err != nil {
		return "", fmt.Errorf("lambda: reading the model key: %w", err)
	}
	if out.SecretString == nil || strings.TrimSpace(*out.SecretString) == "" {
		return "", errors.New("lambda: the model key's secret has no string")
	}
	return strings.TrimSpace(*out.SecretString), nil
}

// keyedModel is the model, made with its key the first time a turn needs it.
// Reading the key then, not at setup, keeps a cold start from reading a secret
// that only runs use, and setup from calling AWS. A failed read fails that
// turn, and the next turn reads again; a key once read is kept.
type keyedModel struct {
	key  func(ctx context.Context) (string, error)
	make func(key string) model.Model

	mu sync.Mutex
	m  model.Model
}

func (k *keyedModel) Turn(ctx context.Context, req model.Request, onText func(string)) (model.Reply, error) {
	m, err := k.model(ctx)
	if err != nil {
		return model.Reply{}, err
	}
	return m.Turn(ctx, req, onText)
}

// Window is the model's context window, for the run's context report
// (model.Windower), when the model knows it.
func (k *keyedModel) Window(ctx context.Context, id string) (int64, error) {
	m, err := k.model(ctx)
	if err != nil {
		return 0, err
	}
	w, ok := m.(model.Windower)
	if !ok {
		return 0, errors.New("lambda: the model knows no context window")
	}
	return w.Window(ctx, id)
}

// model is the model, made with its key on first use.
func (k *keyedModel) model(ctx context.Context) (model.Model, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		key, err := k.key(ctx)
		if err != nil {
			return nil, err
		}
		k.m = k.make(key)
	}
	return k.m, nil
}

// outsidePrefix refuses a model key secret that an agent's key reference
// could name: everything under the agents' prefix is reachable as some
// tenant's key. The secret is given by name, so the check sees the name: an
// ARN would hide it.
func outsidePrefix(secret, prefix string) error {
	if strings.HasPrefix(secret, "arn:") {
		return errors.New("lambda: AGENTS_MODEL_KEY_SECRET is the secret's name, not its ARN")
	}
	if strings.HasPrefix(secret, prefix) {
		return fmt.Errorf("lambda: AGENTS_MODEL_KEY_SECRET must not be under AGENTS_SECRETS_PREFIX %q: an agent's key reference could name it", prefix)
	}
	return nil
}

// noteAgain is how the sweep sends a kept note again: Notifying's, when runs
// announces runs (under Reporting, or not), else none.
func noteAgain(runs run.Runs) func(ctx context.Context, r run.Run) error {
	if rp, ok := runs.(run.Reporting); ok {
		runs = rp.Runs
	}
	if n, ok := runs.(run.Notifying); ok {
		return n.Again
	}
	return nil
}

// usageAgain is how the sweep sends a kept usage report again: Reporting's,
// when runs reports runs, else none.
func usageAgain(runs run.Runs) func(ctx context.Context, r run.Run) error {
	if rp, ok := runs.(run.Reporting); ok {
		return rp.Again
	}
	return nil
}

// agentAtWork reports whether the firing's agent is still at work on a run
// other than the firing's own (a repeated delivery): PENDING or RUNNING,
// whatever started it (busy reads the taf, not one trigger). A
// run paused for its owner isn't at work, and doesn't keep the firing from
// running.
func agentAtWork(runs run.Runs) func(ctx context.Context, f schedule.Firing) (bool, error) {
	return func(ctx context.Context, f schedule.Firing) (bool, error) {
		recent, err := runs.List(ctx, f.Tenant, f.Agent, busyLook)
		if err != nil {
			return false, err
		}
		for _, r := range recent {
			if r.ID != f.Key() && r.Active() {
				return true, nil
			}
		}
		return false, nil
	}
}

// nextFiring is when the tenant's schedule fires next after a time, for
// runner.Runner.NextFiring: the zero time when it's gone, belongs to another
// agent, is off, never fires again or can't be read, so the question keeps
// run.ReplyWait.
func nextFiring(store schedule.Schedules) func(ctx context.Context, tenant, agent, id string, after time.Time) time.Time {
	return func(ctx context.Context, tenant, agent, id string, after time.Time) time.Time {
		s, err := store.Get(ctx, tenant, id)
		if err != nil || s.Agent != agent {
			return time.Time{}
		}
		return s.Next(after)
	}
}

// timetable is what an agent is told of its own hours, for
// runner.Runner.Timetable: from the store as it is now. Hours that couldn't
// be read are logged and nothing is said of them, never that there are none.
func timetable(store schedule.Schedules, log *slog.Logger) func(ctx context.Context, tenant, agent string, now time.Time) string {
	return func(ctx context.Context, tenant, agent string, now time.Time) string {
		all, err := store.List(ctx, tenant)
		if err != nil {
			log.WarnContext(ctx, "reading an agent's own hours", "tenant", tenant, "agent", agent, logsafe.Attr(err))
			return ""
		}
		return schedule.Timetable(all, agent, now)
	}
}

// busyLook is how many of an agent's newest runs agentAtWork reads: a run at
// work is among the newest, since the tenant's runs going at once are capped.
const busyLook = 20

// probe makes a check's read: the agent's tool named c.Tool, called with
// c.Arguments through its gateway, which records and counts it on the
// agent's Card like any read. A tool that isn't a read, or a read KIFF
// didn't allow, is an error the firing reports, never a run. Nobody waits for
// it, so KIFF is told so, and asks nobody.
func probe(ctx context.Context, b *registry.Builder, tenant, agent string, c schedule.Check) (string, error) {
	t, err := checkTool(ctx, b, tenant, agent, c.Tool)
	if err != nil {
		return "", unanswered(err)
	}
	in := c.Arguments
	if len(in) == 0 {
		in = json.RawMessage(`{}`)
	}
	res, err := t.Call(run.WithNobodyWaiting(ctx), in)
	if err != nil {
		return "", unanswered(err)
	}
	// KIFF's code for a read it doesn't make where nobody waits for it: the
	// person is asked first, or counted it. No card is open and nothing was
	// counted, so it's no fault of the check's.
	switch res.NotMade {
	case tool.NotMadeAsksFirst:
		return "", &schedule.CheckError{Reason: schedule.ReasonAsksFirst, Err: fmt.Errorf("lambda: %s", readStopped(c.Tool, tool.StateHeld, in, false, &schedule.CheckError{}))}
	case tool.NotMadeCountSpent:
		return "", &schedule.CheckError{Reason: schedule.ReasonCountSpent, Err: fmt.Errorf("lambda: the check's read %s wasn't made: the number of looks its person set is used up for now", c.Tool)}
	}
	// KIFF's gateway says "forwarded" of a call it sent, or nothing:
	// either is the read made. Any other state (held, refused, failed,
	// or one whose sending isn't settled) is a read the check can't use.
	// When the app itself refused it, how it answered goes with the error (its status and code,
	// never its words), so the taf can say why it didn't run.
	if res.State == tool.StateTrial {
		return "", &schedule.CheckError{Reason: schedule.ReasonNotLooked, Err: fmt.Errorf("lambda: the check's read %s wasn't made: the taf waits for its person's Start", c.Tool)}
	}
	if res.IsError || (res.State != "" && res.State != tool.StateForwarded) {
		no, sent := &schedule.CheckError{Reason: schedule.ReasonReadNotMade}, false
		switch {
		case res.ConnectionRefused():
			no.Connection = res.Code
		case res.NoAnswer != "":
			no.Connection, sent = res.NoAnswer, true
		case res.IsError && (res.State == "" || res.State == tool.StateForwarded):
			// The text is read for a connection that doesn't say it apart.
			no.App, no.Vendor = true, cmp.Or(res.AppSaid, schedule.VendorAnswer(res.Text))
		}
		no.Err = fmt.Errorf("lambda: %s", readStopped(c.Tool, res.State, in, sent, no))
		if res.State == tool.StateFailed || res.State == tool.StateBusy {
			// KIFF or the connection couldn't take it, so nothing was sent
			// and nobody said no: that's no fault of the check's.
			no.Err = unansweredError{no.Err}
		}
		return "", no
	}
	return res.Text, nil
}

// unanswered marks err (schedule.ErrUnanswered) when KIFF's gateway gave no
// answer: none came, or it was one of a server that can't answer now. A
// refusal is an answer, and stays as it is.
func unanswered(err error) error {
	var status *kiff.HTTPError
	var answer *kiff.Error
	var none net.Error
	switch {
	case errors.As(err, &status):
		if status.Status < 500 && status.Status != http.StatusTooManyRequests {
			return err
		}
	case errors.As(err, &answer):
		return err
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, io.ErrUnexpectedEOF), errors.As(err, &none):
	default:
		return err
	}
	return unansweredError{err}
}

// unansweredError is an error that is schedule.ErrUnanswered too, in its own
// words alone: whoever sets a check reads them.
type unansweredError struct{ error }

func (e unansweredError) Unwrap() error   { return e.error }
func (unansweredError) Is(err error) bool { return err == schedule.ErrUnanswered }

// fieldsOf names a read's arguments, never what's in them, for whoever has to find what the app refused in it.
func fieldsOf(in json.RawMessage) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(in, &fields) != nil || len(fields) == 0 {
		return "no fields"
	}
	names := slices.Sorted(maps.Keys(fields))
	more := ""
	if len(names) > 12 {
		names, more = names[:12], ", and more"
	}
	return "the fields " + strings.Join(names, ", ") + more
}

// readStopped is why a check has no answer to its read, in words for whoever tells the taf's person: the message goes to Coach
// as it is, so it never names a state of ours. A read wasn't made only where KIFF or the connection kept it back, and the app
// refused it only where the app itself answered.
func readStopped(read, state string, in json.RawMessage, sent bool, no *schedule.CheckError) string {
	switch {
	case no.Connection != "" && sent:
		return fmt.Sprintf("the check's read %s went out, and the app's connection has no answer of the app's to pass on (%s)", read, no.Connection)
	case no.Connection != "":
		return fmt.Sprintf("the check's read %s wasn't made: the app's connection kept it back (%s), and the app was asked nothing", read, no.Connection)
	case no.App && no.Vendor != "":
		return fmt.Sprintf("the app refused the check's read %s: it answered %s", read, no.Vendor)
	case no.App:
		return fmt.Sprintf("the app refused the check's read %s, and gave neither a status nor a code. It was asked with %s", read, fieldsOf(in))
	case state == tool.StateHeld:
		return fmt.Sprintf("the check's read %s wasn't made: KIFF asks the taf's person first, and a check waits for nobody", read)
	case state == tool.StateRefused:
		return fmt.Sprintf("the check's read %s wasn't made: KIFF refused it", read)
	case state == tool.StateFailed, state == tool.StateBusy:
		return fmt.Sprintf("the check's read %s wasn't made: it couldn't be sent", read)
	}
	return fmt.Sprintf("the check's read %s gave no answer in time", read)
}

// checkTool is the agent's read named name, as a check makes it: from the tools its gateway lists
// now (Builder.Build). A *CheckError when it has none by that name (ReasonNoTool) or that one isn't
// a read through the gateway (ReasonNotARead); any other error is a list that couldn't be read.
func checkTool(ctx context.Context, b *registry.Builder, tenant, agent, name string) (tool.Tool, error) {
	a, _, err := b.Build(ctx, tenant, agent)
	if err != nil {
		return nil, err
	}
	for _, t := range a.Tools {
		if t.Spec().Name != name {
			continue
		}
		if t.Access() != tool.Read || !t.Gateway() {
			return nil, &schedule.CheckError{Reason: schedule.ReasonNotARead, Err: fmt.Errorf("lambda: the check's tool %s isn't a read through the gateway", name)}
		}
		return t, nil
	}
	return nil, &schedule.CheckError{Reason: schedule.ReasonNoTool, Err: fmt.Errorf("lambda: the agent has no tool %s to check with", name)}
}
