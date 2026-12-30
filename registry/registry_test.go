package registry_test

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/kiff/agents/skill"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/registry/registrytest"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
	"github.com/kiff/agents/tool/show"
)

var ctx = context.Background()

func TestCheckRefuses(t *testing.T) {
	cases := map[string]func(*registry.Definition){
		"no tenant":          func(d *registry.Definition) { d.Tenant = "" },
		"no id":              func(d *registry.Definition) { d.ID = "" },
		"an id with a slash": func(d *registry.Definition) { d.ID = "a/b" },
		"a long id":          func(d *registry.Definition) { d.ID = strings.Repeat("a", 129) },
		"long instructions":  func(d *registry.Definition) { d.Instructions = strings.Repeat("x", registry.MaxSize) },
		"a long tenant":      func(d *registry.Definition) { d.Tenant = strings.Repeat("t", 257) },
		// 60,000 bytes of text, but 360,000 once encoded.
		"escapes past the limit": func(d *registry.Definition) { d.Instructions = strings.Repeat("\x01", 60_000) },
		"no model":               func(d *registry.Definition) { d.Model = "" },
		"no output price":        func(d *registry.Definition) { d.Price.Output = 0 },
		"a negative cache":       func(d *registry.Definition) { d.Price.CacheRead = -1 },
		"no max tokens":          func(d *registry.Definition) { d.MaxTokens = 0 },
		"an unknown effort":      func(d *registry.Definition) { d.Effort = "extreme" },
		"an effort's case":       func(d *registry.Definition) { d.Effort = "High" },
		"an unknown speed":       func(d *registry.Definition) { d.Speed = "turbo" },
		"an unknown thinking":    func(d *registry.Definition) { d.Thinking = "full" },
		"thinking on a model that doesn't always think": func(d *registry.Definition) {
			d.Model, d.Thinking = "claude-haiku-4-5", model.ThinkingSummarized
		},
		"progress notes on a model that writes none": func(d *registry.Definition) {
			d.Model, d.Thinking = "claude-mythos-5", model.ThinkingUpdates
		},
		"fast with no fast price": func(d *registry.Definition) { d.Speed = "fast" },
		"a fast price without the cache": func(d *registry.Definition) {
			d.Speed, d.PriceFast = "fast", model.Price{Input: 2 * d.Price.Input, Output: 2 * d.Price.Output}
		},
		"no key reference":              func(d *registry.Definition) { d.KeyRef = "" },
		"no cost cap":                   func(d *registry.Definition) { d.MaxCost = 0 },
		"negative turns":                func(d *registry.Definition) { d.MaxTurns = -1 },
		"negative history":              func(d *registry.Definition) { d.History = -1 },
		"a plain http gateway":          func(d *registry.Definition) { d.Gateway = "http://gateway.test/mcp" },
		"no gateway":                    func(d *registry.Definition) { d.Gateway = "" },
		"a missing keep rule":           func(d *registry.Definition) { delete(d.Keep, session.Usage) },
		"an empty deferred tool prefix": func(d *registry.Definition) { d.DeferredTools = []string{""} },
		"too many deferred tool prefixes": func(d *registry.Definition) {
			d.DeferredTools = slices.Repeat([]string{"tafs_"}, registry.MaxDeferred+1)
		},
		"an empty trace tool": func(d *registry.Definition) { d.Trace.Inputs = []string{""} },
		"a trace tool kept whole and as input": func(d *registry.Definition) {
			d.Trace = agent.Trace{Whole: []string{"taf_run"}, Inputs: []string{"taf_run"}}
		},
		"a trace tool named twice": func(d *registry.Definition) { d.Trace.Whole = []string{"taf_run", "taf_run"} },
		"too many trace tools": func(d *registry.Definition) {
			d.Trace.Inputs = slices.Repeat([]string{"app_look"}, registry.MaxTrace+1)
		},
	}
	if err := registrytest.Definition("t1", "payouts").Check(); err != nil {
		t.Fatalf("the valid definition is refused: %v", err)
	}
	// Coach's own deferred tools, as kiff/tafs defines them (#1029 took them to 18).
	coach := registrytest.Definition("t1", "setup")
	coach.DeferredTools = []string{"tafs_state", "taf_run", "taf_check", "taf_task", "run_stop", "taf_pause", "taf_results", "taf_dial", "taf_estimate",
		"web_read", "taf_labels", "mission_create", "mission", "business_context", "version_try", "version_install", "app_look", "app_act"}
	if err := coach.Check(); err != nil {
		t.Fatalf("Coach's deferred tools are refused: %v", err)
	}
	for _, e := range append([]string{""}, model.Efforts...) { // none is the provider's default
		d := registrytest.Definition("t1", "payouts")
		d.Effort = e
		if err := d.Check(); err != nil {
			t.Errorf("effort %q refused: %v", e, err)
		}
	}
	for _, id := range []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-fable-5-1"} {
		shows := registrytest.Definition("t1", "payouts")
		shows.Model, shows.Thinking = id, model.ThinkingSummarized
		if err := shows.Check(); err != nil {
			t.Errorf("summarized thinking on %s refused: %v", id, err)
		}
		shows.Thinking = model.ThinkingUpdates
		if err := shows.Check(); err != nil {
			t.Errorf("progress notes on %s refused: %v", id, err)
		}
	}
	fast := registrytest.Definition("t1", "payouts")
	fast.Speed, fast.PriceFast = "fast", model.Price{Input: 2 * fast.Price.Input, Output: 2 * fast.Price.Output,
		CacheRead: 2 * fast.Price.CacheRead, CacheWrite: 2 * fast.Price.CacheWrite, CacheWrite1h: 2 * fast.Price.CacheWrite1h}
	if err := fast.Check(); err != nil {
		t.Errorf("a fast agent with its price refused: %v", err)
	}
	for name, change := range cases {
		d := registrytest.Definition("t1", "payouts")
		change(&d)
		if err := d.Check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// stub is a tool with a name and an access.
type stub struct {
	name    string
	access  tool.Access
	gateway bool
}

func (s stub) Spec() model.ToolSpec {
	return model.ToolSpec{Name: s.name, InputSchema: json.RawMessage(`{}`)}
}
func (s stub) Access() tool.Access { return s.access }
func (s stub) Gateway() bool       { return s.gateway }
func (s stub) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{}, nil
}

