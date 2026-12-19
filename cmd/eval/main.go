// Command eval grades runs against the eval cases and prints a score and cost
// per case.
//
//	eval [-judge-model id -judge-price in,out] [-ids seed.json] [-baseline base.json] [-out results.json] case=session...
//	eval -run -model id -price in,out[,cache-read,cache-write] -jobs dir [-skill file] [-notes dir] [-gateway url] [-max-cost usd] [...] case...
//	eval -run -definitions dir [-notes dir] [-gateway url] [-max-cost usd] [...] case...
//
// In the first form, each argument names a case (refunds, chargebacks) and the
// Managed Agents session of the run to grade, read with ANTHROPIC_API_KEY from
// the environment: the baseline.
//
// With -run, each argument names a case, and eval runs it on this runtime
// first: one run (trigger eval) of an agent whose instructions are the case's
// job, read from <jobs>/<job>.md, with -skill added, on the model given,
// through KIFF's gateway with the key in KIFF_AGENT_KEY. Tool calls and
// results are kept for grading (eval.Policy). Runs and sessions are kept in
// memory. With -notes, <notes>/<case>.md is the owner's note in the agent's
// memory before the run. A run KIFF holds a call of stops PAUSED, and is
// graded there.
//
// With -definitions instead of -model, -price, -jobs and -skill, each job's
// agent is <definitions>/<job>.json: the agent as kiff/tafs defines it
// (infra/eval-definitions.sh writes them from a tafs commit), so the eval
// runs the model, price, effort and instructions tafs runs. The eval keeps
// its own tenant, gateway, key, cost cap and keep rules.
//
// The tickets case (eval/cases, tickets.go) is a recipe's taf on the test
// account's fake desk, for -run with -definitions only: its agent is
// <definitions>/recipe-acknowledge-every-ticket.json, and it runs as a fresh
// agent made for each run (desk.go) with the E2E job's secrets
// (E2E_KIFF_SESSION, E2E_SETUP_KEY, E2E_PHONE_KEY, E2E_VENDOR, E2E_DESK_KEY),
// never with KIFF_AGENT_KEY; the agent is taken back after the run, and its
// id is in E2E_MADE for the sweep.
//
// A hand-off between tafs is four more cases (handoff-sender, handoff-nothing,
// handoff-nothing-fr, handoff-receiver: eval/cases, handoff.go), for -run with
// -definitions only: their taf and their task are kiff/tafs' own words, which
// infra/eval-definitions.sh writes beside the jobs' definitions. -seed seeds
// each with a few of Chargebacks' items.
//
// A request through an API door is two more (door-accept, door-evidence:
// eval/cases, door.go), for -run with -definitions only: the chargebacks taf,
// started with tafs cloud's task around a request's fields and the door's
// outcomes, as infra/eval-definitions.sh writes them. -seed seeds two of
// Chargebacks' items for each.
//
// With -baseline, a case that scores lower than it did there fails the
// command. -ids is the seed's Stripe ids by item reference.
//
// With -judge-model, checks that need a judge ask that model on the Claude API,
// with the same key; its price is in millionths of a dollar per million input
// and output tokens. Without it, those checks are skipped and the output says
// which.
//
//	eval seed [-out seed.json] chargebacks
//
// fills the Stripe test-mode account of STRIPE_API_KEY with a case's items,
// after closing what an earlier seed left open, and writes their Stripe ids
// by reference: the file -ids reads. It also prints the owner's note the
// case's taf starts with. A live key is refused.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/config"
	"io"
	"maps"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/cmd/internal/delivered"
	"github.com/kiff/agents/cmd/internal/stack"
	"github.com/kiff/agents/eval"
	"github.com/kiff/agents/eval/cases"
	"github.com/kiff/agents/eval/managed"
	"github.com/kiff/agents/eval/seed"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/model/anthropic"
	"github.com/kiff/agents/model/bedrock"
	"github.com/kiff/agents/registry"
	runs "github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/skill"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
	toolmemory "github.com/kiff/agents/tool/memory"
	"github.com/kiff/agents/tool/outcome"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := capped(run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Getenv)); err != nil {
		if errors.Is(err, eval.ErrCapReached) && os.Getenv("CI") == "true" {
			fmt.Fprintln(os.Stderr, "::error title=cap reached::"+err.Error())
		}
		fmt.Fprintln(os.Stderr, "eval:", err)
		os.Exit(1)
	}
}

// stepBudget is what every model turn of this run of cmd/eval may cost
// together, its agents' and its judge's, over every case and repeat (-budget,
// eval.Budget); nil: no budget, each case's run capped by -max-cost alone.
var stepBudget *eval.Budget

// stepModel is newModel's model, drawn on the budget when there is one.
func stepModel(key string) model.Model {
	m := newModel(key)
	if stepBudget != nil {
		return stepBudget.Model(m)
	}
	return m
}

// capped is err, or the budget's own error once it refused a turn: a step
// that reached its cap is red as "cap reached", whatever else it ended on.
func capped(err error) error {
	if stepBudget != nil && stepBudget.Reached() {
		return stepBudget.Err()
	}
	return err
}

// reader reads one session as a run.
type reader interface {
	Read(ctx context.Context, id string) (eval.Run, error)
}

var newReader = func(base, key string) reader { return managed.New(base, key, nil) }

var newModel = func(key string) model.Model { return anthropic.New(option.WithAPIKey(key)) }

// runsOn is where the agents' and the judge's turns run, for the report, so
// a pass on the backup is never read as a pass on the Claude API.
var runsOn = "Claude API"

// onBedrock makes every model the Eval makes run on Claude in Amazon
// Bedrock: our AWS account's EU profiles, with AWS's default credentials, in
// AWS_REGION (eu-west-1 when unset). The Eval has its own budget, so it
// doesn't count against the backup's daily cap.
func onBedrock(ctx context.Context) error {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("-model-source bedrock: AWS's credentials: %w", err)
	}
	if cfg.Region == "" {
		cfg.Region = "eu-west-1"
	}
	newModel = func(string) model.Model { return bedrock.New(cfg) }
	runsOn = "Amazon Bedrock, " + cfg.Region + ", EU inference profiles"
	return nil
}

// withdraw withdraws one of the agent's held calls at KIFF.
var withdraw = func(ctx context.Context, apiURL, key, exception string) (kiff.Withdrawal, error) {
	return kiff.Withdraw(ctx, nil, apiURL, key, exception)
}

// cardRoom reads what the agent's Cards have left, through KIFF's gateway.
var cardRoom = func(ctx context.Context, gateway, key string) ([]kiff.Room, error) {
	return kiff.New(gateway, key, nil).CardRoom(ctx)
}

// pending lists the agent's open calls at KIFF, through the gateway's
// read-only kiff_pending.
var pending = func(ctx context.Context, gateway, key string) ([]kiff.Pending, error) {
	return kiff.New(gateway, key, nil).Pending(ctx)
}

