package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
)

// An agent's versions (kiff/tafs#107): each one kept, any one live, and a
// trial of one that sends nothing.
//
//	GET  /agents/{id}/versions              {"versions": [Version…]}, oldest first
//	POST /agents/{id}/versions              {definition, note, by, draft, revisions} → {"n"}; live unchanged
//	GET  /agents/{id}/versions/{n}          {"version", "definition"}: one version, with its definition
//	POST /agents/{id}/versions/{n}/pending  {draft?} → {"switching"}: the switch to n begins
//	POST /agents/{id}/versions/{n}/live     {cards?} → {"live": n}; ends a switch to n, and records the Cards it runs under
//	DELETE /agents/{id}/switching           → {"cancelled": true|false}
//	POST /agents/{id}/versions/{n}/trial    {input} → {"run"}, at once; it runs in the background
//	GET  /agents/{id}/trials/{run_id}       {"run", "writes"}: KIFF's decisions so far

// versionBody is what POST /agents/{id}/versions takes.
type versionBody struct {
	Definition registry.Definition `json:"definition"`
	Note       string              `json:"note"`
	By         string              `json:"by"`
	ByKind     string              `json:"by_kind,omitempty"`
	Draft      string              `json:"draft,omitempty"`
	Revisions  []string            `json:"revisions,omitempty"`
}

// MaxNote bounds a version's note: what changed, in plain words.
const MaxNote = 2000

func (s *Server) listVersions(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	vs, err := s.Agents.Versions(ctx, c.Tenant, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	out := map[string]any{"versions": viewVersions(vs)}
	sw, on, err := registry.SwitchUnderWay(ctx, s.Agents, c.Tenant, r.PathValue("id"), s.now())
	if err != nil {
		return 0, nil, err
	}
	if on {
		out["switching"] = sw
	}
	return http.StatusOK, out, nil
}

// viewVersions is an agent's versions as the API answers them, each with whose
// it is, and an empty list for none.
func viewVersions(vs []registry.Version) []registry.Version {
	out := make([]registry.Version, 0, len(vs))
	for _, v := range vs {
		out = append(out, v.Author())
	}
	return out
}

// putVersion stores the agent's next version, checked as PUT /agents/{id}
// checks a definition. What's live doesn't change.
func (s *Server) putVersion(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	var body versionBody
	if err := decode(r, &body); err != nil {
		return 0, nil, err
	}
	d, id := body.Definition, r.PathValue("id")
	if d.Tenant != "" && d.Tenant != c.Tenant {
		return 0, nil, bad("the tenant comes from the caller, not the body")
	}
	if d.ID != "" && d.ID != id {
		return 0, nil, bad("the id in the body is not the path's")
	}
	if len(body.Note) > MaxNote || len(body.By) > MaxNote {
		return 0, nil, bad("a note is at most %d bytes", MaxNote)
	}
	if body.ByKind != "" && (body.By == "" || !slices.Contains([]string{registry.ByPerson, registry.ByAgent}, body.ByKind)) {
		return 0, nil, bad("by_kind is %q or %q, with by", registry.ByPerson, registry.ByAgent)
	}
	d.Tenant, d.ID, d.Version = c.Tenant, id, 0
	if err := d.Check(); err != nil {
		return 0, nil, badRequest{err}
	}
	if !slices.Contains(s.Gateways, d.Gateway) {
		return 0, nil, badRequest{registry.ErrGateway}
	}
	if err := s.checkSkills(ctx, c.Tenant, d.Skills); err != nil {
		return 0, nil, err
	}
	n, err := s.Agents.PutVersion(ctx, d, registry.Version{Note: body.Note, By: body.By, ByKind: body.ByKind, Draft: body.Draft, Revisions: body.Revisions}.Author())
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]int{"n": n}, nil
}

// getVersion is one version and its definition (kiff/tafs#107): what tafs
// cloud reads a version's instructions from, at their source.
func (s *Server) getVersion(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	n, err := versionNumber(r)
	if err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	vs, err := s.Agents.Versions(ctx, c.Tenant, id)
	if err != nil {
		return 0, nil, err
	}
	i := slices.IndexFunc(vs, func(v registry.Version) bool { return v.N == n })
	if i < 0 {
		return 0, nil, registry.ErrNoVersion
	}
	d, err := s.Agents.GetVersion(ctx, c.Tenant, id, n)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"version": vs[i].Author(), "definition": d}, nil
}