type model0 struct{}

func (model0) Turn(context.Context, model.Request, func(string)) (model.Reply, error) {
	return model.Reply{}, nil
}

// secrets holds keys by tenant and reference, and counts lookups.
type secrets struct {
	keys  map[[2]string]string
	calls int
}

func (s *secrets) Key(_ context.Context, tenant, ref string) (string, error) {
	s.calls++
	k, ok := s.keys[[2]string{tenant, ref}]
	if !ok {
		return "", errors.New("no such secret")
	}
	return k, nil
}

// fixture is a builder over a memory registry holding t1's agent "payouts",
// whose key is "key-t1".
type fixture struct {
	b        *registry.Builder
	agents   *memory.Agents
	secrets  *secrets
	connects []string // "gateway key" for each Connect
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{agents: memory.NewAgents(),
		secrets: &secrets{keys: map[[2]string]string{{"t1", "agents/payouts"}: "key-t1", {"t2", "agents/payouts"}: "key-t2"}}}
	if err := f.agents.Put(ctx, registrytest.Definition("t1", "payouts")); err != nil {
		t.Fatal(err)
	}
	f.b = &registry.Builder{Agents: f.agents, Secrets: f.secrets, Model: model0{},
		Gateways: []string{"https://gateway.test/mcp"},
		Connect: func(_ context.Context, _, _, gateway, key string) ([]tool.Tool, error) {
			f.connects = append(f.connects, gateway+" "+key)
			return []tool.Tool{stub{name: "stripe_refund", access: tool.Write, gateway: true}}, nil
		},
		Own: func(tenant, agent string, _ int) []tool.Tool {
			return []tool.Tool{stub{name: "memory_" + tenant + "_" + agent, access: tool.Own}}
		},
	}
	return f
}

// A definition made before still carries a list of phrases: its agent is built with the claims a run can back, and with no
// list, so what every agent people have says and shows is well at once.
func TestAnAgentIsHeldToNoListOfPhrases(t *testing.T) {
	f := newFixture(t)
	d := registrytest.Definition("t1", "payouts")
	d.Show = true
	d.Wording = []show.Wording{{Patterns: []string{"read-only", "(?:changes?) nothing"}, UnlessNext: []string{"the"}, Fix: "say the job"},
		{Patterns: []string{"noted"}, UnlessDone: []string{"memory:write"}, Fix: "write it first"}}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil || len(a.Wording) != 1 || a.Wording[0].Patterns[0] != "noted" {
		t.Fatalf("held to %+v, %v", a.Wording, err)
	}
}

func TestBuildMakesTheAgentFromItsDefinition(t *testing.T) {
	f := newFixture(t)
	a, d, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	want := registrytest.Definition("t1", "payouts")
	if a.Tenant != "t1" || a.ID != "payouts" || a.ModelID != want.Model || a.Price != want.Price ||
		a.MaxTokens != want.MaxTokens || a.Effort != want.Effort || a.System != want.Instructions || a.MaxCost != want.MaxCost || a.MaxTurns != want.MaxTurns {
		t.Fatalf("built %+v from %+v", a, want)
	}
	if d.History != want.History || d.Keep[session.Usage] != want.Keep[session.Usage] {
		t.Fatalf("returned definition %+v, want the stored one", d)
	}
	var names []string
	for _, tl := range a.Tools {
		names = append(names, tl.Spec().Name)
	}
	if got := strings.Join(names, ","); got != "stripe_refund,memory_t1_payouts" {
		t.Fatalf("tools %s, want the gateway's then its own", got)
	}
	if len(f.connects) != 1 || f.connects[0] != "https://gateway.test/mcp key-t1" {
		t.Fatalf("connected %v, want once to the gateway with t1's key", f.connects)
	}
}

