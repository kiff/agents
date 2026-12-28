package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/schedule"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/store/memory"
)

// overviewFixture is t1's payouts, with one of each thing an overview answers,
// its quiet, with none, and t2's agent of the same name as the first.
func overviewFixture(t *testing.T) *runFixture {
	t.Helper()
	f := newRunFixture(t)
	history := memory.NewSchedules()
	f.schedSvc.History = history
	for _, k := range [][2]string{{"t1", "payouts"}, {"t1", "quiet"}, {"t2", "payouts"}} {
		tenant, id := k[0], k[1]
		f.putAgent(tenant, id)
		if id == "quiet" {
			continue
		}
		for range 2 {
			f.overviewRun(tenant, id, "done in "+tenant)
		}
		if err := errors.Join(
			f.agents.OpenTrial(ctx, registry.Trial{Tenant: tenant, Agent: id, ID: "tr_" + tenant, N: 2, Started: now, Used: now}),
			f.schedSvc.Store.Put(ctx, schedule.Schedule{Tenant: tenant, ID: id, Agent: id, Cron: "0 9 * * *", Enabled: true}),
			history.Add(ctx, tenant, id, schedule.Fired{Due: now, At: now, Outcome: schedule.FiredRun, Run: "run_" + tenant}),
			history.Add(ctx, tenant, id, schedule.Fired{Due: now.Add(time.Hour), At: now, Outcome: schedule.FiredMissed}),
		); err != nil {
			t.Fatal(err)
		}
		if _, err := f.agents.Halt(ctx, tenant, id, now); err != nil {
			t.Fatal(err)
		}
		d, err := f.agents.Get(ctx, tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.agents.PutVersion(ctx, d, registry.Version{}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.agents.BeginSwitch(ctx, tenant, id, registry.Switching{N: 2, At: now}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *runFixture) overviewRun(tenant, agent, output string) {
	f.t.Helper()
	r := run.New(tenant, agent, "s1", run.ByOwner, "x", now)
	r.Status, r.Output, r.Requester = run.Completed, output, run.Requester{Kind: "member", ID: "u_ana"}
	if err := f.runs.Create(ctx, r); err != nil {
		f.t.Fatal(err)
	}
}

// overviewOf is an overview's agents, by name, in the order they came.
func overviewOf(t *testing.T, body map[string]any) (names []string, by map[string]map[string]any) {
	t.Helper()
	by = map[string]map[string]any{}
	for _, a := range body["agents"].([]any) {
		v := a.(map[string]any)
		names = append(names, v["agent"].(string))
		by[v["agent"].(string)] = v
	}
	return names, by
}

// Each part says what the route that answers it alone says, and what isn't
// there isn't called unread.
func TestAnOverviewSaysWhatEachRouteSaysAlone(t *testing.T) {
	f := overviewFixture(t)
	code, body := f.do("t1", "GET", "/overview?as=service&agents=quiet,payouts,nobody,payouts", nil)
	f.want(200, code, body, "overview")
	names, by := overviewOf(t, body)
	if !reflect.DeepEqual(names, []string{"quiet", "payouts"}) || body["rest"] != nil {
		t.Fatalf("agents %v, rest %v; want the two that are t1's, as asked, each once", names, body["rest"])
	}
	alone := func(agent, path string) map[string]any {
		code, body := f.do("t1", "GET", path, nil)
		f.want(200, code, body, path)
		return body
	}
	for _, id := range names {
		v := by[id]
		if v["unread"] != nil {
			t.Fatalf("%s: unread %v, and every read went through", id, v["unread"])
		}
		runs := alone(id, "/agents/"+id+"/runs?as=service")
		versions := alone(id, "/agents/"+id+"/versions")
		halt := alone(id, "/agents/"+id+"/halt")
		if !reflect.DeepEqual(v["runs"], runs["runs"]) || !reflect.DeepEqual(v["versions"], versions["versions"]) ||
			!reflect.DeepEqual(v["switching"], versions["switching"]) || !reflect.DeepEqual(v["halt"], halt) {
			t.Fatalf("%s:\n%v\nalone:\n%v\n%v\n%v", id, v, runs, versions, halt)
		}
	}
	full := by["payouts"]
	if len(full["runs"].([]any)) != 2 || len(full["versions"].([]any)) != 2 || full["switching"] == nil || full["halt"].(map[string]any)["halted"] != true {
		t.Fatalf("payouts: %v", full)
	}
	if want := alone("payouts", "/agents/payouts/trial")["trial"]; !reflect.DeepEqual(full["trial"], want) {
		t.Fatalf("trial %v, alone %v", full["trial"], want)
	}
	if want := alone("payouts", "/schedules/payouts/firings")["firings"]; len(want.([]any)) != 2 || !reflect.DeepEqual(full["firings"], want) {
		t.Fatalf("firings %v, alone %v", full["firings"], want)
	}
	if want := alone("payouts", "/schedules/payouts"); want["next"] == nil || !reflect.DeepEqual(full["schedule"], any(want)) {
		t.Fatalf("schedule %v, alone %v", full["schedule"], want)
	}
	// No run is an empty list; no trial and no schedule are nothing at all.
	quiet := by["quiet"]
	if quiet["runs"] == nil || quiet["trial"] != nil || quiet["switching"] != nil || quiet["schedule"] != nil || quiet["firings"] != nil {
		t.Fatalf("quiet: %v", quiet)
	}
	if strings.Contains(fmt.Sprint(body), "t2") {
		t.Fatalf("another tenant's in it: %v", body)
	}

	code, body = f.do("t1", "GET", "/overview?as=service&agents=payouts&runs=1&firings=1", nil)
	f.want(200, code, body, "one of each")
	if _, by := overviewOf(t, body); len(by["payouts"]["runs"].([]any)) != 1 || len(by["payouts"]["firings"].([]any)) != 1 {
		t.Fatalf("asked for one run and one firing: %v", by["payouts"])
	}
}

// Where a busy chat fills an agent's last runs, its schedule's newest run comes
// beside them, so nobody asks for it apart.
func TestAnOverviewSaysAJobsLastRunBesideABusyChats(t *testing.T) {
	f := overviewFixture(t)
	job := func(session string, at time.Time) string {
		t.Helper()
		r := run.New("t1", "payouts", session, run.BySchedule, "x", at)
		r.Source, r.Status = "payouts", run.Completed
		if err := f.runs.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	asked := func(runs int) map[string]map[string]any {
		t.Helper()
		code, body := f.do("t1", "GET", fmt.Sprintf("/overview?as=service&agents=quiet,payouts&runs=%d", runs), nil)
		f.want(200, code, body, "overview")
		_, by := overviewOf(t, body)
		return by
	}
	if by := asked(2); by["payouts"]["last_job"] != nil || by["payouts"]["unread"] != nil {
		t.Fatalf("no run of its schedule's yet: %v", by["payouts"])
	}
	job("s_older", now.Add(-3*time.Hour))
	did := job("s_did", now.Add(-2*time.Hour))
	// It never came to a session, so what it says is less than the one before it.
	job("", now.Add(-time.Hour))
	last, _ := asked(2)["payouts"]["last_job"].(map[string]any)
	if last["id"] != did {
		t.Fatalf("last job %v, want %s", last, did)
	}
	if by := asked(3); by["payouts"]["last_job"] != nil || by["quiet"]["last_job"] != nil {
		t.Fatalf("the runs hold one of the job's already, and quiet has no schedule: %v", by)
	}
	sc, err := f.schedSvc.Store.Get(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.schedSvc.Store.Delete(ctx, "t1", "payouts"); err != nil {
		t.Fatal(err)
	}
	if by := asked(2); by["payouts"]["last_job"] != nil {
		t.Fatalf("its schedule is gone, and it has a last job: %v", by["payouts"])
	}
	if err := f.schedSvc.Store.Put(ctx, sc); err != nil {
		t.Fatal(err)
	}
	all := f.schedSvc.Store
	f.schedSvc.Store = deafSchedules{all}
	f.restart()
	if by := asked(2); fmt.Sprint(by["payouts"]["unread"]) != "[firings last_job schedule]" || fmt.Sprint(by["quiet"]["unread"]) != "[firings schedule]" {
		t.Fatalf("whether they have a job isn't known, and matters for payouts alone: %v", by)
	}
	f.schedSvc.Store = all
	f.server.Runs = deafSource{f.runs}
	f.restart()
	if by := asked(2); fmt.Sprint(by["payouts"]["unread"]) != "[last_job]" || by["payouts"]["last_job"] != nil || by["payouts"]["runs"] == nil {
		t.Fatalf("its schedule's runs can't be read: %v", by["payouts"])
	}
}

// The tenant's own halt holds each agent, and a switch that lapsed holds none.
func TestAnOverviewTellsWhatHoldsNow(t *testing.T) {
	f := overviewFixture(t)
	if _, err := f.agents.Halt(ctx, "t1", registry.Tenant, now); err != nil {
		t.Fatal(err)
	}
	if err := f.agents.EndSwitch(ctx, "t1", "payouts"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.agents.BeginSwitch(ctx, "t1", "payouts", registry.Switching{N: 2, At: now.Add(-registry.SwitchHalfway), Plain: true}); err != nil {
		t.Fatal(err)
	}
	code, body := f.do("t1", "GET", "/overview?as=service&agents=quiet,payouts", nil)
	f.want(200, code, body, "overview")
	_, by := overviewOf(t, body)
	if h := by["quiet"]["halt"].(map[string]any); h["halted"] != true || h["own"] != false || h["tenant"] != true {
		t.Fatalf("quiet under its tenant's halt: %v", h)
	}
	if by["payouts"]["switching"] != nil {
		t.Fatalf("a switch that lapsed is told as under way: %v", by["payouts"]["switching"])
	}
}

// Stores whose reads fail, each by its own.
type (
	deafAgents struct {
		registry.Agents
		fail map[string]bool
	}
	deafRuns struct {
		run.Runs
		agent string
	}
	deafSource    struct{ run.Runs }
	deafSchedules struct{ schedule.Schedules }
	deafHistory   struct{ schedule.History }
)

var errDeaf = errors.New("the table is away")

func (d deafAgents) TenantTrials(ctx context.Context, tenant string) (map[string]registry.Trial, error) {
	if d.fail["trial"] {
		return nil, errDeaf
	}
	return d.Agents.TenantTrials(ctx, tenant)
}

func (d deafAgents) TenantHalts(ctx context.Context, tenant string) (map[string]registry.Halt, error) {
	if d.fail["halt"] {
		return nil, errDeaf
	}
	return d.Agents.TenantHalts(ctx, tenant)
}

func (d deafAgents) TenantSwitching(ctx context.Context, tenant string) (map[string]registry.Switching, error) {
	if d.fail["switching"] {
		return nil, errDeaf
	}
	return d.Agents.TenantSwitching(ctx, tenant)
}

func (d deafAgents) VersionsOf(ctx context.Context, live registry.Definition) ([]registry.Version, error) {
	if d.fail["versions"] {
		return nil, errDeaf
	}
	return d.Agents.VersionsOf(ctx, live)
}

func (d deafRuns) List(ctx context.Context, tenant, agent string, limit int) ([]run.Run, error) {
	if agent == d.agent {
		return nil, errDeaf
	}
	return d.Runs.List(ctx, tenant, agent, limit)
}

func (deafSource) ListSource(context.Context, string, run.Trigger, string, int) ([]run.Run, error) {
	return nil, errDeaf
}

func (deafSchedules) List(context.Context, string) ([]schedule.Schedule, error) { return nil, errDeaf }

func (deafHistory) Firings(context.Context, string, string, int) ([]schedule.Fired, error) {
	return nil, errDeaf
}

// A part that couldn't be read is named and left out, never told as none, and
// takes no other part with it.
func TestAnOverviewNamesWhatItCouldntRead(t *testing.T) {
	agents := func(part string) func(*runFixture) {
		return func(f *runFixture) {
			f.server.Agents = deafAgents{f.agents, map[string]bool{part: true}}
		}
	}
	for name, c := range map[string]struct {
		breaks func(*runFixture)
		parts  []string
		// quietToo: the read was for both agents.
		quietToo bool
	}{
		"trials":     {agents("trial"), []string{"trial"}, true},
		"halts":      {agents("halt"), []string{"halt"}, true},
		"switches":   {agents("switching"), []string{"versions"}, true},
		"versions":   {agents("versions"), []string{"versions"}, true},
		"one's runs": {func(f *runFixture) { f.server.Runs = deafRuns{f.runs, "payouts"} }, []string{"runs"}, false},
		"schedules":  {func(f *runFixture) { f.schedSvc.Store = deafSchedules{f.schedSvc.Store} }, []string{"firings", "schedule"}, true},
		"firings":    {func(f *runFixture) { f.schedSvc.History = deafHistory{} }, []string{"firings"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := overviewFixture(t)
			c.breaks(f)
			f.restart()
			code, body := f.do("t1", "GET", "/overview?as=service&agents=quiet,payouts", nil)
			f.want(200, code, body, "overview")
			_, by := overviewOf(t, body)
			if want := fmt.Sprint(c.parts); fmt.Sprint(by["payouts"]["unread"]) != want {
				t.Fatalf("payouts: unread %v, want %s", by["payouts"]["unread"], want)
			}
			for _, part := range []string{"runs", "versions", "trial", "halt", "schedule", "firings"} {
				if slices.Contains(c.parts, part) != (by["payouts"][part] == nil) {
					t.Fatalf("%s, with %v unread: %v", part, c.parts, by["payouts"])
				}
			}
			if (by["quiet"]["unread"] != nil) != c.quietToo {
				t.Fatalf("quiet: unread %v", by["quiet"]["unread"])
			}
			if !strings.Contains(f.logs.String(), "overview part not read") || strings.Contains(f.logs.String(), "payouts") {
				t.Fatalf("logged: %s", f.logs)
			}
		})
	}
}

// stuckRuns never answers for one agent, as a store that hangs.
type stuckRuns struct {
	run.Runs
	agent string
}

func (s stuckRuns) List(ctx context.Context, tenant, agent string, limit int) ([]run.Run, error) {
	if agent != s.agent {
		return s.Runs.List(ctx, tenant, agent, limit)
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// A read that never ends is unread once the ask's time is over, and what was
// read beside it is answered.
func TestAnOverviewWaitsForNoReadForEver(t *testing.T) {
	f := overviewFixture(t)
	f.server.Runs = stuckRuns{f.runs, "payouts"}
	// With no socket between them, the test's own clock can pass the time.
	synctest.Test(t, func(t *testing.T) {
		req := httptest.NewRequest("GET", "/overview?as=service&agents=quiet,payouts", nil)
		req.Header.Set("X-Test-Tenant", "t1")
		rec := httptest.NewRecorder()
		began := time.Now()
		f.server.Handler().ServeHTTP(rec, req)
		if took := time.Since(began); took != server.OverviewTime {
			t.Fatalf("answered after %s", took)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 200 {
			t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
		}
		_, by := overviewOf(t, body)
		if fmt.Sprint(by["payouts"]["unread"]) != "[runs]" || by["payouts"]["versions"] == nil || by["quiet"]["runs"] == nil {
			t.Fatalf("payouts %v, quiet %v", by["payouts"], by["quiet"])
		}
	})
}

// An answer that would be too long names the agents it left for the next ask,
// and asking for those ends it.
func TestAnOverviewTooLongNamesTheRest(t *testing.T) {
	f := newRunFixture(t)
	var ids []string
	for i := range 3 {
		id := fmt.Sprintf("a%d", i)
		ids = append(ids, id)
		f.putAgent("t1", id)
		// The first is past an answer's end all by itself, and is answered.
		size := 3 << 20
		if i == 0 {
			size = 5 << 20
		}
		f.overviewRun("t1", id, strings.Repeat("x", size))
	}
	var got []string
	for left := ids; len(left) > 0; {
		code, body := f.do("t1", "GET", "/overview?as=service&agents="+strings.Join(left, ","), nil)
		f.want(200, code, body, "overview")
		names, _ := overviewOf(t, body)
		if len(names) != 1 {
			t.Fatalf("%d agents of 3 MB or more in one answer", len(names))
		}
		got, left = append(got, names...), nil
		if rest, ok := body["rest"].([]any); ok {
			for _, r := range rest {
				left = append(left, r.(string))
			}
		}
	}
	if !reflect.DeepEqual(got, ids) {
		t.Fatalf("read %v, want %v", got, ids)
	}
}

func TestAnOverviewIsTheServicesOwn(t *testing.T) {
	f := overviewFixture(t)
	many := make([]string, server.OverviewAgents+1)
	for i := range many {
		many[i] = fmt.Sprintf("a%d", i)
	}
	for _, path := range []string{
		"/overview?agents=payouts",
		"/overview?agents=payouts&requester=member:u_ana",
		"/overview?as=service",
		"/overview?as=service&agents=,",
		"/overview?as=service&agents=" + strings.Join(many, ","),
		"/overview?as=service&agents=payouts&runs=0",
		"/overview?as=service&agents=payouts&runs=101",
		"/overview?as=service&agents=payouts&runs=x",
		"/overview?as=service&agents=payouts&firings=101",
	} {
		code, body := f.do("t1", "GET", path, nil)
		f.want(400, code, body, path)
	}
	code, body := f.do("", "GET", "/overview?as=service&agents=payouts", nil)
	f.want(401, code, body, "no caller")
	code, body = f.do("t3", "GET", "/overview?as=service&agents=payouts", nil)
	f.want(200, code, body, "a tenant with no such agent")
	if names, _ := overviewOf(t, body); len(names) != 0 {
		t.Fatalf("t3 reads %v", names)
	}
}