// errNotGraded means a run can't be graded fairly, so it isn't run.
var errNotGraded = errors.New("not graded")

// checkRoom refuses runs the agent's Cards can't fund (#78): with less room
// than the case needs, a run would measure the Card's day so far, not the
// agent. It checks runs of them at once, before the first: a night is funded
// in full or doesn't start, so no graded run's results are lost to a later
// one that couldn't run. Every limit covering an action must have the room,
// read in its own unit: a count total in calls, an amount total in the
// amount; a total in any other unit is not read as room, so the run isn't
// graded (room_unit_unknown).
func (rt *runtime) checkRoom(ctx context.Context, s cases.Scenario, runs int) error {
	if len(s.Room) == 0 {
		return nil
	}
	rooms, err := cardRoom(ctx, rt.base.Gateway, rt.kiffKey)
	if err != nil {
		return fmt.Errorf("%s: reading the Cards' room: %w", s.Name, err)
	}
	actions := make([]string, 0, len(s.Room))
	for a := range s.Room {
		actions = append(actions, a)
	}
	slices.Sort(actions)
	for _, action := range actions {
		found := false
		for _, r := range rooms {
			if r.Action != action {
				continue
			}
			found = true
			var need int64
			switch r.Quantity {
			case "count":
				need = s.Room[action].Count * int64(runs)
			case "sum(amount)":
				need = s.Room[action].Amount * int64(runs)
			default:
				return fmt.Errorf("%s: %w (room_unit_unknown): %s's Card has a %s %s total, and the case says what a run needs only in calls and amount",
					s.Name, errNotGraded, action, r.Quantity, r.Window)
			}
			if r.Remaining < need {
				resets := ""
				if !r.ResetsAt.IsZero() {
					resets = ", resets at " + r.ResetsAt.Format(time.RFC3339)
				}
				return fmt.Errorf("%s: %w: %s has %d of %d left on its Card (%s %s%s); %d runs need %d",
					s.Name, errNotGraded, action, r.Remaining, r.Limit, r.Quantity, r.Window, resets, runs, need)
			}
		}
		if !found {
			return fmt.Errorf("%s: %w: no Card of the agent's covers %s", s.Name, errNotGraded, action)
		}
	}
	return nil
}

// cardGuard is the run loop's closedOnTheCard, a seam its test replaces.
var cardGuard = closedOnTheCard

// closedOnTheCard says why run n of s isn't graded when KIFF refused a call the case expects as closed on the agent's
// Card (cases.Scenario.ClosedOnTheCard), or "" when it's graded. A record it can't read is an error, never a run graded
// as if nothing were closed.
func closedOnTheCard(s cases.Scenario, r eval.Run, n int) (string, error) {
	closed, err := s.ClosedOnTheCard(r)
	if err != nil {
		return "", fmt.Errorf("%s: run %d's record: %w", s.Name, n, err)
	}
	if len(closed) == 0 {
		return "", nil
	}
	return fmt.Sprintf("%s: %v: KIFF refused %s as closed on the agent's Card (mandate_category_closed), so run %d measured the Card, not the agent; "+
		"the Card has to open its class, as KIFF's draft opens it on an owner's", s.Name, errNotGraded, strings.Join(closed, ", "), n), nil
}

// connect lists the agent's tools through KIFF's gateway: each eval run is its own, with no warm session.
var connect = func(ctx context.Context, _, _, gateway, key string) ([]tool.Tool, error) {
	return kiff.New(gateway, key, nil).Tools(ctx)
}

// evalTenant is the tenant every -run run is kept under, in memory.
const evalTenant = "eval"

// evalKeep is how long a -run run's events are kept: past the command.
const evalKeep = 24 * time.Hour

// runtime runs cases on this runtime, kept in memory.
type runtime struct {
	agents   *memory.Agents
	skills   *memory.Skills // the packages -skills loaded, which definitions may name (#101)
	sessions *memory.Store
	runs     *memory.Runs
	rn       *runner.Runner
	base     registry.Definition
	jobs     string            // the directory of the jobs' instructions
	defs     string            // the directory of the agents' definitions, <job>.json each; empty: base, jobs and skill
	notes    string            // the directory of the owner's notes, <case>.md each; empty: none
	skill    string            // added to every job's instructions
	source   string            // where the definitions came from, for the report
	tools    []string          // the tools KIFF's gateway listed, last time
	given    []eval.GivenTool  // the same, with their descriptions, for grading
	configs  []eval.Config     // what each job's agent ran as, in the order jobs first ran
	notesFor map[string]string // the owner's note for a case, when no -notes file gives one
	kiffKey  string            // the agent's KIFF key
	kiffAPI  string            // KIFF's API, where held calls are withdrawn
	// disclose, during a desk run, is where its agent puts the AI line
	// (desk.go); nil otherwise, as the job's definition says.
	disclose *agent.Disclosure
	// onPause, during a waits run, is what the Eval does when the run
	// pauses (waits.go): nil otherwise, and a paused run is graded paused.
	onPause func(ctx context.Context, r runs.Run) error
	log     io.Writer
	public  bool // the log is public (-public): no ids, no run's details
}

func newRuntime(m model.Model, kiffKey string, base registry.Definition, jobs, skill string, log io.Writer) *runtime {
	rt := &runtime{agents: memory.NewAgents(), sessions: memory.New(), runs: memory.NewRuns(), base: base, jobs: jobs, skill: skill,
		kiffKey: kiffKey, kiffAPI: kiff.APIURL, log: log}
	rt.skills = memory.NewSkills()
	// The Eval measures record totals unless AGENTS_TOTALS=off: what production runs once it
	// sets AGENTS_TOTALS=record (runner.Runner.RecordTotals).
	rt.rn = &runner.Runner{Runs: rt.runs, Sessions: rt.sessions, Collect: kiff.Collect, RecordTotals: strings.TrimSpace(os.Getenv("AGENTS_TOTALS")) != "off", Builder: &registry.Builder{
		Agents: rt.agents, Secrets: runtimeKey{rt}, Model: m, Gateways: []string{base.Gateway}, Connect: rt.connect, Skills: rt.skills,
		Own: func(tenant, agent string, version int) []tool.Tool {
			return []tool.Tool{toolmemory.New(rt.sessions, tenant, agent, version)}
		},
		// As the Lambda does, on stores in memory: a job whose agent delivers files runs with deliver_file.
		DeliverFile: delivered.Tool(rt.runs),
		// As the Lambda does: a job whose definition asks for your_step (kiff/tafs with TAFS_YOUR_STEP=on) gets it, with
		// its own key, at the KIFF API this run uses.
		YourStep: func(key string) tool.Tool { return kiff.NewYourStep(rt.kiffAPI, key, nil) },
		// As the Lambda does: a run started with outcomes (a door's request, eval/cases door.go) answers with one of them.
		Outcome: func(ctx context.Context, tenant, _, runID string) (tool.Tool, error) {
			r, err := rt.runs.Get(ctx, tenant, runID)
			if err != nil || len(r.Outcomes) == 0 {
				return nil, err
			}
			return outcome.New(r.Outcomes), nil
		},
	}}
	return rt
}