func TestBuildFindsOnlyTheTenantsAgent(t *testing.T) {
	f := newFixture(t)
	if _, _, err := f.b.Build(ctx, "t2", "payouts"); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("t2 built t1's agent: %v", err)
	}
	if f.secrets.calls != 0 || len(f.connects) != 0 {
		t.Fatal("a missing agent still looked up a key or connected")
	}
}

// A definition can't send its key to a gateway the server doesn't know.
func TestBuildRefusesAnUnknownGatewayBeforeTheKey(t *testing.T) {
	f := newFixture(t)
	d := registrytest.Definition("t1", "payouts")
	d.Gateway = "https://elsewhere.test/mcp"
	_ = f.agents.Put(ctx, d)
	if _, _, err := f.b.Build(ctx, "t1", "payouts"); !errors.Is(err, registry.ErrGateway) {
		t.Fatalf("got %v, want ErrGateway", err)
	}
	if f.secrets.calls != 0 || len(f.connects) != 0 {
		t.Fatal("the key was looked up, or sent, for a gateway that isn't allowed")
	}
}

// A store that returns another tenant's record doesn't get it built.
func TestBuildRefusesAnotherTenantsRecord(t *testing.T) {
	f := newFixture(t)
	f.b.Agents = wrong{f.agents}
	if _, _, err := f.b.Build(ctx, "t2", "payouts"); err == nil {
		t.Fatal("built t1's record for t2")
	}
	if f.secrets.calls != 0 {
		t.Fatal("looked up a key for another tenant's record")
	}
}

// wrong answers every tenant with t1's record.
type wrong struct{ *memory.Agents }

func (w wrong) Get(ctx context.Context, _, id string) (registry.Definition, error) {
	return w.Agents.Get(ctx, "t1", id)
}

func TestBuildRefusesWhatCantRun(t *testing.T) {
	t.Run("an invalid definition", func(t *testing.T) {
		f := newFixture(t)
		d := registrytest.Definition("t1", "payouts")
		d.MaxCost = 0
		_ = f.agents.Put(ctx, d)
		if _, _, err := f.b.Build(ctx, "t1", "payouts"); err == nil {
			t.Fatal("built an agent with no cost cap")
		}
		if f.secrets.calls != 0 {
			t.Fatal("looked up the key of an invalid definition")
		}
	})
	t.Run("a missing key", func(t *testing.T) {
		f := newFixture(t)
		delete(f.secrets.keys, [2]string{"t1", "agents/payouts"})
		if _, _, err := f.b.Build(ctx, "t1", "payouts"); err == nil || len(f.connects) != 0 {
			t.Fatalf("got %v and %d connects, want an error before connecting", err, len(f.connects))
		}
	})
	t.Run("a write tool outside the gateway", func(t *testing.T) {
		f := newFixture(t)
		f.b.Own = func(string, string, int) []tool.Tool {
			return []tool.Tool{stub{name: "send_email", access: tool.Write}}
		}
		if _, _, err := f.b.Build(ctx, "t1", "payouts"); !errors.Is(err, tool.ErrUngoverned) {
			t.Fatalf("got %v, want ErrUngoverned", err)
		}
	})
}

// BenchmarkBuild builds an agent per request as the server will: the
// definition from the store, the key, and the gateway's tools listed over MCP
// (initialize, then tools/list) against a gateway on this machine.
func BenchmarkBuild(b *testing.B) {
	srv := httptest.NewTLSServer(http.HandlerFunc(fakeGateway))
	defer srv.Close()
	agents := memory.NewAgents()
	d := registrytest.Definition("t1", "payouts")
	d.Gateway = srv.URL + "/mcp"
	if err := agents.Put(ctx, d); err != nil {
		b.Fatal(err)
	}
	builder := &registry.Builder{Agents: agents, Model: model0{}, Gateways: []string{d.Gateway},
		Secrets: &secrets{keys: map[[2]string]string{{"t1", d.KeyRef}: "key-t1"}},
		Connect: func(ctx context.Context, _, _, gateway, key string) ([]tool.Tool, error) {
			return kiff.New(gateway, key, srv.Client()).Tools(ctx)
		},
	}
	b.ReportAllocs()
	for b.Loop() {
		a, _, err := builder.Build(ctx, "t1", "payouts")
		if err != nil || len(a.Tools) != 20 {
			b.Fatalf("built %d tools: %v", len(a.Tools), err)
		}
	}
}

// fakeGateway answers initialize and lists 20 tools, as a Card's reach might.
func fakeGateway(w http.ResponseWriter, r *http.Request) {
	var msg struct {
		ID     *int64 `json:"id"`
		Method string `json:"method"`
	}
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if msg.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result any = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}
	if msg.Method == "tools/list" {
		tools := make([]any, 20)
		for i := range tools {
			tools[i] = map[string]any{"name": "tool_" + string(rune('a'+i)), "description": "Does one thing for the company.",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}}}
		}
		result = map[string]any{"tools": tools}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
}

