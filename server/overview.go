package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/schedule"
)

const (
	// OverviewAgents is how many agents one overview may name.
	OverviewAgents = 50
	// OverviewReads is how many reads of the store one overview has out at once.
	OverviewReads = 40
	// overviewBytes is where an overview stops: the function's platform sends no
	// answer over 6 MB. The agents past it are named in the answer's "rest".
	overviewBytes = 4 << 20
	// OverviewTime is how long one ask reads. A part that isn't in by then is
	// unread, so one slow read never holds the others' answers.
	OverviewTime = 5 * time.Second
)

// The parts of an agent's overview, as its "unread" names them.
const (
	partRuns     = "runs"
	partVersions = "versions"
	partTrial    = "trial"
	partHalt     = "halt"
	partSchedule = "schedule"
	partLastJob  = "last_job"
	partFirings  = "firings"
)

// overviewView is one agent in GET /overview. Each part has the words of the
// route that answers it alone. A part that couldn't be read is left out and
// named in Unread; one that's left out and not named there isn't there: no open
// trial, or no schedule with the agent's ID.
type overviewView struct {
	Agent    string             `json:"agent"`
	Runs     []runView          `json:"runs,omitzero"`
	Versions []registry.Version `json:"versions,omitzero"`
	// Switching is the switch of versions under way, read with the versions.
	Switching *registry.Switching `json:"switching,omitempty"`
	Trial     *trialView          `json:"trial,omitempty"`
	Halt      *haltView           `json:"halt,omitempty"`
	// Schedule is the one with the agent's ID, and Firings its last ones.
	Schedule *scheduleView `json:"schedule,omitempty"`
	// LastJob is the newest run its schedule started, where Runs are as many as
	// were asked for and hold none of the schedule's: a busy chat's, say.
	LastJob *runView         `json:"last_job,omitempty"`
	Firings []schedule.Fired `json:"firings,omitzero"`
	Unread  []string         `json:"unread,omitempty"`
}

// overview answers in one ask what a list of agents is drawn from: for each
// agent named, its last runs, its versions, its open trial, whether it's halted,
// its schedule and that one's last firings. What the tenant keeps in one place
// is read once for all of them, the rest once for each agent, some at a time.
// It's the service's alone: every run is in it, whoever asked for it.
//
// A name that is no agent of the caller's tenant isn't in the answer. "rest"
// names the agents that didn't fit in it: the caller asks again for those.
func (s *Server) overview(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	if err := asService(r); err != nil {
		return 0, nil, err
	}
	query := r.URL.Query()
	ids := slices.DeleteFunc(strings.Split(query.Get("agents"), ","), func(id string) bool { return id == "" })
	if len(ids) == 0 || len(ids) > OverviewAgents {
		return 0, nil, bad("agents names 1 to %d agents, with a comma between them", OverviewAgents)
	}
	runs, err := count(query.Get("runs"), 20, 100)
	if err != nil {
		return 0, nil, bad("runs is 1 to 100")
	}
	firings, err := count(query.Get("firings"), 20, schedule.MaxHistory)
	if err != nil {
		return 0, nil, bad("firings is 1 to %d", schedule.MaxHistory)
	}
	defs, err := s.Agents.List(ctx, c.Tenant)
	if err != nil {
		return 0, nil, err
	}
	live := make(map[string]registry.Definition, len(defs))
	for _, d := range defs {
		live[d.ID] = d
	}
	var views []*overviewView
	named := map[string]bool{}
	for _, id := range ids {
		if _, ok := live[id]; ok && !named[id] {
			named[id] = true
			views = append(views, &overviewView{Agent: id})
		}
	}
	s.fillOverview(ctx, c.Tenant, views, live, runs, firings)

	out := struct {
		Agents []json.RawMessage `json:"agents"`
		Rest   []string          `json:"rest,omitempty"`
	}{Agents: []json.RawMessage{}}
	size := 0
	for i, v := range views {
		b, err := json.Marshal(v)
		if err != nil {
			return 0, nil, err
		}
		// The first always goes, so an answer never names all it was asked for.
		if size += len(b); i > 0 && size > overviewBytes {
			for _, left := range views[i:] {
				out.Rest = append(out.Rest, left.Agent)
			}
			break
		}
		out.Agents = append(out.Agents, b)
	}
	if s.Log != nil {
		// How near its answers come to overviewBytes, by count alone.
		s.Log.InfoContext(ctx, "overview", "agents", len(out.Agents), "rest", len(out.Rest), "bytes", size)
	}
	return http.StatusOK, out, nil
}

// count is a query's number: none is by default, and it's 1 to most.
func count(v string, none, most int) (int, error) {
	if v == "" {
		return none, nil
	}
	n, err := strconv.Atoi(v)
	if err == nil && (n < 1 || n > most) {
		err = errors.New("out of range")
	}
	return n, err
}