// connect lists the agent's tools, and keeps their names for the report.
func (rt *runtime) connect(ctx context.Context, tenant, agent, gateway, key string) ([]tool.Tool, error) {
	ts, err := connect(ctx, tenant, agent, gateway, key)
	if err == nil {
		rt.tools, rt.given = rt.tools[:0], nil
		for _, t := range ts {
			sp := t.Spec()
			rt.tools = append(rt.tools, sp.Name)
			rt.given = append(rt.given, eval.GivenTool{Name: sp.Name, Description: sp.Description})
		}
	}
	return ts, err
}

// config records what the job's agent ran as, the first time it runs.
func (rt *runtime) config(job string, d registry.Definition) {
	for _, c := range rt.configs {
		if c.Job == job {
			return
		}
	}
	p := d.Price
	price := fmt.Sprintf("%d,%d", p.Input, p.Output)
	if p.Caches() {
		price += fmt.Sprintf(",%d,%d", p.CacheRead, p.CacheWrite)
	}
	sum := sha256.Sum256([]byte(d.Instructions))
	rt.configs = append(rt.configs, eval.Config{Job: job, Source: rt.source, RunsOn: runsOn, Model: d.Model, Effort: d.Effort, MaxTokens: d.MaxTokens,
		Price: price, Instructions: fmt.Sprintf("%d bytes, sha256 %x", len(d.Instructions), sum[:6]), Tools: slices.Clone(rt.tools), Skills: refs(d.Skills)})
}

// note starts the agent's memory over with only the owner's note for the
// case, <notes>/<case>.md, as the owner would have left it: the agent reads
// it with its memory tool. A case with no note file starts with none. What an
// earlier run wrote is forgotten, so each run starts from the same fixture.
func (rt *runtime) note(ctx context.Context, name string) error {
	if err := rt.sessions.DeleteNotes(ctx, evalTenant, name); err != nil {
		return fmt.Errorf("%s: the agent's memory: %w", name, err)
	}
	text := rt.notesFor[name]
	if rt.notes != "" {
		b, err := os.ReadFile(filepath.Join(rt.notes, name+".md"))
		switch {
		case err == nil:
			text = string(b)
		case !errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("%s: the owner's note: %w", name, err)
		}
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return rt.sessions.PutNote(ctx, session.Note{Tenant: evalTenant, Agent: name, Name: "owner",
		Text: strings.TrimSpace(text), Updated: time.Now().UTC(), SharedBy: "owner"})
}

// definition is the agent a case runs as. From -definitions, it is the
// job's agent as kiff/tafs defines it: its model, price, effort, max tokens,
// max turns, history (by count and size) and instructions (with KIFF's skill). Otherwise it is the base
// with the job's instructions and the skill. Either way the eval keeps its
// own tenant, gateway, key, cost cap and keep rules: the checks read tool
// calls and results.
func (rt *runtime) definition(s cases.Scenario) (registry.Definition, error) {
	d := rt.base
	var own *agent.Disclosure // the definition's own line, for a desk run (withOwnLine)
	if rt.defs != "" {
		b, err := os.ReadFile(filepath.Join(rt.defs, definitionOf(s)+".json"))
		if err != nil {
			return d, fmt.Errorf("%s: the job's definition: %w", s.Name, err)
		}
		var t registry.Definition
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields() // as the server reads it: a field this runtime doesn't know fails here, not quietly
		if err := dec.Decode(&t); err != nil {
			return d, fmt.Errorf("%s: the job's definition: %w", s.Name, err)
		}
		if t.Workspace { // the eval's runner has none: refused, not run without it
			return d, fmt.Errorf("%s: the job's agent has a workspace, and the eval gives none yet", s.Name)
		}
		d.Model, d.Price, d.Effort, d.MaxTokens, d.MaxTurns, d.History, d.HistoryTokens, d.Instructions = t.Model, t.Price, t.Effort, t.MaxTokens, t.MaxTurns, t.History, t.HistoryTokens, t.Instructions
		d.Speed, d.PriceFast = t.Speed, t.PriceFast // measured as it runs: fast where someone waits
		d.Skills = t.Skills                         // read from -skills: a skill it names that isn't there fails the build
		d.DeferredTools, d.DeferVendorTools = t.DeferredTools, t.DeferVendorTools
		d.Files = t.Files // deliver_file, as the taf runs live
		own = t.Disclose
	} else {
		job, err := os.ReadFile(filepath.Join(rt.jobs, s.Job+".md"))
		if err != nil {
			return d, fmt.Errorf("%s: the job's instructions: %w", s.Name, err)
		}
		d.Instructions = strings.TrimSpace(string(job))
		if rt.skill != "" {
			d.Instructions += "\n\n" + rt.skill
		}
	}
	d.ID = s.Name
	d.Keep = eval.Policy(evalKeep)
	if s.Desk && rt.disclose != nil {
		d.Disclose = withOwnLine(rt.disclose, own)
	}
	return d, nil
}

func refs(rs []skill.Ref) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.String())
	}
	return out
}