// A workspace is opt-in per definition, and bound to the run being built
// (#86): an agent that doesn't ask for one never gets one, and one that does
// is never built without its run's.
func TestBuildGivesAWorkspaceOnlyWhenAskedAndOnlyForTheRun(t *testing.T) {
	f := newFixture(t)
	var gotTenant, gotRun string
	f.b.Workspace = func(tenant, run string) tool.Tool {
		gotTenant, gotRun = tenant, run
		return stub{name: "workspace", access: tool.Own}
	}
	has := func(a agent.Agent) bool {
		for _, tl := range a.Tools {
			if tl.Spec().Name == "workspace" {
				return true
			}
		}
		return false
	}

	a, _, err := f.b.BuildRun(ctx, "t1", "payouts", "run-1")
	if err != nil || has(a) || gotRun != "" {
		t.Fatalf("a definition without workspace: tool %v, built for %q, err %v", has(a), gotRun, err)
	}

	d := registrytest.Definition("t1", "payouts")
	d.Workspace = true
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	a, _, err = f.b.BuildRun(ctx, "t1", "payouts", "run-1")
	if err != nil || !has(a) || gotTenant != "t1" || gotRun != "run-1" {
		t.Fatalf("with workspace: tool %v for %s/%s, err %v", has(a), gotTenant, gotRun, err)
	}
	if _, _, err := f.b.Build(ctx, "t1", "payouts"); !errors.Is(err, registry.ErrNoWorkspace) {
		t.Fatalf("built for no run: %v, want ErrNoWorkspace", err)
	}
	f.b.Workspace = nil
	if _, _, err := f.b.BuildRun(ctx, "t1", "payouts", "run-1"); !errors.Is(err, registry.ErrNoWorkspace) {
		t.Fatalf("a server with no workspaces: %v, want ErrNoWorkspace", err)
	}
}

// deliver_file is opt-in per definition and bound to the run being built:
// an agent that doesn't ask never gets it, a run's build gets that run's, and
// a build for no run (a check's probe) goes without it.
func TestBuildGivesDeliverFileOnlyWhenAskedAndOnlyForTheRun(t *testing.T) {
	f := newFixture(t)
	var got [3]string
	f.b.DeliverFile = func(tenant, agent, run string) tool.Tool {
		got = [3]string{tenant, agent, run}
		return stub{name: "deliver_file", access: tool.Own}
	}
	has := func(a agent.Agent) bool {
		for _, tl := range a.Tools {
			if tl.Spec().Name == "deliver_file" {
				return true
			}
		}
		return false
	}
	a, _, err := f.b.BuildRun(ctx, "t1", "payouts", "run-1")
	if err != nil || has(a) || got[2] != "" {
		t.Fatalf("a definition without files: tool %v, built for %q, err %v", has(a), got[2], err)
	}
	d := registrytest.Definition("t1", "payouts")
	d.Files = true
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	a, _, err = f.b.BuildRun(ctx, "t1", "payouts", "run-1")
	if err != nil || !has(a) || got != [3]string{"t1", "payouts", "run-1"} {
		t.Fatalf("with files: tool %v for %v, err %v", has(a), got, err)
	}
	// A build for no run (a check's probe) goes without it, and never refuses: a taf with files still checks its work.
	got = [3]string{}
	a, _, err = f.b.Build(ctx, "t1", "payouts")
	if err != nil || has(a) || got[2] != "" {
		t.Fatalf("built for no run: tool %v, built for %q, err %v; want no deliver_file and no error", has(a), got[2], err)
	}
	f.b.DeliverFile = nil
	if _, _, err := f.b.BuildRun(ctx, "t1", "payouts", "run-1"); !errors.Is(err, registry.ErrNoFiles) {
		t.Fatalf("a run on a server with no files: %v, want ErrNoFiles", err)
	}
	if _, _, err := f.b.Build(ctx, "t1", "payouts"); err != nil {
		t.Fatalf("no run, on a server with no files: %v, want it built", err)
	}
}

// The result tool is the run's, when the builder gives one (none for a run a
// person's chat or a door started): never for a build with no run, and never
// for an agent that drafts tafs (Coach), which answers in its chat alone.
func TestBuildGivesTheResultToolToARunAndNeverToCoach(t *testing.T) {
	f := newFixture(t)
	var got []string
	f.b.Result = func(_ context.Context, tenant, agent, run string) (tool.Tool, error) {
		got = append(got, run)
		if run == "chat-run" {
			return nil, nil
		}
		return stub{name: "result", access: tool.Own}, nil
	}
	has := func(a agent.Agent) bool {
		for _, tl := range a.Tools {
			if tl.Spec().Name == "result" {
				return true
			}
		}
		return false
	}
	if a, _, err := f.b.BuildRun(ctx, "t1", "payouts", "run-1"); err != nil || !has(a) {
		t.Fatalf("a taf's run: tool %v, err %v", has(a), err)
	}
	if a, _, err := f.b.BuildRun(ctx, "t1", "payouts", "chat-run"); err != nil || has(a) {
		t.Fatalf("a run the builder gives none: tool %v, err %v", has(a), err)
	}
	if a, _, err := f.b.Build(ctx, "t1", "payouts"); err != nil || has(a) {
		t.Fatalf("no run: tool %v, err %v", has(a), err)
	}
	d := registrytest.Definition("t1", "payouts")
	d.Drafts = true
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	f.b.Drafts = func(tenant, key string) tool.Tool { return stub{name: "kiff_draft", access: tool.Own} }
	got = nil
	if a, _, err := f.b.BuildRun(ctx, "t1", "payouts", "run-2"); err != nil || has(a) || len(got) != 0 {
		t.Fatalf("Coach: tool %v, asked for %v, err %v", has(a), got, err)
	}
}