// liveBody is what POST /agents/{id}/versions/{n}/live may take: the KIFF
// Cards the version runs under, each at its revision now (kiff/tafs#107).
type liveBody struct {
	Cards []registry.CardRevision `json:"cards"`
}

// MaxVersionCards bounds the Cards one version records.
const MaxVersionCards = 50

// switchVersion makes version n live, forward or back, and ends a switch to
// n under way. While the agent switches to another version, ErrSwitching.
// With no switch under way (it was never begun, or it lapsed and runs began
// since), it's held to what beginning one is: a run in the way is a 409.
// With cards, it records the Cards version n runs under, so going back to it
// can restore them.
func (s *Server) switchVersion(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	n, err := versionNumber(r)
	if err != nil {
		return 0, nil, err
	}
	var body liveBody
	if raw, err := io.ReadAll(r.Body); err != nil {
		return 0, nil, err
	} else if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			return 0, nil, bad("the body is not the JSON this route takes: %v", err)
		}
	}
	if len(body.Cards) > MaxVersionCards {
		return 0, nil, bad("a version records at most %d Cards", MaxVersionCards)
	}
	for _, cr := range body.Cards {
		if cr.ID == "" || len(cr.ID) > 128 || cr.Revision < 1 {
			return 0, nil, bad("each card is {id, revision}, a revision from 1")
		}
	}
	id := r.PathValue("id")
	sw, on, err := registry.SwitchUnderWay(ctx, s.Agents, c.Tenant, id, s.now())
	if err != nil {
		return 0, nil, err
	}
	if on && sw.N != n {
		return 0, nil, registry.ErrSwitching
	}
	if !on {
		v, err := s.version(ctx, c.Tenant, id, n)
		if err != nil {
			return 0, nil, err
		}
		if !v.Live {
			_, blocking, err := s.beginSwitch(ctx, c.Tenant, id, v, "")
			if err != nil {
				return 0, nil, err
			}
			if len(blocking) > 0 {
				return runsInTheWay(blocking)
			}
			on = true
		}
	}
	// The Cards first: a failed record leaves nothing switched, and a retry
	// finds the switch as it was, not version n live with its mark kept.
	if len(body.Cards) > 0 {
		if err := s.Agents.SetCards(ctx, c.Tenant, id, n, body.Cards); err != nil {
			return 0, nil, err
		}
	}
	if err := s.Agents.Switch(ctx, c.Tenant, id, n); err != nil {
		return 0, nil, err
	}
	if on {
		if err := s.Agents.EndSwitch(ctx, c.Tenant, id); err != nil {
			return 0, nil, err
		}
	}
	// A follow-up is bound to the version it was set under.
	if err := s.Schedules.CancelFollowUps(ctx, c.Tenant, id); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]int{"live": n}, nil
}

// pendingBody is what POST /agents/{id}/versions/{n}/pending takes.
type pendingBody struct {
	// Draft is the KIFF draft the switch waits for; empty is the version's.
	Draft string `json:"draft"`
	// Replace puts Draft in place of the one a switch to n under way waits
	// for, keeping the switch, so nothing of the agent runs in between.
	Replace bool `json:"replace"`
}

// pendingVersion begins the switch to version n (kiff/tafs#107). From then
// on nothing of the agent runs: no run starts, and a paused one waits on, so
// nothing runs with one version's definition under another's Cards while
// the owner confirms version n's Card revision. Trials still run. It begins
// only while no run of the agent is going or waiting (PENDING, RUNNING or
// PAUSED): a run that started on the live definition ends first, and one
// waiting on its owner is answered or stopped first, so it never goes on
// under the next version with the last one's turns. With replace, a switch to
// n under way waits for another draft instead (its Cards drafted again),
// with no gap in which a run could start. A 409 for runs in the way names
// them (blocking: id, session, status, trigger).
func (s *Server) pendingVersion(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	var body pendingBody
	if err := decode(r, &body); err != nil {
		return 0, nil, err
	}
	n, err := versionNumber(r)
	if err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	v, err := s.version(ctx, c.Tenant, id, n)
	if err != nil {
		return 0, nil, err
	}
	if v.Live {
		return 0, nil, conflict("version_live", "that version is live already")
	}
	if body.Replace {
		if body.Draft == "" {
			return 0, nil, bad("replace names the draft the switch waits for instead")
		}
		if _, on, err := registry.SwitchUnderWay(ctx, s.Agents, c.Tenant, id, s.now()); err != nil {
			return 0, nil, err
		} else if !on {
			return 0, nil, registry.ErrNoSwitch
		}
		sw, err := s.Agents.SwitchDraft(ctx, c.Tenant, id, n, body.Draft)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, map[string]any{"switching": sw}, nil
	}
	sw, blocking, err := s.beginSwitch(ctx, c.Tenant, id, v, body.Draft)
	if err != nil {
		return 0, nil, err
	}
	if len(blocking) > 0 {
		return runsInTheWay(blocking)
	}
	return http.StatusOK, map[string]any{"switching": sw}, nil
}