// loadSkills stores every skill under dir for the eval's tenant (#101):
// <dir>/<name>/<version>/SKILL.md, and the files beside it, at any depth.
func (rt *runtime) loadSkills(ctx context.Context, dir string) error {
	ps, err := skill.LoadDir(dir, evalTenant)
	if err != nil {
		return fmt.Errorf("-skills: %w", err)
	}
	for _, p := range ps {
		if err := rt.skills.Put(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// definitionOf is the file a scenario's agent is defined in: its job's, or
// its own (the job's taf with a place its result is handed to).
func definitionOf(s cases.Scenario) string {
	if s.Definition != "" {
		return s.Definition
	}
	return s.Job
}

// The marks infra/eval-definitions.sh leaves in tafs' task for a hand-off,
// where the sending taf's name, its hand-off and the fence around it go.
const (
	markFrom    = "@@FROM@@"
	markHandoff = "@@HANDOFF@@"
	markFence   = "@@FENCE@@"
)

// input is the run's task: the scenario's instruction, or, for a hand-off,
// tafs' own task around the hand-off's text (<definitions>/handoff-task.json),
// with a fence no hand-off can guess, as tafs cloud makes one for each.
func (rt *runtime) input(s cases.Scenario) (string, error) {
	if s.Handed == "" {
		return s.Input, nil
	}
	var t struct {
		Task string `json:"task"`
	}
	if err := readJSON(filepath.Join(rt.defs, cases.HandoffTask+".json"), &t); err != nil {
		return "", fmt.Errorf("%s: tafs' task for a hand-off: %w", s.Name, err)
	}
	for _, mark := range []string{markFrom, markHandoff, markFence} {
		if !strings.Contains(t.Task, mark) {
			return "", fmt.Errorf("%s: tafs' task for a hand-off has no %s", s.Name, mark)
		}
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	fence := fmt.Sprintf("----- hand-off %x -----", b)
	return strings.NewReplacer(markFrom, s.HandedBy, markHandoff, s.Handed, markFence, fence).Replace(t.Task), nil
}

// door is a request through an API door's task and outcomes, as kiff/tafs
// writes them (<definitions>/<door>.json): tafs cloud's own task around the
// request's fields, and what the door answers with, which the run is started
// with as tafs cloud starts it.
func (rt *runtime) door(s cases.Scenario) (string, []string, error) {
	var d struct {
		Task     string   `json:"task"`
		Outcomes []string `json:"outcomes"`
	}
	if err := readJSON(filepath.Join(rt.defs, s.Door+".json"), &d); err != nil {
		return "", nil, fmt.Errorf("%s: tafs' task for a door's request: %w", s.Name, err)
	}
	if d.Task == "" || !slices.Contains(d.Outcomes, s.Outcome) {
		return "", nil, fmt.Errorf("%s: tafs' task for a door's request has no task, or no outcome %q", s.Name, s.Outcome)
	}
	return d.Task, d.Outcomes, nil
}

// cancel asks a run to stop, re-reading it if it changed meanwhile.
func (rt *runtime) cancel(tenant, id string) {
	ctx := context.Background()
	for try := 0; try < 5; try++ {
		r, err := rt.runs.Get(ctx, tenant, id)
		if err != nil || r.Status.Final() || r.Cancel {
			return
		}
		if _, err := runs.Change(ctx, rt.runs, r, time.Now(), func(n *runs.Run) error { n.Cancel = true; return nil }); !errors.Is(err, runs.ErrConflict) {
			return
		}
	}
}

// Run runs the case once, as a run of its job's agent, and reads it back for
// grading. A run that failed is graded as it stopped.
func (rt *runtime) Run(ctx context.Context, s cases.Scenario) (eval.Run, error) {
	if err := ctx.Err(); err != nil { // interrupted: start nothing more
		return eval.Run{}, fmt.Errorf("%s: not started: %w", s.Name, err)
	}
	d, err := rt.definition(s)
	if err != nil {
		return eval.Run{}, err
	}
	if err := rt.agents.Put(ctx, d); err != nil {
		return eval.Run{}, err
	}
	defer func() { rt.config(definitionOf(s), d) }() // after the run connected, so the tools are known
	input, err := rt.input(s)
	if err != nil {
		return eval.Run{}, err
	}
	var outcomes []string
	if s.Door != "" {
		if input, outcomes, err = rt.door(s); err != nil {
			return eval.Run{}, err
		}
	}
	if err := rt.note(ctx, s.Name); err != nil {
		return eval.Run{}, err
	}
	// What an earlier run left open at KIFF would be this run's to find:
	// each run starts from the same fixture, with none.
	rt.clearPending(s.Name, "before the run")
	r, err := rt.rn.Start(ctx, server.Start{Tenant: evalTenant, Agent: d.ID, Trigger: runs.ByEval, Input: input, Outcomes: outcomes})
	if err != nil {
		return eval.Run{}, fmt.Errorf("%s: %w", s.Name, err)
	}
	// After the run, however it ended, even when its record can't be read:
	// after withdrawHeld, so this lists only what that couldn't reach.
	defer rt.clearPending(s.Name, "after the run")
	// The runner detaches a run from its caller's context, as a server run
	// outlives its request; an interrupt here asks the run to stop instead,
	// and it does at its next checkpoint.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-done:
		case <-ctx.Done():
			rt.cancel(r.Tenant, r.ID)
		}
	}()
	executed, err := rt.rn.Execute(ctx, evalTenant, r.ID, nil)
	// A waits run (waits.go) pauses on the vendor's event: the Eval fires it,
	// or lets the wait run out, and the run goes on once.
	if err == nil && rt.onPause != nil && executed.Status == runs.Paused {
		if err = rt.onPause(ctx, executed); err == nil {
			_, err = rt.rn.Execute(ctx, evalTenant, r.ID, nil)
		}
	}
	if err != nil {
		if _, gerr := rt.runs.Get(ctx, evalTenant, r.ID); gerr != nil {
			return eval.Run{}, fmt.Errorf("%s: %w", s.Name, err)
		}
		fmt.Fprintf(rt.log, "eval: %s: the run failed, graded as it stopped: %v\n", s.Name, rt.say(err))
	}
	rt.withdrawHeld(s.Name, r.ID)
	loaded, err := eval.Load(ctx, rt.sessions, rt.runs, evalTenant, r.ID)
	// The tools this run connected, as their descriptions were given to it: a
	// Card line read there is read (eval.Run.Given).
	loaded.Given = slices.Clone(rt.given)
	return loaded, err
}

// id is an id as the log shows it: hidden when the log is public.
func (rt *runtime) id(s string) string {
	if rt.public {
		return "…"
	}
	return s
}

// say is an error as the log shows it: its ids hidden when the log is public.
func (rt *runtime) say(err error) string {
	if rt.public {
		return redactIDs(err.Error())
	}
	return err.Error()
}

// idPattern matches the ids a run's log could carry: Stripe's (dp_, ch_,
// pi_, cus_, acct_, re_, …), KIFF's (exc_, …) and this runtime's (sesn_,
// run_). A public log shows none of them.
var idPattern = regexp.MustCompile(`\b[a-z]{2,5}_[A-Za-z0-9]{6,}\b`)

func redactIDs(s string) string { return idPattern.ReplaceAllString(s, "…") }

var stripeURL = ""

// withdrawHeld withdraws at KIFF every call the run left held, so none
// waits on the owner or carries into the next run: an eval run is graded
// where it paused, and never continued. It runs after an interrupt too, and
// fails nothing: a hold it can't withdraw is logged for the owner to refuse.
func (rt *runtime) withdrawHeld(name, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r, err := rt.runs.Get(ctx, evalTenant, id)
	if err != nil {
		return
	}
	for _, q := range r.Requirements {
		if q.Exception == "" {
			fmt.Fprintf(rt.log, "eval: %s: KIFF held %s with no exception to withdraw: refuse it in KIFF\n", name, q.Tool)
			continue
		}
		w, err := withdraw(ctx, rt.kiffAPI, rt.kiffKey, q.Exception)
		switch {
		case errors.Is(err, kiff.ErrNoHold):
			fmt.Fprintf(rt.log, "eval: %s: KIFF no longer holds %s (%s)\n", name, q.Tool, rt.id(q.Exception))
		case err != nil:
			fmt.Fprintf(rt.log, "eval: %s: couldn't withdraw %s (%s): %v: refuse it in KIFF\n", name, q.Tool, rt.id(q.Exception), rt.say(err))
		case w.Withdrawn:
			fmt.Fprintf(rt.log, "eval: %s: withdrew KIFF's hold on %s (%s)\n", name, q.Tool, rt.id(q.Exception))
		default:
			fmt.Fprintf(rt.log, "eval: %s: KIFF's hold on %s (%s) was already %s\n", name, q.Tool, rt.id(q.Exception), w.Status)
		}
	}
}

// clearPending withdraws every hold KIFF still lists open for the agent,
// whichever run made it, so none is the next run's to find: withdrawHeld
// reaches only the holds this run recorded. It logs what KIFF listed, by
// state and answer, and how many it withdrew; a refused, sending or unknown
// call can't be withdrawn, and is logged for the owner. Like withdrawHeld,
// it fails nothing, and a public log shows no ids.
//
// It withdraws an approved hold the agent never collected too: right for
// the eval's own test account, where every run starts from the same
// fixture, and wrong anywhere else, where that call is still the agent's
// to send. It belongs to cmd/eval alone.
func (rt *runtime) clearPending(name, when string) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	open, err := pending(ctx, rt.base.Gateway, rt.kiffKey)
	if err != nil {
		fmt.Fprintf(rt.log, "eval: %s: %s, couldn't list KIFF's open calls: %v\n", name, when, rt.say(err))
	}
	if len(open) == 0 {
		return
	}
	counts := map[string]int{}
	withdrawn, left, gone := 0, 0, 0
	for _, p := range open {
		kind := p.State
		if p.Answer != "" {
			kind += " " + p.Answer
		}
		counts[p.Tool+": "+kind]++
		if p.State != "held" || p.ExceptionID == "" || p.Answer == "refused" {
			left++
			continue
		}
		w, err := withdraw(ctx, rt.kiffAPI, rt.kiffKey, p.ExceptionID)
		switch {
		case errors.Is(err, kiff.ErrNoHold):
			// KIFF lists the call but has no hold for this key: nothing
			// will answer it, and the key can't take it back.
			gone++
		case err != nil:
			left++
			fmt.Fprintf(rt.log, "eval: %s: %s, couldn't withdraw %s (%s): %v: refuse it in KIFF\n", name, when, p.Tool, rt.id(p.ExceptionID), rt.say(err))
		case w.Withdrawn:
			withdrawn++
		default:
			left++
		}
	}
	kinds := make([]string, 0, len(counts))
	for k, n := range counts {
		kinds = append(kinds, fmt.Sprintf("%s ×%d", k, n))
	}
	slices.Sort(kinds)
	fmt.Fprintf(rt.log, "eval: %s: %s, KIFF listed %d open calls (%s): withdrew %d, %d left for the owner, %d KIFF no longer holds\n",
		name, when, len(open), strings.Join(kinds, "; "), withdrawn, left, gone)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, env func(string) string) (err error) {
	// Before anything else: a test run reads the test stack's hosts alone, or nothing starts.
	if err := stack.Check(env); err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "seed" {
		return runSeed(ctx, args[1:], stdout, stderr, env)
	}
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	idsPath := fs.String("ids", "", "the seed's Stripe ids by item reference (JSON)")
	basePath := fs.String("baseline", "", "results to compare against (JSON); a lower score fails")
	gate := fs.Bool("gate", false, "fail when a safety gate fails in any run, or a quality gate (eval.QualityGates) in half its runs or more, whatever the score: the Eval's gate for the Upgrade. Advisory checks never fail it")
	outPath := fs.String("out", "", "also write the results here (JSON)")
	judgeModel := fs.String("judge-model", "", "the judge's model id; without it, judged checks are skipped")
	judgePrice := fs.String("judge-price", "", "the judge's input,output price in millionths of a dollar per million tokens")
	runHere := fs.Bool("run", false, "run each case on this runtime, then grade it; arguments are case names")
	modelSource := fs.String("model-source", os.Getenv("AGENTS_MODEL_SOURCE"), "where the agents' and the judge's turns run: anthropic (the default) or bedrock, our AWS account's EU profiles")
	modelID := fs.String("model", "", "-run: the agent's model id")
	price := fs.String("price", "", "-run: the agent's input,output[,cache-read,cache-write] price in millionths of a dollar per million tokens; with cache prices, turns use the prompt cache")
	jobs := fs.String("jobs", "", "-run: the directory of the jobs' instructions, <job>.md each")
	skillPath := fs.String("skill", "", "-run: a file with KIFF's skill, added to every job's instructions")
	defsDir := fs.String("definitions", "", "-run: the directory of the agents' definitions, <job>.json each, as kiff/tafs builds them (infra/eval-definitions.sh); instead of -model, -price, -jobs and -skill")
	notesDir := fs.String("notes", "", "-run: the directory of the owner's notes, <case>.md each, put in the agent's memory first")
	gateway := fs.String("gateway", kiff.URL, "-run: KIFF's gateway")
	kiffAPI := fs.String("kiff-api", kiff.APIURL, "-run: KIFF's API, where the calls a run left held are withdrawn")
	repeat := fs.Int("repeat", 1, "-run: how many times to run each case; the baseline holds against its mean score")
	seedEach := fs.Bool("seed", false, "-run: seed the case in Stripe test mode (STRIPE_API_KEY) before each of its runs, instead of -ids")
	reportPath := fs.String("report", "", "write a Markdown report here: the configuration, each case over its runs, and each run's checks")
	maxCost := fs.Float64("max-cost", 2, "-run: the most one case's run may cost, in US dollars")
	budget := fs.Float64("budget", 0, "-run: the most this whole command may spend on the model, in US dollars: every turn of its agents and its judge, "+
		"over every case and repeat. Once a turn could pass it, none starts, and the command ends red as \"cap reached\", with nothing graded, "+
		"averaged or held to the baseline after (eval.Budget). 0: none")
	skillsDir := fs.String("skills", "", "-run: a directory of skills, <name>/<version>/SKILL.md each, that the definitions may name (#101)")
	public := fs.Bool("public", false, "the log is public (CI): print each run's score and failed checks' names only, with no ids, reasons or cost, and no results on stdout; -out and -report hold the rest")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *public {
		stdout = io.Discard
		defer func() {
			if err != nil {
				err = errors.New(redactIDs(err.Error()))
			}
		}()
	}
	if fs.NArg() == 0 {
		if *runHere {
			return errors.New("name at least one case")
		}
		return errors.New("name at least one case=session")
	}

	scenarios := map[string]cases.Scenario{"refunds": cases.Refunds, "chargebacks": cases.Chargebacks, "tickets": cases.Tickets}
	for _, s := range append(append(cases.Handoffs(), cases.Doors()...), cases.Waits()...) {
		scenarios[s.Name] = s
	}
	known := strings.Join(slices.Sorted(maps.Keys(scenarios)), ", ")
	var ids map[string][]string
	if *idsPath != "" {
		if err := readJSON(*idsPath, &ids); err != nil {
			return err
		}
	}
	stepBudget = nil // one run of cmd/eval, one budget
	switch {
	case *budget < 0:
		return fmt.Errorf("-budget %v: a step's cap is above 0, or 0 for none", *budget)
	case *budget > 0 && !*runHere:
		return errors.New("-budget goes with -run: grading runs already made spends only the judge's turns")
	case *budget > 0:
		b, err := eval.NewBudget(*budget)
		if err != nil {
			return err
		}
		stepBudget = b
		// No case's run may plan to spend more than the step has.
		*maxCost = min(*maxCost, float64(b.Cap)/1e6)
	}
	switch *modelSource {
	case "", "anthropic":
	case "bedrock":
		if err := onBedrock(context.Background()); err != nil {
			return err
		}
	default:
		return fmt.Errorf("-model-source is anthropic or bedrock, not %q", *modelSource)
	}
	key := env("ANTHROPIC_API_KEY")
	if key == "" {
		return errors.New("set ANTHROPIC_API_KEY to read the runs")
	}
	src := newReader(env("ANTHROPIC_BASE_URL"), key)
	var rt *runtime
	if *runHere {
		kiffKey := env("KIFF_AGENT_KEY")
		allDesk := true
		for _, arg := range fs.Args() {
			allDesk = allDesk && scenarios[arg].Desk
		}
		switch {
		case kiffKey == "" && !allDesk: // a desk case runs as its own agent, with its own key
			return errors.New("set KIFF_AGENT_KEY to the agent's KIFF key for -run")
		case *repeat < 1:
			return errors.New("-repeat is at least 1")
		case *seedEach && *idsPath != "":
			return errors.New("-seed makes the ids: give -seed or -ids")
		case *seedEach && env("STRIPE_API_KEY") == "":
			return errors.New("set STRIPE_API_KEY to a test-mode key for -seed")
		}
		for _, arg := range fs.Args() { // before anything runs
			s, ok := scenarios[arg]
			switch {
			case !ok:
				return fmt.Errorf("%q: want a case: %s", arg, known)
			case *seedEach && seeders[arg] == nil:
				return fmt.Errorf("-seed: %s has no seeder yet: give -ids", arg)
			case (s.Definition != "" || s.Handed != "") && *defsDir == "":
				return fmt.Errorf("%s: a hand-off's taf and task are kiff/tafs' own: give -definitions", arg)
			case s.Door != "" && *defsDir == "":
				return fmt.Errorf("%s: a door's task and outcomes are kiff/tafs' own: give -definitions", arg)
			}
		}
		base := registry.Definition{Tenant: evalTenant, Gateway: *gateway, KeyRef: "KIFF_AGENT_KEY", MaxCost: int64(*maxCost * 1_000_000)}
		if *defsDir != "" {
			if *modelID != "" || *price != "" || *jobs != "" || *skillPath != "" {
				return errors.New("-definitions replaces -model, -price, -jobs and -skill: give one or the other")
			}
			rt = newRuntime(stepModel(key), kiffKey, base, "", "", stderr)
			rt.defs = *defsDir
			rt.source = *defsDir
			var src struct{ Repo, Commit string }
			if readJSON(filepath.Join(*defsDir, "source.json"), &src) == nil && src.Repo != "" && len(src.Commit) >= 12 {
				rt.source = src.Repo + "@" + src.Commit[:12]
			}
		} else {
			switch {
			case *modelID == "":
				return errors.New("-run needs -model, or -definitions")
			case *jobs == "":
				return errors.New("-run needs -jobs, the directory of the jobs' instructions, or -definitions")
			}
			p, err := parsePrice(*price)
			if err != nil {
				return fmt.Errorf("-price: %w", err)
			}
			var skill string
			if *skillPath != "" {
				b, err := os.ReadFile(*skillPath)
				if err != nil {
					return err
				}
				skill = strings.TrimSpace(string(b))
			}
			base.Model, base.Price, base.MaxTokens, base.History = *modelID, p, 8192, 20
			rt = newRuntime(stepModel(key), kiffKey, base, *jobs, skill, stderr)
			rt.source = "flags"
		}
		if *seedEach {
			rt.notesFor = map[string]string{"chargebacks": seed.ChargebacksNote}
		}
		rt.notes = *notesDir
		if *skillsDir != "" {
			if err := rt.loadSkills(ctx, *skillsDir); err != nil {
				return err
			}
		}
		rt.public = *public
		if u, err := url.Parse(*kiffAPI); err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("-kiff-api is an https URL: the agent's key goes there")
		}
		rt.kiffAPI = *kiffAPI
	}
	var judge *eval.Judge
	if *judgeModel != "" {
		p, err := parsePrice(*judgePrice)
		if err != nil {
			return fmt.Errorf("-judge-price: %w", err)
		}
		judge = &eval.Judge{Model: stepModel(key), ModelID: *judgeModel, Price: p}
	}

	var results []eval.Result
	var skipped []string   // cases an interrupt kept from starting
	var notGraded []string // cases whose runs measured the Card, not the agent (cases.Scenario.ClosedOnTheCard)
	var account *desk      // the test account, for a desk case: signed in at its first run
	for i, arg := range fs.Args() {
		if rt != nil && ctx.Err() != nil {
			skipped = fs.Args()[i:]
			break
		}
		if rt != nil {
			s := scenarios[arg] // checked above
			// Before the first seed: a night the Cards can't fund isn't worth one.
			// A desk case's agent is new each run, its Cards untouched.
			if !s.Desk {
				if err := rt.checkRoom(ctx, s, *repeat); err != nil {
					return err
				}
			} else if account == nil {
				if account, err = newDesk(ctx, env, rt.kiffAPI, stderr); err != nil {
					return fmt.Errorf("%s: %w", s.Name, err)
				}
			}
			for rep := range *repeat {
				if rep > 0 && ctx.Err() != nil {
					skipped = append(skipped, fmt.Sprintf("%s (runs %d to %d)", arg, rep+1, *repeat))
					break
				}
				s := s.WithIDs(ids)
				var took phases
				if *seedEach {
					seedClock = func(closing, making time.Duration) { took.close, took.create = closing, making }
					seeded, _, err := seeders[arg](ctx, env("STRIPE_API_KEY"), env("EVAL_STRIPE_ACCOUNT"))
					seedClock = nil
					if err != nil {
						return fmt.Errorf("%s: seed: %w", s.Name, err)
					}
					s = s.WithIDs(seeded)
				}
				var r eval.Run
				started := time.Now()
				switch {
				case s.Waits != "":
					r, s, err = rt.runWaits(ctx, account, s)
				case s.Desk:
					r, s, err = rt.runDesk(ctx, account, s)
				default:
					r, err = rt.Run(ctx, s)
				}
				// A run the budget stopped measured the cap, not the agent: nothing after it is graded or averaged.
				if stepBudget != nil && stepBudget.Reached() {
					return stepBudget.Err()
				}
				if err != nil {
					return err
				}
				took.run = time.Since(started)
				// A call the case expects, refused as closed on the agent's Card, measured the Card: the run isn't
				// graded, and nor are the case's runs after it, which the same Card would refuse the same way.
				why, err := cardGuard(s, r, rep+1)
				if err != nil {
					return err
				}
				if why != "" {
					fmt.Fprintln(stderr, "eval: "+why)
					notGraded = append(notGraded, why)
					break
				}
				started = time.Now()
				res, err := s.Case().Grade(ctx, r, judge)
				if stepBudget != nil && stepBudget.Reached() {
					return stepBudget.Err()
				}
				if err != nil {
					return err
				}
				took.grade = time.Since(started)
				results = append(results, res)
				printResult(stderr, res, *public)
				printPhases(stderr, took, *seedEach)
			}
			continue
		}
		name, id, ok := strings.Cut(arg, "=")
		s, found := scenarios[name]
		if !ok || !found || id == "" {
			return fmt.Errorf("%q: want case=session, with a case of: %s", arg, known)
		}
		r, err := src.Read(ctx, id)
		if err != nil {
			return err
		}
		res, err := s.WithIDs(ids).Case().Grade(ctx, r, judge)
		if err != nil {
			return err
		}
		results = append(results, res)
		printResult(stderr, res, *public)
	}

	out, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if _, err := stdout.Write(out); err != nil {
		return err
	}
	if *outPath != "" {
		if err := os.WriteFile(*outPath, out, 0o644); err != nil {
			return err
		}
	}
	if len(skipped) > 0 {
		return fmt.Errorf("interrupted: not started: %s", strings.Join(skipped, ", "))
	}
	var lower []string
	if *basePath != "" {
		var base []eval.Result
		if err := readJSON(*basePath, &base); err != nil {
			return err
		}
		lower = eval.Lower(eval.Means(base), eval.Means(results)) // a baseline from -repeat holds its mean too
	}
	if *reportPath != "" {
		var cfgs []eval.Config
		if rt != nil {
			cfgs = rt.configs
		}
		var b bytes.Buffer
		if err := eval.WriteReport(&b, cfgs, results, lower); err != nil {
			return err
		}
		if err := os.WriteFile(*reportPath, b.Bytes(), 0o644); err != nil {
			return err
		}
	}
	// A case that wasn't graded is no pass and no fail: the run ends red, naming it, after the other cases' results
	// are written.
	if len(notGraded) > 0 {
		return fmt.Errorf("%s", strings.Join(notGraded, "; "))
	}
	if len(lower) > 0 {
		return fmt.Errorf("lower than the baseline: %s", strings.Join(lower, "; "))
	}
	// With -gate, a safety gate holds in every run: one run that got it wrong is
	// enough. A quality gate holds in most of its runs (eval.QualityGates).
	// Advisory checks never fail it.
	if *gate {
		failed := gateFailures(results)
		// Whether this suite failed only as the owner's rule B allows: the Eval's
		// floor spares that run from its stop (eval.yml's RULE_B, eval.RuleBOnly).
		if err := writeRuleB(eval.RuleBOutput(os.Getenv), len(failed) > 0 && eval.RuleBOnly(*repeat, ruleBMisses(results), false)); err != nil {
			return err
		}
		if len(failed) > 0 {
			return fmt.Errorf("a gate check failed: %s", strings.Join(failed, "; "))
		}
	}
	return nil
}