// The show tool is the definition's to turn on; it is off unless set.
func TestShowIsOptIn(t *testing.T) {
	f := newFixture(t)
	has := func() bool {
		a, _, err := f.b.Build(ctx, "t1", "payouts")
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range a.Tools {
			if tl.Spec().Name == "show" {
				return true
			}
		}
		return false
	}
	if has() {
		t.Fatal("an agent got the show tool without asking for it")
	}
	d := registrytest.Definition("t1", "payouts")
	d.Show = true
	_ = f.agents.Put(ctx, d)
	if !has() {
		t.Fatal("an agent that asks for the show tool didn't get it")
	}
}

// The draft tool is the definition's to turn on, and only where the server
// offers drafts.
func TestDraftsIsOptIn(t *testing.T) {
	f := newFixture(t)
	d := registrytest.Definition("t1", "payouts")
	d.Drafts = true
	_ = f.agents.Put(ctx, d)
	if _, _, err := f.b.Build(ctx, "t1", "payouts"); !errors.Is(err, registry.ErrNoDrafts) {
		t.Fatalf("without drafts on the server: %v", err)
	}
	var keys []string
	f.b.Drafts = func(tenant, key string) tool.Tool {
		keys = append(keys, tenant+" "+key)
		return stub{name: "kiff_draft", access: tool.Own}
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0] != "t1 key-t1" || a.Tools[len(a.Tools)-1].Spec().Name != "kiff_draft" {
		t.Fatalf("draft tool built with %v", keys)
	}
	d.Drafts = false
	_ = f.agents.Put(ctx, d)
	keys = nil
	if _, _, err := f.b.Build(ctx, "t1", "payouts"); err != nil || len(keys) != 0 {
		t.Fatalf("an agent that didn't ask got the draft tool: %v %v", keys, err)
	}
}

// your_step is the definition's to turn on, only where the server offers
// it, and built with the agent's own KIFF key.
func TestYourStepIsOptIn(t *testing.T) {
	f := newFixture(t)
	d := registrytest.Definition("t1", "payouts")
	d.YourStep = true
	_ = f.agents.Put(ctx, d)
	if _, _, err := f.b.Build(ctx, "t1", "payouts"); !errors.Is(err, registry.ErrNoYourStep) {
		t.Fatalf("without your_step on the server: %v", err)
	}
	var keys []string
	f.b.YourStep = func(key string) tool.Tool {
		keys = append(keys, key)
		return stub{name: "your_step", access: tool.Own}
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0] != "key-t1" || a.Tools[len(a.Tools)-1].Spec().Name != "your_step" {
		t.Fatalf("your_step built with %v", keys)
	}
	d.YourStep = false
	_ = f.agents.Put(ctx, d)
	keys = nil
	if _, _, err := f.b.Build(ctx, "t1", "payouts"); err != nil || len(keys) != 0 {
		t.Fatalf("an agent that didn't ask got your_step: %v %v", keys, err)
	}
}

// A definition can't send its key to a planque the server doesn't allow;
// one it allows gets the planque tool, with the agent's own key and gateway.
func TestBuildGivesThePlanqueToolOnlyForAnAllowedPlanque(t *testing.T) {
	f := newFixture(t)
	var built []string
	f.b.Planques = []string{"https://planque.test"}
	f.b.Planque = func(base, gateway, tenant, key string) tool.Tool {
		built = append(built, base+" "+gateway+" "+tenant+" "+key)
		return stub{name: "planque", access: tool.Own}
	}
	d := registrytest.Definition("t1", "payouts")
	d.Planque = "https://elsewhere.test"
	_ = f.agents.Put(ctx, d)
	if _, _, err := f.b.Build(ctx, "t1", "payouts"); !errors.Is(err, registry.ErrPlanque) {
		t.Fatalf("got %v, want ErrPlanque", err)
	}
	if f.secrets.calls != 0 || len(built) != 0 {
		t.Fatal("the key was looked up, or a planque tool built, for a planque that isn't allowed")
	}
	d.Planque = "https://planque.test"
	_ = f.agents.Put(ctx, d)
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	// It reads through the agent's own gateway (kiff/tafs#138).
	if len(built) != 1 || !strings.HasPrefix(built[0], "https://planque.test "+d.Gateway+" t1 ") {
		t.Fatalf("planque tools built: %v", built)
	}
	found := false
	for _, tl := range a.Tools {
		found = found || tl.Spec().Name == "planque"
	}
	if !found {
		t.Fatal("the agent has no planque tool")
	}
}