// fillOverview reads each view's parts, OverviewReads at once, for OverviewTime.
func (s *Server) fillOverview(ctx context.Context, tenant string, views []*overviewView, live map[string]registry.Definition, runs, firings int) {
	ctx, done := context.WithTimeout(ctx, OverviewTime)
	defer done()
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		gate = make(chan struct{}, OverviewReads)
	)
	// read runs one read and then, alone, what puts its answer in the views. A
	// read that fails is named by its part in each view it was for.
	read := func(part string, of []*overviewView, one func() (func(), error)) {
		wg.Go(func() {
			gate <- struct{}{}
			put, err := one()
			<-gate
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				put()
				return
			}
			for _, v := range of {
				v.Unread = append(v.Unread, part)
			}
			if s.Log != nil {
				s.Log.WarnContext(ctx, "overview part not read", "part", part, "agents", len(of), logsafe.Attr(err))
			}
		})
	}

	read(partTrial, views, func() (func(), error) {
		open, err := s.Agents.TenantTrials(ctx, tenant)
		return func() {
			for _, v := range views {
				if t, ok := open[v.Agent]; ok {
					tv := viewTrial(t)
					v.Trial = &tv
				}
			}
		}, err
	})
	read(partHalt, views, func() (func(), error) {
		halts, err := s.Agents.TenantHalts(ctx, tenant)
		return func() {
			for _, v := range views {
				hv := viewHalt(v.Agent, halts[v.Agent], halts[registry.Tenant])
				v.Halt = &hv
			}
		}, err
	})
	for _, v := range views {
		read(partRuns, []*overviewView{v}, func() (func(), error) {
			got, err := s.Runs.List(ctx, tenant, v.Agent, runs)
			return func() { v.Runs = s.viewRuns(got) }, err
		})
	}

	// The versions need the account's switches, and the firings its schedules:
	// each read once, and then one read for each agent.
	wg.Go(func() {
		var switching map[string]registry.Switching
		var failed error
		gate <- struct{}{}
		switching, failed = s.Agents.TenantSwitching(ctx, tenant)
		<-gate
		for _, v := range views {
			read(partVersions, []*overviewView{v}, func() (func(), error) {
				if failed != nil {
					return nil, failed
				}
				vs, err := s.Agents.VersionsOf(ctx, live[v.Agent])
				return func() {
					v.Versions = viewVersions(vs)
					if sw, on := switching[v.Agent]; on && !sw.Lapsed(s.now()) {
						v.Switching = &sw
					}
				}, err
			})
		}
	})
	wg.Go(func() {
		gate <- struct{}{}
		all, failed := s.Schedules.Store.List(ctx, tenant)
		<-gate
		if failed != nil {
			for _, part := range []string{partSchedule, partFirings} {
				read(part, views, func() (func(), error) { return nil, failed })
			}
			return
		}
		for _, v := range views {
			i := slices.IndexFunc(all, func(sc schedule.Schedule) bool { return sc.ID == v.Agent })
			if i < 0 {
				continue
			}
			read(partSchedule, []*overviewView{v}, func() (func(), error) {
				sv := s.view(all[i])
				return func() { v.Schedule = &sv }, nil
			})
			read(partFirings, []*overviewView{v}, func() (func(), error) {
				got, err := s.firings(ctx, tenant, v.Agent, firings)
				return func() { v.Firings = got }, err
			})
		}
	})
	wg.Wait()
	// Only what the runs and the schedules said tells whose job isn't in them.
	for _, v := range views {
		ofJob := func(r runView) bool { return r.Trigger == run.BySchedule && r.Source == v.Agent }
		if len(v.Runs) < runs || slices.ContainsFunc(v.Runs, ofJob) {
			continue
		}
		if v.Schedule == nil {
			// Whether it has a job isn't known where the schedules weren't read.
			if slices.Contains(v.Unread, partSchedule) {
				v.Unread = append(v.Unread, partLastJob)
			}
			continue
		}
		read(partLastJob, []*overviewView{v}, func() (func(), error) {
			got, err := s.Runs.ListSource(ctx, tenant, run.BySchedule, v.Agent, runs)
			return func() {
				if len(got) == 0 {
					return
				}
				// One that never came to a session did nothing: the newest that did says more.
				i := max(0, slices.IndexFunc(got, func(r run.Run) bool { return r.Session != "" }))
				last := s.viewRun(got[i])
				v.LastJob = &last
			}, err
		})
	}
	wg.Wait()
	for _, v := range views {
		slices.Sort(v.Unread)
	}
}

// viewRuns is runs as the API answers them, as of the server's clock.
func (s *Server) viewRuns(runs []run.Run) []runView {
	out := make([]runView, 0, len(runs))
	for _, rn := range runs {
		out = append(out, s.viewRun(rn))
	}
	return out
}