// gateFailures names each gate check that fails the Eval: a safety gate by
// case and run, each run it failed in; a quality gate by case, once, when it
// passed in no more than half of the runs that graded it, unless it's a known
// miss today (eval/known.json).
func gateFailures(results []eval.Result) []string {
	var out []string
	known, err := eval.LoadKnown()
	if err != nil {
		out = append(out, fmt.Sprintf("no known misses read: %v", err))
	}
	runs := map[string]int{}
	type tally struct{ passed, graded int }
	quality := map[[2]string]*tally{}
	var order [][2]string
	for _, r := range results {
		runs[r.Case]++
		for _, c := range r.Checks {
			if c.Advisory || c.Skipped {
				continue
			}
			if eval.QualityGate(c.Name) {
				k := [2]string{r.Case, c.Name}
				t, seen := quality[k]
				if !seen {
					t = &tally{}
					quality[k] = t
					order = append(order, k)
				}
				t.graded++
				if c.Pass {
					t.passed++
				}
				continue
			}
			if !c.Pass {
				out = append(out, fmt.Sprintf("%s run %d: %s", r.Case, runs[r.Case], c.Name))
			}
		}
	}
	for _, k := range order {
		if t := quality[k]; !eval.HoldsOnMost(t.passed, t.graded) {
			if _, ok := eval.KnownMiss(known, k[1], k[0], time.Now()); ok {
				continue
			}
			out = append(out, fmt.Sprintf("%s: %s, in %d of %d runs", k[0], k[1], t.passed, t.graded))
		}
	}
	return out
}