// version is the agent's version n, or registry.ErrNoVersion.
func (s *Server) version(ctx context.Context, tenant, id string, n int) (registry.Version, error) {
	vs, err := s.Agents.Versions(ctx, tenant, id)
	if err != nil {
		return registry.Version{}, err
	}
	i := slices.IndexFunc(vs, func(v registry.Version) bool { return v.N == n })
	if i < 0 {
		return registry.Version{}, registry.ErrNoVersion
	}
	return vs[i], nil
}

// beginSwitch marks the agent as switching to v, unless a run of it is going
// or waiting: those are returned, and the mark is taken back. draft is the
// one that waits for its confirmation; without one the switch is plain, and
// lapses by itself (registry.SwitchHalfway).
func (s *Server) beginSwitch(ctx context.Context, tenant, id string, v registry.Version, draft string) (registry.Switching, []map[string]any, error) {
	at := s.now().UTC()
	begin := registry.Switching{N: v.N, Draft: draft, At: at}
	if draft == "" {
		begin.Draft, begin.Plain = v.Draft, true
	}
	sw, err := s.Agents.BeginSwitch(ctx, tenant, id, begin)
	if err != nil {
		return registry.Switching{}, nil, err
	}
	// Read once the mark is stored, every run of the agent (a switch is
	// rare): one claimed before the mark is seen here, however old, and one
	// claimed after sees the mark (runner.Execute).
	runs, err := s.Runs.List(ctx, tenant, id, 0)
	if err != nil {
		return registry.Switching{}, nil, err
	}
	var blocking []map[string]any
	for _, rn := range runs {
		if !rn.Status.Final() && rn.Trigger != run.ByTrial {
			blocking = append(blocking, map[string]any{"id": rn.ID, "session": rn.Session, "status": rn.Status, "trigger": rn.Trigger})
		}
	}
	if len(blocking) > 0 && sw.At.Equal(at) { // this request's mark: take it back
		if err := s.Agents.EndSwitch(ctx, tenant, id); err != nil {
			return registry.Switching{}, nil, err
		}
	}
	return sw, blocking, nil
}

// runsInTheWay names them, so the caller can offer to stop them (kiff/tafs#206).
func runsInTheWay(blocking []map[string]any) (int, any, error) {
	return http.StatusConflict, map[string]any{
		"error":    "runs_in_the_way",
		"message":  "a run of this agent is going or waiting on its owner: answer it, stop it or let it finish, then switch",
		"blocking": blocking,
	}, nil
}

// cancelSwitch drops a switch under way: the live version stays, and the
// agent runs again.
func (s *Server) cancelSwitch(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	id := r.PathValue("id")
	if _, err := s.Agents.Get(ctx, c.Tenant, id); err != nil {
		return 0, nil, err
	}
	_, on, err := registry.SwitchUnderWay(ctx, s.Agents, c.Tenant, id, s.now())
	if err != nil {
		return 0, nil, err
	}
	if on {
		if err := s.Agents.EndSwitch(ctx, c.Tenant, id); err != nil {
			return 0, nil, err
		}
	}
	return http.StatusOK, map[string]bool{"cancelled": on}, nil
}

func versionNumber(r *http.Request) (int, error) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		return 0, registry.ErrNoVersion
	}
	return n, nil
}