// A definition that names skills (#101) builds with their catalog after its
// instructions and the skill tool over exactly those versions. A version the
// tenant doesn't have, or no store to read it from, fails the build.
func TestBuildGivesTheSkillsItNames(t *testing.T) {
	f := newFixture(t)
	skills := memory.NewSkills()
	for _, p := range []skill.Package{
		{Tenant: "t1", Name: "kiff", Version: "v1", Description: "What KIFF's results mean.", Body: "# KIFF v1"},
		{Tenant: "t1", Name: "kiff", Version: "v2", Description: "What KIFF's results mean, again.", Body: "# KIFF v2"},
		{Tenant: "t2", Name: "refunds", Version: "v1", Description: "t2's.", Body: "# t2"},
	} {
		if err := skills.Put(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	d := registrytest.Definition("t1", "payouts")
	d.Skills = []skill.Ref{{Name: "kiff", Version: "v1"}}
	_ = f.agents.Put(ctx, d)

	if _, _, err := f.b.Build(ctx, "t1", "payouts"); !errors.Is(err, registry.ErrNoSkills) {
		t.Fatalf("no store: %v, want ErrNoSkills", err)
	}
	f.b.Skills = skills
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a.System, d.Instructions+"\n\n# Skills") || !strings.Contains(a.System, "- kiff: What KIFF's results mean.") || strings.Contains(a.System, "again") {
		t.Fatalf("system:\n%s", a.System)
	}
	var reader tool.Tool
	for _, tl := range a.Tools {
		if tl.Spec().Name == skill.ToolName {
			reader = tl
		}
	}
	if reader == nil {
		t.Fatal("no skill tool")
	}
	if r, err := reader.Call(ctx, json.RawMessage(`{"name":"kiff"}`)); err != nil || r.Text != "# KIFF v1" {
		t.Fatalf("read %+v, %v; want the named version", r, err)
	}

	// Instructions that map the skills already (Coach's core) get no second
	// map, and keep the tool.
	mapped := d
	mapped.ID, mapped.Instructions = "mapped", d.Instructions+"\nYour skills, loaded already:\n  - kiff: What KIFF's results mean."
	_ = f.agents.Put(ctx, mapped)
	a, _, err = f.b.Build(ctx, "t1", "mapped")
	if err != nil {
		t.Fatal(err)
	}
	if a.System != mapped.Instructions || !slices.ContainsFunc(a.Tools, func(tl tool.Tool) bool { return tl.Spec().Name == skill.ToolName }) {
		t.Fatalf("a mapped definition: system:\n%s", a.System)
	}

	// Another tenant's skill of that name isn't the agent's.
	d.Skills = []skill.Ref{{Name: "refunds", Version: "v1"}}
	_ = f.agents.Put(ctx, d)
	if _, _, err := f.b.Build(ctx, "t1", "payouts"); !errors.Is(err, skill.ErrNotFound) {
		t.Fatalf("another tenant's skill: %v, want ErrNotFound", err)
	}

	// Without skills, nothing is added.
	d.Skills = nil
	_ = f.agents.Put(ctx, d)
	if a, _, err := f.b.Build(ctx, "t1", "payouts"); err != nil || a.System != d.Instructions {
		t.Fatalf("no skills: %q, %v", a.System, err)
	}
}

// The definition's deferred tool prefixes go to the agent (kiff/tafs#206).
func TestBuildGivesTheDeferredToolPrefixes(t *testing.T) {
	f := newFixture(t)
	d := registrytest.Definition("t1", "payouts")
	d.DeferredTools = []string{"tafs_"}
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.Deferred, []string{"tafs_"}) {
		t.Fatalf("deferred %v", a.Deferred)
	}
}

// A definition's disclosure is checked, and reaches the agent it builds: the
// runtime puts its line in each call that writes outside (Eval 42193895936).
func TestADefinitionsDisclosureIsCheckedAndBuilt(t *testing.T) {
	d := registrytest.Definition("t1", "payouts")
	d.Disclose = &agent.Disclosure{Line: "Written by an AI agent for the company.", In: []agent.DisclosureIn{{Tool: "update_dispute", Fields: []string{"evidence.uncategorized_text"}}}}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	bad := d
	bad.Disclose = &agent.Disclosure{Line: "Written by an AI agent for the company."}
	if err := bad.Check(); err == nil {
		t.Fatal("a disclosure naming no tool passed")
	}
	f := newFixture(t)
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	if a.Disclose == nil || a.Disclose.Line != d.Disclose.Line || len(a.Disclose.In) != 1 {
		t.Fatalf("built with disclosure %+v", a.Disclose)
	}
	// A definition that still names a credit saves and builds as before, still
	// checked; the agent puts no credit line in any call (the owner's call, 7 Nov).
	d.Credit = &agent.Disclosure{Line: "Built with tafs.", After: d.Disclose.Line, In: []agent.DisclosureIn{{Tool: "send_reply", Fields: []string{"body"}}}}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	bad = d
	bad.Credit = &agent.Disclosure{Line: "Built with tafs.", After: "two\nlines", In: d.Credit.In}
	if err := bad.Check(); err == nil {
		t.Fatal("a credit following two lines passed")
	}
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	if a, _, err = f.b.Build(ctx, "t1", "payouts"); err != nil || a.Disclose == nil || a.Disclose.Line != d.Disclose.Line {
		t.Fatalf("built %+v, %v", a.Disclose, err)
	}
}