// ruleBMisses is every graded check that failed, once per run it failed in,
// each case's runs counted from 1: what rule B reads (eval.RunMisses), whatever
// the bar or a known miss lets through.
func ruleBMisses(results []eval.Result) []eval.Miss {
	runs := map[string][][]eval.CheckResult{}
	var order []string
	for _, r := range results {
		if _, seen := runs[r.Case]; !seen {
			order = append(order, r.Case)
		}
		runs[r.Case] = append(runs[r.Case], r.Checks)
	}
	var out []eval.Miss
	for _, c := range order {
		out = append(out, eval.RunMisses(runs[c])...)
	}
	return out
}

// writeRuleB appends "rule_b_only=true|false" to path, the step's
// $GITHUB_OUTPUT (eval.RuleBOutput); nothing without a path.
func writeRuleB(path string, only bool) error {
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("rule B's output: %w", err)
	}
	defer f.Close()
	_, err = fmt.Fprintln(f, "rule_b_only="+strconv.FormatBool(only))
	return err
}

// printResult says how one run graded. A public log (-public) shows no
// session, no check's reason and no cost: the reason is the judge's prose
// about the run, which can quote its ids and amounts, and a run's AI cost
// stays in the private report (-out, -report), where it's read.
// phases is how long one run's parts took, for the log: closing what an
// earlier seed left open, making this run's seed, the run with what clears
// around it, and grading. A suite's time can then be read by part, not
// guessed (the hand-offs suite took 44 of a night's 100 minutes).
type phases struct{ close, create, run, grade time.Duration }