// trialBody is what POST /agents/{id}/versions/{n}/trial takes.
type trialBody struct {
	Input string `json:"input"`
	// Requester is who writes: a trial's chat opened by a person is theirs
	// alone, so only they write into it.
	Requester *run.Requester `json:"requester,omitempty"`
	// Notify announces the trial when it ends, as for a run (kiff/tafs#206).
	Notify *run.Notify `json:"notify,omitempty"`
	// RunGrant is the account's grant for a member's trial, as for a run:
	// the requester is the person KIFF signed it for (Server.granted), on
	// both trial routes (a trial, and a message in the trial's chat).
	RunGrant string `json:"run_grant,omitempty"`
}

// startTrial starts a trial of version n in the background and answers at
// once: its writes are decided by KIFF against the version's draft and never
// sent, and its session is a trial's. GET /agents/{id}/trials/{run_id}
// reads how it went.
func (s *Server) startTrial(w http.ResponseWriter, r *http.Request) {
	c, err := s.caller(w, r)
	if err != nil {
		return
	}
	ctx := r.Context()
	var body trialBody
	if err := decode(r, &body); err != nil {
		s.fail(w, r, err)
		return
	}
	if body.Input == "" || len(body.Input) > MaxInput {
		s.fail(w, r, bad("the input is 1 to %d bytes", MaxInput))
		return
	}
	if s.Background == nil {
		s.fail(w, r, unavailable("this server doesn't run runs in the background"))
		return
	}
	n, err := versionNumber(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	notify, err := s.notify(body.Notify)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The person who tries it owns the run, as one who opens a trial's chat
	// does: who may read it is theirs, never no one's. A member's trial
	// takes the account's run grant as a member's run does, so one the
	// account didn't grant is refused alike (RequireGrant).
	q, err := requesterOf(body.Requester)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id := r.PathValue("id")
	grant := strings.TrimSpace(body.RunGrant)
	if q, err = s.granted(ctx, c.Tenant, id, q, grant); err != nil {
		s.fail(w, r, err)
		return
	}
	vs, err := s.Agents.Versions(ctx, c.Tenant, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	i := slices.IndexFunc(vs, func(v registry.Version) bool { return v.N == n })
	if i < 0 {
		s.fail(w, r, registry.ErrNoVersion)
		return
	}
	// While a switch to n waits, its draft is the one KIFF will confirm (the
	// Cards drafted again, or restored): the trial asks about that one.
	draft := vs[i].Draft
	sw, on, err := registry.SwitchUnderWay(ctx, s.Agents, c.Tenant, id, s.now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if on && sw.N == n && sw.Draft != "" {
		draft = sw.Draft
	}
	rn, err := s.start(ctx, Start{Tenant: c.Tenant, Agent: id, Trigger: run.ByTrial, Input: body.Input, Requester: q, Grant: grant, Version: n, Draft: draft, Notify: notify})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.toBackground(ctx, rn); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run": s.viewRun(rn)})
}

// trialWrite is one write of a trial, as the API shows it: the call as the
// taf made it, and what KIFF would have done with it.
type trialWrite struct {
	Tool      string          `json:"tool"`
	Title     string          `json:"title,omitempty"`
	Arguments json.RawMessage `json:"arguments"`
	Decision  string          `json:"decision"`
	Reason    string          `json:"reason,omitempty"`
}

// getTrial reads a trial: the run, and KIFF's decisions on its writes so far.
func (s *Server) getTrial(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	rn, err := s.agentRun(ctx, c, r)
	if err != nil {
		return 0, nil, err
	}
	if rn.Trigger != run.ByTrial {
		return 0, nil, run.ErrNotFound
	}
	_, events, err := s.Sessions.Read(ctx, c.Tenant, rn.Session)
	if err != nil {
		return 0, nil, err
	}
	writes := []trialWrite{}
	for _, e := range events {
		if e.Run != rn.ID || e.Kind != session.TrialWrite {
			continue
		}
		var b agent.TrialWriteBody
		if json.Unmarshal(e.Body, &b) != nil {
			continue
		}
		writes = append(writes, trialWrite{Tool: b.Tool, Title: b.Title, Arguments: b.Input, Decision: b.Decision, Reason: b.Reason})
	}
	return http.StatusOK, map[string]any{"run": s.viewRun(rn), "writes": writes}, nil
}