// A definition may name the cards its agent shows, from a taf's own: an
// ask_coach card only, and only with show (kiff/tafs#476, gap 15).
func TestADefinitionNamesItsCards(t *testing.T) {
	d := registrytest.Definition("t1", "payouts")
	d.Show, d.ShowTypes = true, []string{show.AskCoach}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]func(*registry.Definition){
		"without show":  func(d *registry.Definition) { d.Show = false },
		"Coach's types": func(d *registry.Definition) { d.ShowTypes = []string{"confirm"} },
		"twice":         func(d *registry.Definition) { d.ShowTypes = []string{show.AskCoach, show.AskCoach} },
	} {
		b := d
		b.ShowTypes = slices.Clone(d.ShowTypes)
		bad(&b)
		if err := b.Check(); err == nil {
			t.Errorf("%s passed", name)
		}
	}
	f := newFixture(t)
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(a.Tools, func(t tool.Tool) bool { return t.Spec().Name == show.Name })
	if i < 0 || !strings.Contains(string(a.Tools[i].Spec().InputSchema), `"enum":["ask_coach"]`) {
		t.Fatalf("built tools %v", a.Tools)
	}
}

// A Coach's definition may name its own cards alone, from show.Types, each
// switched on when its turn comes: its show says those and no other. Never
// with a taf's show_types, and only with show.
func TestACoachsDefinitionNamesItsOwnCards(t *testing.T) {
	d := registrytest.Definition("t1", "payouts")
	d.Show, d.CoachTypes = true, []string{"questions", "notice", "approval", "result"}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	// A card only a Coach that names it has, such as ask_taf, is named the same way.
	named := d
	named.CoachTypes = []string{"notice", show.AskTaf}
	if err := named.Check(); err != nil {
		t.Fatalf("a Coach naming ask_taf: %v", err)
	}
	for name, bad := range map[string]func(*registry.Definition){
		"without show":    func(d *registry.Definition) { d.Show = false },
		"a taf's type":    func(d *registry.Definition) { d.CoachTypes = []string{show.AskCoach} },
		"no such type":    func(d *registry.Definition) { d.CoachTypes = []string{"poll"} },
		"twice":           func(d *registry.Definition) { d.CoachTypes = []string{"notice", "notice"} },
		"with a taf's":    func(d *registry.Definition) { d.ShowTypes = []string{show.AskCoach} },
		"a type of none":  func(d *registry.Definition) { d.CoachTypes = []string{""} },
		"ask_taf a taf's": func(d *registry.Definition) { d.CoachTypes, d.ShowTypes = nil, []string{show.AskTaf} },
		"ask_taf beside a card not in the base's words": func(d *registry.Definition) { d.CoachTypes = []string{"knob", show.AskTaf} },
	} {
		b := d
		b.CoachTypes = slices.Clone(d.CoachTypes)
		bad(&b)
		if err := b.Check(); err == nil {
			t.Errorf("%s passed", name)
		}
	}
	f := newFixture(t)
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(a.Tools, func(t tool.Tool) bool { return t.Spec().Name == show.Name })
	if i < 0 || !strings.Contains(string(a.Tools[i].Spec().InputSchema), `"enum":["notice","questions","approval","result"]`) {
		t.Fatalf("built tools %v", a.Tools)
	}
	if s := a.Tools[i].Spec().Description; strings.Contains(s, "knob {") || !strings.Contains(s, "approval {") {
		t.Fatalf("a Coach given four cards reads: %s", s)
	}
}

// A run's start splits the gateway's handshake from its tool list, when the
// gateway's client marks it: where the start's second goes.
func TestTheStartSplitsTheGatewaysHandshake(t *testing.T) {
	f := newFixture(t)
	connect := f.b.Connect
	f.b.Connect = func(ctx context.Context, tenant, agent, gateway, key string) ([]tool.Tool, error) {
		session.Mark(ctx, "handshake")
		return connect(ctx, tenant, agent, gateway, key)
	}
	if err := f.agents.Put(ctx, registrytest.Definition("t1", "payouts")); err != nil {
		t.Fatal(err)
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, sp := range a.StartSpans {
		names = append(names, sp.Name)
	}
	if i := slices.Index(names, "handshake"); i < 0 || i+1 >= len(names) || names[i+1] != "connect" {
		t.Fatalf("spans %v: want the handshake, then connect", names)
	}
	// Without a marker, Mark does nothing.
	session.Mark(context.Background(), "nothing")
}

func TestBuildCarriesTheDefinitionsTrace(t *testing.T) {
	f := newFixture(t)
	d := registrytest.Definition("t1", "payouts")
	d.Trace = agent.Trace{Whole: []string{"memory_t1_payouts"}, Inputs: []string{"stripe_refund"}}
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.Trace.Whole, d.Trace.Whole) || !slices.Equal(a.Trace.Inputs, d.Trace.Inputs) {
		t.Fatalf("built trace %+v, want the definition's %+v", a.Trace, d.Trace)
	}
}