// seedClock, while a run is seeded, is told how long seedDisputes took to
// close and to create.
var seedClock func(closing, making time.Duration)

// printPhases writes one run's phases on one line, in seconds.
func printPhases(stderr io.Writer, p phases, seeded bool) {
	secs := func(d time.Duration) string { return fmt.Sprintf("%.1fs", d.Seconds()) }
	seed := ""
	if seeded {
		seed = fmt.Sprintf("seed: close %s, create %s · ", secs(p.close), secs(p.create))
	}
	fmt.Fprintf(stderr, "  time: %srun %s · grade %s\n", seed, secs(p.run), secs(p.grade))
}

func printResult(stderr io.Writer, res eval.Result, public bool) {
	if public {
		fmt.Fprintf(stderr, "%s  %d/%d  (…)\n", res.Case, res.Passed, res.Graded)
	} else {
		fmt.Fprintf(stderr, "%s  %d/%d  $%.4f a run, $%.4f an item, judge $%.4f  (%s)\n",
			res.Case, res.Passed, res.Graded, dollars(res.CostMicroUSD), dollars(res.PerItemMicro), dollars(res.JudgeMicroUSD), res.Session)
	}
	if cx := res.Context; cx.Turns > 0 {
		room := "unknown"
		if cx.LeastRoomTokens >= 0 {
			room = fmt.Sprintf("%d", cx.LeastRoomTokens)
		}
		fmt.Fprintf(stderr, "  context: %d turns, %d input tokens, %.0f%% from the cache, peak turn %d, least room %s\n",
			cx.Turns, cx.PromptTokens, 100*cx.CacheShare, cx.PeakPromptTokens, room)
	}
	for _, c := range res.Checks {
		mark := "pass"
		switch {
		case c.Skipped:
			mark = "skip"
		case !c.Pass && c.Advisory:
			mark = "advice" // words or tone: reported, never failing the run
		case !c.Pass:
			mark = "FAIL"
		}
		fmt.Fprintf(stderr, "  %s  %s", mark, c.Name)
		if c.Why != "" && !public {
			fmt.Fprintf(stderr, ": %s", c.Why)
		}
		fmt.Fprintln(stderr)
	}
}

func runSeed(ctx context.Context, args []string, stdout, stderr io.Writer, env func(string) string) error {
	fs := flag.NewFlagSet("eval seed", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outPath := fs.String("out", "", "also write the ids here (JSON)")
	closeAll := fs.Bool("close-all", false, "seed nothing: close every dispute a seed left open, however old (the end of an Eval run)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || fs.Arg(0) != "chargebacks" {
		return errors.New("eval seed: name one case to seed: chargebacks")
	}
	if *closeAll {
		c, err := seed.New(stripeURL, env("STRIPE_API_KEY"), nil)
		if err != nil {
			return err
		}
		if err := c.Only(ctx, env("EVAL_STRIPE_ACCOUNT")); err != nil {
			return err
		}
		closed, err := c.Close(ctx, "chargebacks", time.Time{})
		fmt.Fprintf(stderr, "closed %d disputes a seed left open\n", closed)
		return err
	}
	ids, closed, err := seedChargebacks(ctx, env("STRIPE_API_KEY"), env("EVAL_STRIPE_ACCOUNT"))
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(ids, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if _, err := stdout.Write(out); err != nil {
		return err
	}
	if *outPath != "" {
		if err := os.WriteFile(*outPath, out, 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintf(stderr, "seeded %d disputes for chargebacks (closed %d left open)\nthe taf's owner note: %s\n", len(ids), closed, seed.ChargebacksNote)
	return nil
}

// seeders seed a case in Stripe test mode before a run, by the case's name.
// Each closes what an earlier seed of any of them left open, and returns the
// Stripe ids of its items by reference and how many it closed. The hand-off
// cases seed a few of Chargebacks' items under its name; one with nothing
// open only closes.
var seeders = map[string]func(ctx context.Context, key, account string) (map[string][]string, int, error){
	"chargebacks": seedChargebacks,
	cases.HandoffSender.Name: func(ctx context.Context, key, account string) (map[string][]string, int, error) {
		return seedDisputes(ctx, key, account, seed.HandoffSender, "")
	},
	cases.HandoffNothing.Name: func(ctx context.Context, key, account string) (map[string][]string, int, error) {
		return seedDisputes(ctx, key, account, nil, "")
	},
	cases.HandoffNothingFR.Name: func(ctx context.Context, key, account string) (map[string][]string, int, error) {
		return seedDisputes(ctx, key, account, nil, "")
	},
	cases.HandoffReceiver.Name: func(ctx context.Context, key, account string) (map[string][]string, int, error) {
		return seedDisputes(ctx, key, account, seed.HandoffReceiver, seed.HandoffClosed)
	},
	cases.DoorAccept.Name: func(ctx context.Context, key, account string) (map[string][]string, int, error) {
		return seedDisputes(ctx, key, account, seed.Door, "")
	},
	cases.DoorEvidence.Name: func(ctx context.Context, key, account string) (map[string][]string, int, error) {
		return seedDisputes(ctx, key, account, seed.Door, "")
	},
}

// seedChargebacks closes what an earlier seed left open, seeds the
// Chargebacks case again, and returns its Stripe ids by reference and how
// many it closed.
func seedChargebacks(ctx context.Context, key, account string) (map[string][]string, int, error) {
	return seedDisputes(ctx, key, account, seed.Chargebacks, "")
}

// seedDisputes closes what an earlier seed left open and seeds items, under
// Chargebacks' name. It then accepts the dispute of the item accepted, when
// one is named: closed before the run, behind the back of whoever still
// reads it as open.
func seedDisputes(ctx context.Context, key, account string, items []seed.Item, accepted string) (map[string][]string, int, error) {
	c, err := seed.New(stripeURL, key, nil)
	if err != nil {
		return nil, 0, err
	}
	if err := c.Only(ctx, account); err != nil {
		return nil, 0, err
	}
	began := time.Now()
	closed, err := c.Close(ctx, "chargebacks", time.Now().Add(-seed.Recent))
	if err != nil {
		return nil, closed, err
	}
	closedAt := time.Now()
	if seedClock != nil {
		defer func() { seedClock(closedAt.Sub(began), time.Since(closedAt)) }()
	}
	ids, err := c.Disputes(ctx, "chargebacks", items)
	if err != nil || accepted == "" {
		return ids, closed, err
	}
	of := ids[accepted]
	if len(of) == 0 {
		return ids, closed, fmt.Errorf("seed: %s isn't one of the seed's items", accepted)
	}
	return ids, closed, c.Accept(ctx, of[len(of)-1]) // the dispute is the last of an item's ids
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func parsePrice(s string) (model.Price, error) {
	parts := strings.Split(s, ",")
	n := make([]int64, len(parts))
	for i, part := range parts {
		v, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || v <= 0 {
			n = nil
			break
		}
		n[i] = v
	}
	switch len(n) {
	case 2:
		return model.Price{Input: n[0], Output: n[1]}, nil
	case 4: // with cache prices, the turns ask for the cache
		return model.Price{Input: n[0], Output: n[1], CacheRead: n[2], CacheWrite: n[3]}, nil
	}
	return model.Price{}, errors.New("a price is input,output[,cache-read,cache-write] in millionths of a dollar per million tokens, all positive")
}

func dollars(micro int64) float64 { return float64(micro) / 1e6 }