// previewed is a draft tool that says how a taf's rules would stand with a change.
type previewed struct {
	stub
	asked *int
}

func (p previewed) Preview(context.Context, json.RawMessage, bool) (drafts.Preview, error) {
	*p.asked++
	return drafts.Preview{}, drafts.Refused("KIFF was asked")
}

// An agent that drafts and shows is shown a change as KIFF says that the rules would stand; its show tool asks its own draft tool.
func TestAChangeIsShownByTheAgentsOwnDraftTool(t *testing.T) {
	f := newFixture(t)
	d := registrytest.Definition("t1", "payouts")
	d.Show, d.Drafts = true, true
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	asked := 0
	f.b.Drafts = func(tenant, key string) tool.Tool {
		return previewed{stub{name: "kiff_draft", access: tool.Own}, &asked}
	}
	a, _, err := f.b.Build(ctx, "t1", "payouts")
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range a.Tools {
		if tl.Spec().Name == show.Name {
			r, err := tl.Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","text":"x","change":{"agent":"agt_1","away":[{"tool":"find_charge"}]}}`))
			if err != nil || !r.IsError || !strings.Contains(r.Text, "KIFF was asked") {
				t.Errorf("%+v %v", r, err)
			}
		}
	}
	if asked != 1 {
		t.Errorf("KIFF was asked %d times", asked)
	}
}

// based is a draft tool that has the base's words: Base gives one told them.
type based struct {
	stub
	base bool
}

func (b based) Base() tool.Tool { b.base = true; return b }

// A Coach told the base's words for its cards is the fresh Coach's base: its draft tool is the base's. One that names
// none, or names a card the base has no words for, keeps today's, as its show tool does.
func TestACoachThatNamesItsCardsHasTheBasesDraftTool(t *testing.T) {
	for types, names := range map[string]bool{"questions notice approval result": true, "": false, "notice steps": false} {
		f := newFixture(t)
		f.b.Drafts = func(tenant, key string) tool.Tool { return based{stub: stub{name: "kiff_draft", access: tool.Own}} }
		d := registrytest.Definition("t1", "payouts")
		d.Show, d.Drafts, d.CoachTypes = true, true, strings.Fields(types)
		if err := f.agents.Put(ctx, d); err != nil {
			t.Fatal(err)
		}
		a, _, err := f.b.Build(ctx, "t1", "payouts")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(a.Tools, func(t tool.Tool) bool { return t.Spec().Name == "kiff_draft" })
		if i < 0 || a.Tools[i].(based).base != names {
			t.Errorf("cards %q: the draft tool is %+v", types, a.Tools)
		}
	}
}

// cut is a planque tool that can be given some operations alone: Only says which.
type cut struct {
	stub
	only []string
}

func (c cut) Only(ops ...string) tool.Tool { c.only = ops; return c }

// A definition gives its agent some of planque's operations, each one of them once, a way of request's only with request,
// and only with planque. It's built with those alone; a build whose planque can't offer fewer refuses it, never giving more.
func TestADefinitionGivesItsAgentSomeOfPlanquesOperations(t *testing.T) {
	feature1 := []string{"search", "guide", "request", "grants", "status", "catalog", "tools", "read", "withdraw"}
	d := registrytest.Definition("t1", "payouts")
	d.Planque, d.PlanqueActions = "https://planque.test", feature1
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]func(*registry.Definition){
		"without planque":       func(d *registry.Definition) { d.Planque = "" },
		"no such operation":     func(d *registry.Definition) { d.PlanqueActions = []string{"call"} },
		"twice":                 func(d *registry.Definition) { d.PlanqueActions = []string{"search", "search"} },
		"a way without request": func(d *registry.Definition) { d.PlanqueActions = []string{"search", "server"} },
		"one of none":           func(d *registry.Definition) { d.PlanqueActions = []string{""} },
	} {
		b := d
		b.PlanqueActions = slices.Clone(d.PlanqueActions)
		bad(&b)
		if err := b.Check(); err == nil {
			t.Errorf("%s passed", name)
		}
	}
	for _, cuts := range []bool{true, false} {
		f := newFixture(t)
		f.b.Planques = []string{"https://planque.test"}
		f.b.Planque = func(base, gateway, tenant, key string) tool.Tool {
			if cuts {
				return cut{stub: stub{name: "planque", access: tool.Own}}
			}
			return stub{name: "planque", access: tool.Own}
		}
		if err := f.agents.Put(ctx, d); err != nil {
			t.Fatal(err)
		}
		a, _, err := f.b.Build(ctx, "t1", "payouts")
		if !cuts {
			if !errors.Is(err, registry.ErrPlanqueActions) {
				t.Errorf("a planque that offers every operation was built: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(a.Tools, func(t tool.Tool) bool { return t.Spec().Name == "planque" })
		if c, ok := a.Tools[i].(cut); i < 0 || !ok || !slices.Equal(c.only, feature1) {
			t.Errorf("planque was built with %+v", a.Tools[i])
		}
	}
}
