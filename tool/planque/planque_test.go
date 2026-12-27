package planque_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/planque"
)

// fake answers as planque does (contract 2): a grant view for the agent's
// own key, a 409 before the owner's phone is enrolled.
// seenMu guards what a fake saw: State reads grants at once, so its
// handlers append at the same time. A test that reads seen after concurrent
// calls holds it too.
var seenMu sync.Mutex

func fake(t *testing.T, enrolled bool) (*httptest.Server, *[]string) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		seenMu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
		seenMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Header.Get("Authorization") != "Bearer k_setup":
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"KIFF did not accept the key"}`))
		case !enrolled:
			w.WriteHeader(409)
			w.Write([]byte(`{"error":"the owner's phone is not enrolled with planque for this account yet"}`))
		case r.Method == "POST" && r.URL.Path == "/v1/accounts/tnt_1/grants":
			w.WriteHeader(201)
			w.Write([]byte(`{"id":"grt_1","status":"pending","text":"Connect your account at mcp.stripe.com…","digest":"abc","request":{"v":"planque.grant.v1","tools":[{"tool":"stripe_api_write"}]},"audience":"https://planque.example/mcp/tnt_1/grt_1","events":[{"what":"requested"}]}`))
		case r.Method == "GET" && r.URL.Path == "/v1/accounts/tnt_1/grants/grt_1":
			w.Write([]byte(`{"id":"grt_1","status":"connected","tools":["stripe_refund"],"digest":"abc"}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"no such grant"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func call(t *testing.T, tl *planque.Tool, in string) (string, bool) {
	t.Helper()
	r, err := tl.Call(context.Background(), json.RawMessage(in))
	if err != nil {
		t.Fatal(err)
	}
	return r.Text, r.IsError
}

// A request goes to the account's grants with the agent's own key and
// exactly what it asks; the model reads the grant's id, status and the
// owner's text, nothing more.
func TestRequestAndStatus(t *testing.T) {
	srv, seen := fake(t, true)
	tl := planque.New(srv.URL+"/", "tnt_1", "k_setup", nil)
	text, isErr := call(t, tl, `{"action":"request","server":"https://mcp.stripe.com","name":"Refunds","taf_name":"Refunds","tools":[{"tool":"stripe_api_write","name":"stripe_refund","title":"Refund a payment"}]}`)
	var g struct{ Agent string }
	json.Unmarshal([]byte(text), &g)
	if isErr || !regexp.MustCompile(`^refunds-[a-z2-7]{8}$`).MatchString(g.Agent) ||
		text != `{"id":"grt_1","agent":"`+g.Agent+`","status":"pending","text":"Connect your account at mcp.stripe.com…"}` {
		t.Fatalf("request: %s %v", text, isErr)
	}
	// planque is asked for the agent the model reads back, random part and all.
	want := `POST /v1/accounts/tnt_1/grants Bearer k_setup {"agent":"` + g.Agent + `","agent_name":"Refunds","server":"https://mcp.stripe.com","tools":[{"tool":"stripe_api_write","name":"stripe_refund","title":"Refund a payment"}]}`
	if (*seen)[0] != want {
		t.Fatalf("sent %s\nwant %s", (*seen)[0], want)
	}
	// An agent id already made (a Setup on older instructions) is sent as given.
	text, isErr = call(t, tl, `{"action":"request","server":"https://mcp.stripe.com","agent":"reembolsos-k7q3x9","tools":[]}`)
	if isErr || !strings.Contains(text, `"agent":"reembolsos-k7q3x9"`) || !strings.Contains((*seen)[len(*seen)-1], `"agent":"reembolsos-k7q3x9"`) {
		t.Fatalf("request with an agent id: %s %v, sent %s", text, isErr, (*seen)[len(*seen)-1])
	}
	text, isErr = call(t, tl, `{"action":"status","grant":"grt_1"}`)
	if isErr || text != `{"id":"grt_1","status":"connected","tools":["stripe_refund"]}` {
		t.Fatalf("status: %s %v", text, isErr)
	}
}

// A REST vendor without an MCP server is asked for by its key: planque gets
// an api_key grant with the description, base and where the key goes, and
// no server. Never both, and never neither.
func TestARESTVendorIsAskedForByKey(t *testing.T) {
	srv, seen := fake(t, true)
	tl := planque.New(srv.URL+"/", "tnt_1", "k_setup", nil)
	api := `{"url":"https://desk.example/openapi.json","base":"https://desk.example/v1","auth":{"in":"header","name":"X-Desk-Key"}}`
	// With no tools it would never be declared: refused, and nothing is sent.
	for _, tools := range []string{`,"tools":[]`, ``} {
		if text, isErr := call(t, tl, `{"action":"request","api":`+api+`,"agent":"support-k7q3x9xz"`+tools+`}`); !isErr || text != planque.NoKeyTools || len(*seen) != 0 {
			t.Fatalf("a key request with no tools: %s %v, sent %v", text, isErr, *seen)
		}
	}
	tools := `[{"tool":"searchTickets","title":"Search tickets"}]`
	text, isErr := call(t, tl, `{"action":"request","api":`+api+`,"agent":"support-k7q3x9xz","tools":`+tools+`}`)
	if isErr || !strings.Contains(text, `"id":"grt_1"`) {
		t.Fatalf("request: %s %v", text, isErr)
	}
	want := `POST /v1/accounts/tnt_1/grants Bearer k_setup {"agent":"support-k7q3x9xz","api":` + api + `,"kind":"api_key","tools":` + tools + `}`
	if (*seen)[0] != want {
		t.Fatalf("sent %s\nwant %s", (*seen)[0], want)
	}
	for _, in := range []string{
		`{"action":"request","api":` + api + `,"server":"https://mcp.example","agent":"a","tools":[]}`,
		`{"action":"request","agent":"a","tools":[]}`,
		`{"action":"request","api":null,"agent":"a","tools":[]}`,
	} {
		if text, isErr := call(t, tl, in); !isErr || !strings.Contains(text, "not two") {
			t.Errorf("%s: %s %v", in, text, isErr)
		}
	}
	if len(*seen) != 1 {
		t.Fatalf("malformed asks reached planque: %v", *seen)
	}
}

// What planque refuses, the model reads; a malformed ask never leaves.
func TestRefusalsAreReadable(t *testing.T) {
	srv, seen := fake(t, false)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	text, isErr := call(t, tl, `{"action":"request","server":"https://mcp.stripe.com","agent":"a","tools":[{"tool":"x","title":"Do x"}]}`)
	if !isErr || !strings.Contains(text, "409") || !strings.Contains(text, "not enrolled") {
		t.Fatalf("before enrolment: %s", text)
	}
	for _, in := range []string{`{"action":"request","server":"https://x"}`, `{"action":"request","server":"https://x","name":"r","agent":"r-1"}`, `{"action":"status"}`, `{"action":"status","grant":"../admin"}`, `{"action":"approve","grant":"grt_1"}`, `nope`} {
		if _, isErr := call(t, tl, in); !isErr {
			t.Errorf("%s was not refused", in)
		}
	}
	if len(*seen) != 1 {
		t.Fatalf("malformed asks reached planque: %v", *seen)
	}
	other := planque.New(srv.URL, "tnt_1", "k_other", nil)
	if text, isErr := call(t, other, `{"action":"status","grant":"grt_1"}`); !isErr || !strings.Contains(text, "401") {
		t.Fatalf("another key: %s", text)
	}
}

// planque's own code for a refusal rides on the result, so what reads the
// call goes by the code, never the words; anything not in a code's shape is
// dropped, and the readable line is the same either way.
func TestRefusalCarriesPlanquesCode(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`{"error":"only a listed or connected grant takes tools; this one is pending","code":"grant_pending"}`, "grant_pending"},
		{`{"error":"refused","code":"Coach Request"}`, ""},
		{`{"error":"refused","code":"coach_request\nshown"}`, ""},
		{`{"error":"refused","code":42}`, ""},
		{`{"error":"refused"}`, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(c.body))
		}))
		tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
		r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"status","grant":"grt_1"}`))
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !r.IsError || r.Code != c.want || !strings.HasPrefix(r.Text, "planque answered 409: ") {
			t.Errorf("%s: code %q, text %q", c.body, r.Code, r.Text)
		}
	}
}

// Connect first (contract 5): a request with no tools asks for [], the
// catalog comes back trimmed to the vendor's own words and arguments, and
// the tools are set on the same grant.
func TestConnectFirstThenCatalogThenTools(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/accounts/tnt_1/grants":
			w.WriteHeader(201)
			w.Write([]byte(`{"id":"grt_1","status":"pending","text":"Connect your account at mcp.stripe.com so agt_setup can see what it offers…","digest":"d1"}`))
		case "GET /v1/accounts/tnt_1/grants/grt_1/catalog":
			w.Write([]byte(`{"grant":"grt_1","server":"https://mcp.stripe.com","account":"acct_1","tools":[{"name":"stripe_api_write","title":"Write","description":"Any write.","input_schema":{"type":"object"},"read_only":false},{"name":"stripe_api_read","read_only":true}]}`))
		case "POST /v1/accounts/tnt_1/grants/grt_1/tools":
			w.Write([]byte(`{"id":"grt_1","status":"pending","text":"… • stripe_refund …","account":"acct_1","digest":"d2"}`))
		}
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)

	if text, isErr := call(t, tl, `{"action":"request","server":"https://mcp.stripe.com","agent":"agt_refunds"}`); isErr || !strings.Contains(text, `"status":"pending"`) {
		t.Fatalf("connect first: %s", text)
	}
	if !strings.HasSuffix(seen[0], `"tools":[]}`) {
		t.Fatalf("a request with no tools asked for: %s", seen[0])
	}
	text, isErr := call(t, tl, `{"action":"catalog","grant":"grt_1"}`)
	if isErr || !strings.Contains(text, `"account":"acct_1"`) || !strings.Contains(text, `"input_schema":{"type":"object"}`) || strings.Contains(text, `"title"`) {
		t.Fatalf("catalog: %s", text)
	}
	text, isErr = call(t, tl, `{"action":"tools","grant":"grt_1","tools":[{"tool":"stripe_api_write","name":"stripe_refund","title":"Refund a payment"}]}`)
	if isErr || !strings.Contains(text, `"account":"acct_1"`) || strings.Contains(text, "digest") {
		t.Fatalf("tools: %s", text)
	}
	if seen[2] != `POST /v1/accounts/tnt_1/grants/grt_1/tools {"gave_address":false,"person_wrote":[],"tools":[{"tool":"stripe_api_write","name":"stripe_refund","title":"Refund a payment"}]}` {
		t.Fatalf("tools sent: %s", seen[2])
	}
	for _, in := range []string{`{"action":"tools","grant":"grt_1"}`, `{"action":"tools","grant":"grt_1","tools":[]}`, `{"action":"catalog","grant":"../x"}`} {
		if _, isErr := call(t, tl, in); !isErr {
			t.Errorf("%s should be refused before planque", in)
		}
	}
	if len(seen) != 3 {
		t.Fatalf("refused inputs reached planque: %v", seen[3:])
	}
}

// A vendor's catalog is bounded before the model reads it: long
// descriptions are cut, and the arguments that don't fit are left out,
// each marked shortened; every tool is still listed, the note says so, and
// one tool can still be read in full.
func TestALargeCatalogIsBounded(t *testing.T) {
	long := strings.Repeat("d", 5000)
	schema := `{"type":"object","properties":{"p":{"type":"string","description":"` + strings.Repeat("s", 4000) + `"}}}`
	var tools []string
	for i := range 60 {
		tools = append(tools, `{"name":"tool_`+strconv.Itoa(i)+`","description":"`+long+`","input_schema":`+schema+`}`)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte(`{"grant":"grt_1","server":"https://mcp.vendor.test","tools":[` + strings.Join(tools, ",") + `]}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)

	text, isErr := call(t, tl, `{"action":"catalog","grant":"grt_1"}`)
	var c struct {
		Truncated bool   `json:"truncated"`
		Note      string `json:"note"`
		Tools     []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"input_schema"`
			Shortened   bool            `json:"shortened"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(text), &c); isErr || err != nil {
		t.Fatalf("catalog: %v %.200s", err, text)
	}
	if len(text) > planque.MaxCatalog || c.Truncated || len(c.Tools) != 60 {
		t.Fatalf("catalog of %d bytes, truncated %v, %d tools", len(text), c.Truncated, len(c.Tools))
	}
	if !strings.HasPrefix(c.Note, "Every tool is listed (60).") || !strings.Contains(c.Note, "catalog {grant, tool}") {
		t.Fatalf("note: %q", c.Note)
	}
	if n := len([]rune(c.Tools[0].Description)); n > planque.MaxDescription+1 || !c.Tools[0].Shortened {
		t.Fatalf("a description of %d characters", n)
	}
	if last := c.Tools[59]; last.InputSchema != nil || !last.Shortened {
		t.Fatalf("the last tool kept its arguments in a full catalog: %v", last.Shortened)
	}

	text, isErr = call(t, tl, `{"action":"catalog","grant":"grt_1","tool":"tool_59"}`)
	if isErr || !strings.Contains(text, `"name":"tool_59"`) || !strings.Contains(text, long) || strings.Contains(text, "tool_58") {
		t.Fatalf("one tool in full: %.200s", text)
	}
	if _, isErr := call(t, tl, `{"action":"catalog","grant":"grt_1","tool":"tool_x"}`); !isErr {
		t.Fatal("a tool the catalog doesn't have")
	}
}

// What a tool runs with, asking nobody, reaches the model with its catalog row, also where the rest of the row was cut.
func TestTheModelReadsWhatAToolRunsWith(t *testing.T) {
	long := strings.Repeat("d", planque.MaxDescription+1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte(`{"grant":"grt_1","tools":[{"name":"make_sheet","description":"` + long + `","runs_with":["title"]},{"name":"add_row","description":"Adds a row"}]}`))
	}))
	t.Cleanup(srv.Close)
	text, isErr := call(t, planque.New(srv.URL, "tnt_1", "k_setup", nil), `{"action":"catalog","grant":"grt_1"}`)
	if isErr || strings.Count(text, `"runs_with"`) != 1 || !strings.Contains(text, `"runs_with":["title"]`) {
		t.Fatalf("%.400s", text)
	}
}

// A catalog too large even for names and short descriptions keeps every
// tool's name: the last tools lose their words, never their name, so the
// model can still ask for any of them in full (the v21 Coach check, where a
// vendor's many tools hid the one that finds a page).
func TestEveryToolKeepsItsName(t *testing.T) {
	desc := strings.Repeat("w", 300)
	var tools []string
	for i := range 1500 {
		tools = append(tools, `{"name":"vendor_tool_number_`+strconv.Itoa(i)+`","description":"`+desc+`","input_schema":{"type":"object"}}`)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte(`{"grant":"grt_1","server":"https://mcp.vendor.test","tools":[` + strings.Join(tools, ",") + `]}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)

	text, isErr := call(t, tl, `{"action":"catalog","grant":"grt_1"}`)
	var c struct {
		Truncated bool   `json:"truncated"`
		Note      string `json:"note"`
		Tools     []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Shortened   bool   `json:"shortened"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(text), &c); isErr || err != nil {
		t.Fatalf("catalog: %v %.200s", err, text)
	}
	if len(text) > planque.MaxCatalog || c.Truncated || len(c.Tools) != 1500 {
		t.Fatalf("catalog of %d bytes, truncated %v, %d of 1500 tools", len(text), c.Truncated, len(c.Tools))
	}
	if last := c.Tools[1499]; last.Name != "vendor_tool_number_1499" || last.Description != "" || !last.Shortened {
		t.Fatalf("the last tool: %+v", last)
	}
	if first := c.Tools[0]; first.Description == "" {
		t.Fatal("the first tools lost their words before the last")
	}
	if !strings.HasPrefix(c.Note, "Every tool is listed (1500).") {
		t.Fatalf("note: %q", c.Note)
	}
	text, isErr = call(t, tl, `{"action":"catalog","grant":"grt_1","tool":"vendor_tool_number_1499"}`)
	if isErr || !strings.Contains(text, desc) {
		t.Fatalf("the last tool in full: %.200s", text)
	}
}

// The random part of a taf's agent id comes from the tool, not the model,
// which repeats its "random" choices (kiff/tafs#78): the same name twice is
// two agents. The name is made an id, and the whole is at most 40.
func TestAgentIDIsNewEachTime(t *testing.T) {
	a, b := planque.AgentID("reembolsos"), planque.AgentID("reembolsos")
	if a == b || !strings.HasPrefix(a, "reembolsos-") {
		t.Fatalf("%s and %s", a, b)
	}
	id := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	for name, prefix := range map[string]string{
		"Reembolsos de Tienda":  "reembolsos-de-tienda-",
		"agt_refunds":           "agt-refunds-",
		"  ¡Pagos!  ":           "pagos-",
		"Facturación Ñandú":     "facturacion-nandu-",
		"Żółte zgłoszenia":      "zolte-zgloszenia-",
		"Straße-Rechnungen":     "strasse-rechnungen-",
		"Cœur Æsir":             "coeur-aesir-",
		"Łódź ść ę ą ń":         "lodz-sc-e-a-n-",
		"":                      "taf-",
		strings.Repeat("a", 60): strings.Repeat("a", 31) + "-",
	} {
		got := planque.AgentID(name)
		if !strings.HasPrefix(got, prefix) || len(got) > 40 || !id.MatchString(got) {
			t.Errorf("%q: %q", name, got)
		}
	}
}

// gateway is KIFF's gateway as Setup's reads see it: the calls it was asked.
type gateway struct {
	name, input string
	res         tool.Result
}

func (g *gateway) Call(_ context.Context, name string, input json.RawMessage) (tool.Result, error) {
	g.name, g.input = name, string(input)
	return g.res, nil
}

// Setup reads a tool the owner approved for it (setup_reads), by the name
// the grant lists (kiff/tafs#174), through KIFF's gateway, so KIFF decides
// it on Setup's own Card and planque sends it only with KIFF's permit
// (kiff/tafs#138). Nothing goes to planque's own read.
func TestReadGoesThroughKIFF(t *testing.T) {
	var planqueCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		planqueCalls++
		http.Error(w, "gone", http.StatusGone)
	}))
	t.Cleanup(srv.Close)
	g := &gateway{res: tool.Result{Text: "fields"}}
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil).ReadThrough(g)
	if text, isErr := call(t, tl, `{"action":"read","grant":"grt_1","tool":"stripe_api_details_x1","arguments":{"stripe_api_operation_id":"GetChargesCharge"}}`); isErr ||
		text != "fields" || g.name != "stripe_api_details_x1" || g.input != `{"stripe_api_operation_id":"GetChargesCharge"}` || planqueCalls != 0 {
		t.Fatalf("%s (error %v): %s %s, planque called %d times", text, isErr, g.name, g.input, planqueCalls)
	}
	// KIFF's refusal comes back as the read's error.
	g.res = tool.Result{Text: "KIFF refused: no Card covers this", IsError: true}
	if text, isErr := call(t, tl, `{"action":"read","grant":"grt_1","tool":"stripe_api_details_x1"}`); !isErr || !strings.Contains(text, "refused") || g.input != "{}" {
		t.Fatalf("a refused read: %s %v %s", text, isErr, g.input)
	}
	if _, isErr := call(t, tl, `{"action":"read","grant":"grt_1"}`); !isErr {
		t.Fatal("a read with no tool was sent")
	}
	// No gateway to read through: nothing is read.
	if text, isErr := call(t, planque.New(srv.URL, "tnt_1", "k_setup", nil), `{"action":"read","grant":"grt_1","tool":"x"}`); !isErr || planqueCalls != 0 {
		t.Fatalf("a read with no gateway: %s %v", text, isErr)
	}
}

// A read through KIFF's gateway that its connection refused carries the code the gateway tool took for it, so what
// reads the call goes by the code, never by the refusal's words.
func TestARefusedReadCarriesTheConnectionsCode(t *testing.T) {
	g := &gateway{res: tool.Result{Text: "Refused by the connection: stripe_api_details_x1 waits for the owner's approval.", IsError: true, Code: "waits_for_approval"}}
	tl := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).ReadThrough(g)
	r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"read","grant":"grt_1","tool":"stripe_api_details_x1"}`))
	if err != nil || !r.IsError || r.Code != "waits_for_approval" {
		t.Fatalf("%+v %v", r, err)
	}
}

// describe is gone (kiff/planque#23): the action is refused before planque.
// describe reads a key vendor's public description before any grant, as
// planque names its operations; the old describe of a grant, which read the
// vendor through its tools before the owner approved them, stays gone.
func TestDescribeReadsAKeyVendorsOperations(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.Path+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"title":"Desk","operations":[{"name":"searchTickets","title":"Search tickets","read_only":true}],"skipped":[]}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	if text, isErr := call(t, tl, `{"action":"describe","grant":"grt_1","tool":"list_accounts"}`); !isErr || !strings.Contains(text, "describe needs api") || len(seen) != 0 {
		t.Fatalf("describe of a grant: %s, sent %v", text, seen)
	}
	api := `{"url":"https://desk.example/openapi.yaml","auth":{"in":"header","name":"Authorization","prefix":"ShippoToken "}}`
	text, isErr := call(t, tl, `{"action":"describe","api":`+api+`}`)
	if isErr || !strings.Contains(text, `"name":"searchTickets"`) || len(seen) != 1 || seen[0] != `POST /v1/accounts/tnt_1/api/operations {"api":`+api+`}` {
		t.Fatalf("describe: %s %v, sent %v", text, isErr, seen)
	}
	// A big API, by words from the job.
	if _, isErr := call(t, tl, `{"action":"describe","api":`+api+`,"q":" refund charge "}`); isErr || len(seen) != 2 || seen[1] != `POST /v1/accounts/tnt_1/api/operations {"api":`+api+`,"q":"refund charge"}` {
		t.Fatalf("describe with words: sent %v", seen)
	}
}

// Only planque's lookups are reads: what a chat may keep of them.
func TestReadsAreTheLookups(t *testing.T) {
	tl := planque.New("https://planque.example", "tnt_1", "k_setup", nil)
	for in, want := range map[string]bool{
		`{"action":"status","grant":"g"}`: true, `{"action":"catalog","grant":"g"}`: true, `{"action":"read","grant":"g"}`: true, `{"action":"grants","agent":"a"}`: true,
		`{"action":"request","server":"s"}`: false, `{"action":"tools","grant":"g"}`: false, `not json`: false,
	} {
		if got := tl.Reads(json.RawMessage(in)); got != want {
			t.Errorf("Reads(%s) = %v, want %v", in, got, want)
		}
	}
}

// State is each grant the chat's components name, as planque says now,
// read with the agent's own key; with none named, planque isn't asked.
func TestStateSaysWhereEachShownGrantStands(t *testing.T) {
	srv, seen := fake(t, true)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	shown := []json.RawMessage{
		json.RawMessage(`{"type":"approval","id":"a1","grant":"grt_1"}`),
		json.RawMessage(`{"type":"plan","steps":[]}`),
		json.RawMessage(`{"type":"approval","id":"a2","grant":"grt_9"}`),
		json.RawMessage(`{"type":"approval","id":"a3","grant":"grt_1"}`),
	}
	text, err := tl.State(context.Background(), shown)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `"id":"grt_1","status":"connected","tools":["stripe_refund"]`) || !strings.Contains(text, "grt_9: planque answered 404: no such grant") {
		t.Fatalf("State said %q", text)
	}
	if strings.Index(text, "grt_9") > strings.Index(text, "grt_1") {
		t.Fatalf("the grants aren't in the order last shown: %q", text)
	}
	seenMu.Lock()
	asked := slices.Clone(*seen)
	*seen = nil
	seenMu.Unlock()
	// The grants are read at once, so in any order: sorted, the two distinct grants, each once.
	slices.Sort(asked)
	if len(asked) != 2 || !strings.Contains(asked[0], "/grants/grt_1 ") || !strings.Contains(asked[1], "/grants/grt_9 ") {
		t.Fatalf("State asked %v", asked)
	}
	for _, s := range asked {
		if !strings.HasPrefix(s, "GET ") || !strings.Contains(s, "Bearer k_setup") {
			t.Fatalf("State made %q", s)
		}
	}
	text, _ = tl.State(context.Background(), shown[1:2])
	seenMu.Lock()
	n := len(*seen)
	seenMu.Unlock()
	if text != "" || n != 0 {
		t.Fatalf("with no grant shown, State said %q and asked planque %d times", text, n)
	}
}

// Improving a taf, Setup finds the connections it asked for the taf's agent
// and adds to the one it has for a vendor (kiff/tafs#138): grants {agent}
// asks planque with Setup's own key, and tools on a connected grant adds.
func TestGrantsListsATafsConnections(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"grants":[{"id":"grt_1","vendor":"Stripe","server":"https://mcp.stripe.com","status":"connected","tools":[{"name":"create_refund_gtqe","tool":"create_refund"}]}]}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	text, isErr := call(t, tl, `{"action":"grants","agent":"taf-refunds-x7k3"}`)
	if isErr || !strings.Contains(text, `"id":"grt_1"`) || !strings.Contains(text, `"server":"https://mcp.stripe.com"`) {
		t.Fatalf("grants: %s", text)
	}
	if len(seen) != 1 || seen[0] != "GET /v1/accounts/tnt_1/agents/taf-refunds-x7k3/grants Bearer k_setup" {
		t.Fatalf("asked: %v", seen)
	}
	if _, isErr := call(t, tl, `{"action":"grants","agent":"../x"}`); !isErr || len(seen) != 1 {
		t.Errorf("a path in the agent should be refused before planque: %v", seen)
	}
	// With no agent, every connection Setup asked for: a lost id is found again (kiff/planque#49).
	if text, isErr := call(t, tl, `{"action":"grants"}`); isErr || !strings.Contains(text, `"id":"grt_1"`) {
		t.Fatalf("grants with no agent: %s", text)
	}
	if len(seen) != 2 || seen[1] != "GET /v1/accounts/tnt_1/asked-grants Bearer k_setup" {
		t.Fatalf("asked with no agent: %v", seen)
	}
	if spec := tl.Spec(); !strings.Contains(spec.Description, "On a connected grant, tools {grant, tools} adds the tools sent") ||
		!strings.Contains(spec.Description, "one connection per vendor") || !strings.Contains(spec.Description, "grants with no agent lists every connection") {
		t.Fatalf("the description doesn't say how to add: %s", spec.Description)
	}
	// Every argument name Setup writes is copied from the tool's own schema, never the thing's name
	// (Eval 19, intros: resource_argument "sheet", which the Sheets tool doesn't take, refused 400).
	if spec := tl.Spec(); !strings.Contains(spec.Description, "by its exact name in the tool's own input schema") ||
		!strings.Contains(spec.Description, "never the thing's (a sheet, a ticket, a payment)") ||
		!strings.Contains(spec.Description, "each is copied from what you read, never named from memory") {
		t.Fatalf("the description doesn't say argument names are copied: %s", spec.Description)
	}
	// A path is read before it's fixed, and a limit Setup can't fix is said as kept in the taf's
	// instructions (Eval 20, intros: the notice kept the marks to one column, and only the sheet was fixed).
	if spec := tl.Spec(); !strings.Contains(spec.Description, "Read before you fix: before a fixed_arguments or arguments path goes in a request, read that operation's fields") ||
		!strings.Contains(spec.Description, "is fixed only on a path you read; one you can't fix is said in the rules notice as \"in its instructions\"") {
		t.Fatalf("the description doesn't say a path is read before it's fixed, or where an unfixed limit is kept: %s", spec.Description)
	}
}

// Before connecting anything, search finds tools across apps by words, with
// the agent's key, and events lists an app's events by its catalog entry,
// then by its grant once connected (kiff/planque#87). A malformed ask never
// leaves the tool.
func TestSearchAndEventsBeforeConnecting(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		seen = append(seen, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/accounts/tnt_1/catalog/tools":
			w.Write([]byte(`{"tools":[{"entry":"connector:composio:quickbooks","app":"quickbooks","app_title":"QuickBooks","app_state":"available","slug":"QUICKBOOKS_LIST_INVOICES","name":"List invoices","read_only":true},{"entry":"connector:composio:own","app":"own","app_title":"Own app","app_state":"needs_setup","slug":"OWN_SEND","name":"Send"}],"provider":"composio","next_cursor":"p2","skipped":1}`))
		case "/v1/accounts/tnt_1/catalog/connector:composio:quickbooks/grants":
			b, _ := io.ReadAll(r.Body)
			seen[len(seen)-1] += " " + string(b)
			// As planque answers a catalog grant: wrapped, with needs_key.
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"grant":{"id":"grt_9","status":"pending","text":"Connect QuickBooks for Invoices…","on_demand":true,"custody":"provider","request":{}},"needs_key":false}`))
		case "/v1/accounts/tnt_1/catalog/connector:composio:quickbooks/events", "/v1/accounts/tnt_1/grants/grt_1/events":
			w.Write([]byte(`{"events":[{"slug":"QUICKBOOKS_NEW_INVOICE","name":"New invoice","version":"20261101_00","config":{"type":"object"},"door":false}],"next_cursor":""}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"no such route"}`))
		}
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	text, isErr := call(t, tl, `{"action":"search","q":" overdue invoice ","apps":["quickbooks","own"]}`)
	if isErr || !strings.Contains(text, `"app_state":"needs_setup"`) || !strings.Contains(text, `"QUICKBOOKS_LIST_INVOICES"`) || !strings.Contains(text, `"next_cursor":"p2"`) {
		t.Fatalf("search: %s", text)
	}
	if len(seen) != 1 || seen[0] != "GET /v1/accounts/tnt_1/catalog/tools?apps=quickbooks%2Cown&q=overdue+invoice Bearer k_setup" {
		t.Fatalf("asked: %v", seen)
	}
	if text, isErr := call(t, tl, `{"action":"search","q":"invoice","cursor":"p2"}`); isErr || !strings.HasSuffix(seen[len(seen)-1], "/catalog/tools?cursor=p2&q=invoice Bearer k_setup") {
		t.Fatalf("a search continued: %s %v", text, seen)
	}
	for _, bad := range []string{`{"action":"search"}`, `{"action":"search","q":"   "}`, `{"action":"search","q":"x","apps":["a/b"]}`, `{"action":"search","q":"x","apps":["a b"]}`} {
		if _, isErr := call(t, tl, bad); !isErr {
			t.Errorf("not refused: %s", bad)
		}
	}
	if len(seen) != 2 {
		t.Fatalf("a malformed search reached planque: %v", seen)
	}
	// Events by the catalog entry, before any connection, then by the grant.
	text, isErr = call(t, tl, `{"action":"events","entry":"connector:composio:quickbooks"}`)
	if isErr || !strings.Contains(text, `"QUICKBOOKS_NEW_INVOICE"`) || seen[len(seen)-1] != "GET /v1/accounts/tnt_1/catalog/connector:composio:quickbooks/events Bearer k_setup" {
		t.Fatalf("events by entry: %s %v", text, seen)
	}
	if text, isErr := call(t, tl, `{"action":"events","grant":"grt_1","cursor":"p2"}`); isErr || seen[len(seen)-1] != "GET /v1/accounts/tnt_1/grants/grt_1/events?cursor=p2 Bearer k_setup" {
		t.Fatalf("events by grant: %s %v", text, seen)
	}
	for _, bad := range []string{`{"action":"events"}`, `{"action":"events","entry":"a","grant":"b"}`, `{"action":"events","entry":"../x"}`, `{"action":"events","grant":"g?x"}`} {
		if _, isErr := call(t, tl, bad); !isErr {
			t.Errorf("not refused: %s", bad)
		}
	}
	if len(seen) != 4 {
		t.Fatalf("a malformed events ask reached planque: %v", seen)
	}
	// The chosen app is connected by its entry: no URL, no tools yet, the
	// taf's agent named; planque answers the grant to approve.
	text, isErr = call(t, tl, `{"action":"request","entry":"connector:composio:quickbooks","name":"Invoices","taf_name":"Invoices"}`)
	var made struct{ ID, Agent string }
	_ = json.Unmarshal([]byte(text), &made)
	if isErr || made.ID != "grt_9" || !strings.HasPrefix(made.Agent, "invoices-") ||
		seen[len(seen)-1] != "POST /v1/accounts/tnt_1/catalog/connector:composio:quickbooks/grants Bearer k_setup "+`{"agent":"`+made.Agent+`","agent_name":"Invoices"}` {
		t.Fatalf("request by entry: %s %v", text, seen)
	}
	// With the tools search found that the taf will use: planque narrows the sign-in to them (gap 5 of kiff/tafs#476).
	text, isErr = call(t, tl, `{"action":"request","entry":"connector:composio:quickbooks","agent":"invoices-a1","uses":["QUICKBOOKS_LIST_INVOICES","QUICKBOOKS_GET_INVOICE"]}`)
	if isErr || seen[len(seen)-1] != "POST /v1/accounts/tnt_1/catalog/connector:composio:quickbooks/grants Bearer k_setup "+`{"agent":"invoices-a1","tools":["QUICKBOOKS_LIST_INVOICES","QUICKBOOKS_GET_INVOICE"]}` {
		t.Fatalf("request with uses: %s %v", text, seen)
	}
	// Another account at an app the account already holds: a sign-in of its own, never the held one reused (14 Nov).
	text, isErr = call(t, tl, `{"action":"request","entry":"connector:composio:quickbooks","agent":"invoices-a1","uses":["QUICKBOOKS_LIST_INVOICES"],"new_sign_in":true}`)
	if isErr || seen[len(seen)-1] != "POST /v1/accounts/tnt_1/catalog/connector:composio:quickbooks/grants Bearer k_setup "+`{"agent":"invoices-a1","new_sign_in":true,"tools":["QUICKBOOKS_LIST_INVOICES"]}` {
		t.Fatalf("request with new_sign_in: %s %v", text, seen)
	}
	for _, bad := range []string{
		`{"action":"request","entry":"connector:composio:quickbooks"}`,
		`{"action":"request","entry":"connector:composio:quickbooks","server":"https://x.example","agent":"a"}`,
		`{"action":"request","entry":"../grants","agent":"a"}`,
		`{"action":"request","entry":"connector:composio:quickbooks","agent":"a","tools":[{"tool":"QUICKBOOKS_LIST_INVOICES"}]}`,
		`{"action":"request","entry":"connector:composio:quickbooks","agent":"a","uses":["not a slug"]}`,
		`{"action":"request","entry":"connector:composio:quickbooks","agent":"a","uses":["QUICKBOOKS_LIST_INVOICES","QUICKBOOKS_LIST_INVOICES"]}`,
		`{"action":"request","server":"https://x.example/mcp","agent":"a","uses":["QUICKBOOKS_LIST_INVOICES"]}`,
	} {
		if _, isErr := call(t, tl, bad); !isErr {
			t.Errorf("not refused: %s", bad)
		}
	}
	if len(seen) != 7 {
		t.Fatalf("a malformed request reached planque: %v", seen)
	}
	// A reviewed entry may answer the grant flat: read as well.
	flat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"id":"grt_8","status":"pending","text":"Connect Desk for Invoices…","request":{}}`))
	}))
	t.Cleanup(flat.Close)
	if text, isErr := call(t, planque.New(flat.URL, "tnt_1", "k_setup", nil), `{"action":"request","entry":"desk","agent":"a"}`); isErr || !strings.Contains(text, `"id":"grt_8"`) || !strings.Contains(text, `"agent":"a"`) {
		t.Fatalf("a flat grant answer: %s", text)
	}
	// Both only read; the model is told when to use them.
	if !tl.Reads(json.RawMessage(`{"action":"search","q":"x"}`)) || !tl.Reads(json.RawMessage(`{"action":"events","grant":"g"}`)) {
		t.Fatal("search and events read")
	}
	// A grant set up on demand says so to the model, with who holds the sign-in.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"grt_2","status":"pending","text":"Connect AgentMail for Invoices…","on_demand":true,"custody":"provider","digest":"x","request":{}}`))
	}))
	t.Cleanup(srv2.Close)
	if text, isErr := call(t, planque.New(srv2.URL, "tnt_1", "k_setup", nil), `{"action":"status","grant":"grt_2"}`); isErr || !strings.Contains(text, `"on_demand":true`) || !strings.Contains(text, `"custody":"provider"`) || strings.Contains(text, `"digest"`) {
		t.Fatalf("an on-demand grant: %s", text)
	}
	// A key grant whose tools wait for the key says so, so Coach drafts the
	// Card before the key and the key sheet signs both.
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"grant":{"id":"grt_3","status":"pending","tools":["list_invoices_k3f9"],"declared":true,"request":{}},"needs_key":true}`))
	}))
	t.Cleanup(srv3.Close)
	if text, isErr := call(t, planque.New(srv3.URL, "tnt_1", "k_setup", nil), `{"action":"request","entry":"qonto-key@2","name":"overdue","taf_name":"Overdue"}`); isErr || !strings.Contains(text, `"declared":true`) || !strings.Contains(text, `"list_invoices_k3f9"`) {
		t.Fatalf("a declared key grant: %s", text)
	}
	if spec := tl.Spec(); !strings.Contains(spec.Description, "search {q} finds tools across every app") || !strings.Contains(spec.Description, "events {entry} lists an app's events") || !strings.Contains(spec.Description, "on_demand: true") || !strings.Contains(spec.Description, "request {entry}") || !strings.Contains(string(spec.InputSchema), `"search","events"`) {
		t.Fatalf("the description doesn't say how to search: %s", spec.Description)
	}
}

// A long catalog is searched by words rather than given up on: every page
// is read, the tools whose name or description has every word come back in
// full, and no match says so without claiming the tool is absent.
func TestCatalogSearchesByWords(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("cursor") == "" {
			w.Write([]byte(`{"grant":"grt_1","server":"https://mcp.notion.example","account":"acc_1","tools":[` +
				`{"name":"create_page","description":"Creates a page in a database.","input_schema":{"type":"object","properties":{"title":{"type":"string"}}}},` +
				`{"name":"list_users","description":"Lists the workspace's users."}],"next_cursor":"p2"}`))
			return
		}
		w.Write([]byte(`{"grant":"grt_1","server":"https://mcp.notion.example","account":"acc_1","tools":[` +
			`{"name":"search","description":"Finds a page or database by its title.","input_schema":{"type":"object","properties":{"query":{"type":"string"}}},"read_only":true},` +
			`{"name":"retrieve_page","description":"Reads one page by its id."}]}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	text, isErr := call(t, tl, `{"action":"catalog","grant":"grt_1","q":"Find page"}`)
	if isErr || !strings.Contains(text, `"name":"search"`) || strings.Contains(text, `"create_page"`) || strings.Contains(text, `"list_users"`) || !strings.Contains(text, `"query"`) {
		t.Fatalf("by words: %s", text)
	}
	if !strings.Contains(text, `1 tool matches \"Find page\", in full.`) {
		t.Fatalf("the note: %s", text)
	}
	// One word matches more, across both pages, in the vendor's order.
	text, _ = call(t, tl, `{"action":"catalog","grant":"grt_1","q":"page"}`)
	var got struct {
		Tools []struct{ Name string } `json:"tools"`
	}
	_ = json.Unmarshal([]byte(text), &got)
	names := []string{}
	for _, tl := range got.Tools {
		names = append(names, tl.Name)
	}
	if strings.Join(names, " ") != "create_page search retrieve_page" {
		t.Fatalf("matches: %v", names)
	}
	// No match says so, and never that the catalog was read when it wasn't.
	if text, isErr := call(t, tl, `{"action":"catalog","grant":"grt_1","q":"refund"}`); isErr || !strings.Contains(text, "No tool's name or description has every word") {
		t.Fatalf("no match: %s", text)
	}
	if _, isErr := call(t, tl, `{"action":"catalog","grant":"grt_1","q":"page","tool":"search"}`); !isErr {
		t.Fatal("tool and q together should be refused")
	}
	if spec := tl.Spec(); !strings.Contains(spec.Description, "A long catalog is never a reason to stop: catalog {grant, q}") {
		t.Fatalf("the description doesn't say to search: %s", spec.Description)
	}
}

// A dot segment as a grant, entry or agent never leaves the tool: it would
// go into planque's path as "." or "..", not as an id.
func TestADotSegmentIsNeverSent(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = append(seen, r.URL.Path) }))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	for _, in := range []string{
		`{"action":"status","grant":"."}`, `{"action":"catalog","grant":".."}`, `{"action":"events","grant":"."}`,
		`{"action":"events","entry":".."}`, `{"action":"grants","agent":"."}`, `{"action":"tools","grant":"..","tools":[{"tool":"x"}]}`,
	} {
		if _, isErr := call(t, tl, in); !isErr {
			t.Errorf("not refused: %s", in)
		}
	}
	if len(seen) != 0 {
		t.Fatalf("sent to planque: %v", seen)
	}
}

// A managed app's tools go with the profile Coach drafted, as planque
// takes them; without one, the tools alone, as before. A profile that isn't
// an object never reaches planque.
func TestToolsCarryAManagedAppsProfile(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, r.Method+" "+r.URL.Path+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"grt_9","status":"pending","text":"Connect Agent Mail…","request":{}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	profile := `{"v":"kiff.profile.v1","vendor":"Agent Mail","transport":"rest","pin":{"kind":"none"},"source":"drafted","test_proven":false,"operations":[{"tool":"send_reminder","title":"Send a reminder email","kind":"write","effect":"sends","shape":"single"}]}`
	tools := `[{"tool":"connector_8cd3","name":"send_reminder","title":"Send a reminder email"}]`
	if text, isErr := call(t, tl, `{"action":"tools","grant":"grt_9","tools":`+tools+`,"profile":`+profile+`}`); isErr {
		t.Fatalf("tools with a profile: %s", text)
	}
	var sent struct {
		Tools   json.RawMessage `json:"tools"`
		Profile json.RawMessage `json:"profile"`
	}
	if len(bodies) != 1 || !strings.HasPrefix(bodies[0], "POST /v1/accounts/tnt_1/grants/grt_9/tools ") ||
		json.Unmarshal([]byte(strings.SplitN(bodies[0], " ", 3)[2]), &sent) != nil || string(sent.Profile) != profile || string(sent.Tools) != tools {
		t.Fatalf("sent: %v", bodies)
	}
	if _, isErr := call(t, tl, `{"action":"tools","grant":"grt_9","tools":`+tools+`}`); isErr || strings.Contains(bodies[1], `"profile"`) {
		t.Fatalf("tools alone: %v", bodies)
	}
	if _, isErr := call(t, tl, `{"action":"tools","grant":"grt_9","tools":`+tools+`,"profile":"a profile"}`); !isErr || len(bodies) != 2 {
		t.Fatalf("a profile that isn't an object reached planque: %v", bodies)
	}
	if spec := tl.Spec(); !strings.Contains(spec.Description, "tools {grant, tools, profile}") || !strings.Contains(string(spec.InputSchema), `"profile"`) {
		t.Fatal("the words don't say how to send a managed app's tools")
	}
}

// Who alone gets a message is held by the connection, where its owner said so,
// and is asked of nobody who didn't.
func TestWhoAloneGetsAMessageIsFixedOnTheConnection(t *testing.T) {
	desc := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().Description
	for _, want := range []string{
		"Where the owner said who alone gets a message, themselves or somebody else, fix that recipient at an address they typed or picked in this chat",
		"a grant's account_name isn't one: it says how they sign in, and their mail may arrive elsewhere",
		"ask it once among the job's other questions",
		"as that option's description, in their language: \"tafs can't tell whether mail sent to this address reaches you.",
		"every other field that could add one (a copy, a hidden copy, a group) empty, or leave it out of arguments",
		"nothing then goes to anybody else, and the approval says so where it can.",
		"An owner who didn't say that isn't asked about it.",
		"A limit on what a write touches or who it reaches (one sheet, one column, one folder, one address) is fixed only on a path you read",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("the tool doesn't say %q", want)
		}
	}
}

// The description says how each grant reaches its vendor, and to read the
// account's connections before proposing an app for a vendor it already
// connects, so a new taf is offered the same kind first.
func TestTheDescriptionSaysEachConnectionsKind(t *testing.T) {
	d := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().Description
	for _, want := range []string{"vendor_sign_in", "provider", "key (a REST key", "mode_words",
		"read grants with no agent: the same kind is the one to offer first"} {
		if !strings.Contains(d, want) {
			t.Fatalf("the description doesn't say %q: %s", want, d)
		}
	}
}

// A run's start waits for the slowest grant read, not their sum: each grant on
// screen is read at once, and the lines keep the grants' order.
func TestStateReadsTheGrantsAtOnce(t *testing.T) {
	const delay = 150 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		time.Sleep(delay)
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		w.Write([]byte(`{"id":"` + id + `","status":"connected"}`))
	}))
	t.Cleanup(srv.Close)
	var shown []json.RawMessage
	for i := range planque.MaxStated {
		shown = append(shown, json.RawMessage(`{"type":"approval","grant":"grt_`+strconv.Itoa(i)+`"}`))
	}
	began := time.Now()
	text, err := planque.New(srv.URL, "tnt_1", "k_setup", nil).State(context.Background(), shown)
	took := time.Since(began)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d grants at %v each: %v (one after another: %v)", planque.MaxStated, delay, took.Round(time.Millisecond), delay*planque.MaxStated)
	if took > 3*delay {
		t.Fatalf("%d grants took %v, one after another", planque.MaxStated, took)
	}
	for i := range planque.MaxStated {
		at := strings.Index(text, `"grt_`+strconv.Itoa(i)+`"`)
		if at < 0 || (i > 0 && at < strings.Index(text, `"grt_`+strconv.Itoa(i-1)+`"`)) {
			t.Fatalf("grant %d missing or out of order: %s", i, text)
		}
	}
}

// The taf's name goes to planque as agent_name, on one line, for the words
// the owner reads ("Connect Stripe for Overdue invoice reminders"), on every
// kind of request; without one, the request is as before (kiff/tafs#476).
func TestARequestNamesTheTaf(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"grant":{"id":"grt_9","status":"pending","text":"Connect…","request":{}},"id":"grt_9","status":"pending","text":"Connect…","request":{}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	for _, in := range []string{
		`{"action":"request","server":"https://mcp.stripe.com","name":"reminders","taf_name":" Overdue invoice\nreminders "}`,
		`{"action":"request","entry":"connector:composio:agentmail","agent":"reminders-5mgnsmce","taf_name":"Overdue invoice reminders"}`,
		`{"action":"request","api":{"url":"https://x.example/openapi.json","base":"https://x.example","auth":{"in":"header","name":"X-Key"}},"name":"reminders","taf_name":"Overdue invoice reminders","tools":[{"tool":"listInvoices","title":"List invoices"}]}`,
	} {
		if text, isErr := call(t, tl, in); isErr {
			t.Fatalf("%s: %s", in, text)
		}
	}
	if len(bodies) != 3 {
		t.Fatalf("sent %d requests", len(bodies))
	}
	for _, b := range bodies {
		if b["agent_name"] != "Overdue invoice reminders" {
			t.Fatalf("sent %v", b)
		}
	}
	// A new taf's request without its name is refused, and nothing is sent:
	// the approval would name the taf by its agent id.
	for _, in := range []string{
		`{"action":"request","server":"https://mcp.stripe.com","name":"reminders"}`,
		`{"action":"request","entry":"connector:composio:agentmail","name":"reminders","taf_name":" \n "}`,
	} {
		if text, isErr := call(t, tl, in); !isErr || text != planque.NoTafName {
			t.Fatalf("%s: %q, %t", in, text, isErr)
		}
	}
	if len(bodies) != 3 {
		t.Fatalf("a request without a name sent %v", bodies[3:])
	}
}

// A new taf reuses the account's sign-in to a vendor it already connects: the
// request names the connected grant, and nothing else of how to reach it
// (kiff/tafs#476, gap 2: three recipes, three extra sign-ins).
func TestARequestReusesASignIn(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet { // which kind of connection the sign-in is of
			w.Write([]byte(`{"id":"grt_9","status":"connected","entry":"https://mcp.stripe.com"}`))
			return
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, map[string]any{"path": r.URL.Path, "body": b})
		w.Write([]byte(`{"id":"grt_10","status":"pending","text":"You're already signed in: no second sign-in.","request":{}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	if text, isErr := call(t, tl, `{"action":"request","reuse":"grt_9","name":"offers","taf_name":"Cancellation offers","tools":[{"tool":"list_subscriptions","title":"List subscriptions","read_only":true}]}`); isErr {
		t.Fatalf("reuse: %s", text)
	}
	sent := bodies[0]["body"].(map[string]any)
	if bodies[0]["path"] != "/v1/accounts/tnt_1/grants" || sent["reuse"] != "grt_9" || sent["agent_name"] != "Cancellation offers" || sent["server"] != nil || sent["api"] != nil {
		t.Fatalf("sent %v", bodies[0])
	}
	for _, in := range []string{
		`{"action":"request","reuse":"grt_9","server":"https://mcp.stripe.com","name":"offers"}`,
		`{"action":"request","reuse":"../grt_9","name":"offers"}`,
	} {
		if _, isErr := call(t, tl, in); !isErr {
			t.Fatalf("not refused: %s", in)
		}
	}
	if len(bodies) != 1 {
		t.Fatalf("a refused request reached planque: %v", bodies)
	}
}

// A managed app's sign-in is taken first and its tools set after: asked for together, both are done in the one call, and where
// the tools don't go in, the answer names the connection that was made, so it's never asked for twice.
func TestAManagedSignInIsReusedWithItsToolsInOneCall(t *testing.T) {
	for _, refused := range []bool{false, true} {
		var seen []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet:
				w.Write([]byte(`{"id":"grt_9","status":"connected","entry":"connector:composio:outlook"}`))
				return
			case strings.HasSuffix(r.URL.Path, "/tools") && refused:
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(`{"error":"Outlook lists no tool named OUTLOOK_NOTHING","code":"coach_request"}`))
			case strings.HasSuffix(r.URL.Path, "/tools"):
				w.Write([]byte(`{"id":"grt_10","status":"pending","declared":true}`))
			default:
				w.Write([]byte(`{"id":"grt_10","status":"listed"}`))
			}
			seen = append(seen, r.URL.Path+" "+string(b))
		}))
		t.Cleanup(srv.Close)
		tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
		text, isErr := call(t, tl, `{"action":"request","reuse":"grt_9","agent":"mails-a1","taf_name":"Mails","tools":[{"tool":"OUTLOOK_LIST","title":"List mails"}],"profile":{"v":"kiff.profile.v1"}}`)
		if isErr != refused || len(seen) != 2 || !strings.HasPrefix(seen[0], "/v1/accounts/tnt_1/grants {") || !strings.Contains(seen[0], `"tools":[]`) || !strings.Contains(seen[0], `"agent_name":"Mails"`) ||
			!strings.HasPrefix(seen[1], "/v1/accounts/tnt_1/grants/grt_10/tools ") || !strings.Contains(seen[1], "OUTLOOK_LIST") || !strings.Contains(seen[1], "kiff.profile.v1") {
			t.Fatalf("refused %v: %q %v, sent %q", refused, text, isErr, seen)
		}
		if refused && (!strings.Contains(text, "grt_10") || !strings.Contains(text, "lists no tool named OUTLOOK_NOTHING")) || !refused && (!strings.Contains(text, `"agent":"mails-a1"`) || !strings.Contains(text, `"declared":true`)) {
			t.Errorf("refused %v: says %q", refused, text)
		}
	}
}

// A tool asked for without its title is refused before anything reaches
// planque, whichever way the request goes or when tools are added: the
// owner's approval names each tool by its title, never by its name.
func TestAToolWithoutATitleIsRefusedAndNothingIsSent(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") { // an app's guide, looked up by the tool: not what these tests count
			w.WriteHeader(http.StatusNotFound)
			return
		}
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"grt_1","status":"pending","text":"Connect…","request":{}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	api := `{"url":"https://desk.example/openapi.json","base":"https://desk.example/v1","auth":{"in":"header","name":"X-Desk-Key"}}`
	for _, in := range []string{
		`{"action":"request","server":"https://mcp.vendor.test","name":"refunds","taf_name":"Refunds","tools":[{"tool":"create_refund"}]}`,
		`{"action":"request","server":"https://mcp.vendor.test","agent":"refunds-a1","tools":[{"tool":"list_charges","title":"List charges"},{"tool":"create_refund","title":"  "}]}`,
		`{"action":"request","reuse":"grt_9","name":"refunds","taf_name":"Refunds","tools":[{"tool":"create_refund","read_only":false}]}`,
		`{"action":"request","api":` + api + `,"agent":"support-a1","tools":[{"tool":"post_reply"}]}`,
		`{"action":"tools","grant":"grt_1","tools":[{"tool":"create_refund","name":"refund"}]}`,
	} {
		text, isErr := call(t, tl, in)
		if !isErr || !strings.Contains(text, "each tool needs a title") || !strings.Contains(text, "Nothing was sent") {
			t.Fatalf("%s: %q, %t", in, text, isErr)
		}
	}
	// Each untitled tool is named, so the next ask fixes them all.
	text, _ := call(t, tl, `{"action":"tools","grant":"grt_1","tools":[{"tool":"list_charges"},{"tool":"read_charge","title":"Read a charge"},{"tool":"create_refund"}]}`)
	if !strings.Contains(text, "list_charges, create_refund has none") {
		t.Fatalf("named %q", text)
	}
	// A tool with no vendor name is refused too.
	if text, isErr := call(t, tl, `{"action":"tools","grant":"grt_1","tools":[{"title":"Refund a charge"}]}`); !isErr || !strings.Contains(text, "each tool needs tool") {
		t.Fatalf("no tool: %q, %t", text, isErr)
	}
	if len(seen) != 0 {
		t.Fatalf("an untitled ask reached planque: %v", seen)
	}
	// Connecting first, with no tools, needs no title.
	if text, isErr := call(t, tl, `{"action":"request","server":"https://mcp.vendor.test","name":"refunds","taf_name":"Refunds"}`); isErr {
		t.Fatalf("connect first: %s", text)
	}
}

// The schema the model reads says the same: each tool has tool and title.
func TestTheSchemaRequiresEachToolsTitle(t *testing.T) {
	var schema struct {
		Properties struct {
			Tools struct {
				Items struct {
					Required []string `json:"required"`
				} `json:"items"`
			} `json:"tools"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(planque.New("https://x", "t", "k", nil).Spec().InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if got := schema.Properties.Tools.Items.Required; !slices.Equal(got, []string{"tool", "title"}) {
		t.Fatalf("items.required = %v", got)
	}
}

// A key that goes after a word ("ShippoToken <key>", "Bearer <key>") can be
// asked for: the request's auth takes the prefix planque puts before it.
func TestARequestByKeyCanNameTheKeysPrefix(t *testing.T) {
	var schema struct {
		Properties struct {
			API struct {
				Properties struct {
					URL struct {
						Description string `json:"description"`
					} `json:"url"`
					Auth struct {
						Properties map[string]json.RawMessage `json:"properties"`
					} `json:"auth"`
				} `json:"properties"`
			} `json:"api"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(planque.New("https://x", "t", "k", nil).Spec().InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	api := schema.Properties.API.Properties
	if api.Auth.Properties["prefix"] == nil || !strings.Contains(string(api.Auth.Properties["prefix"]), "ShippoToken") {
		t.Fatalf("auth.prefix: %v", api.Auth.Properties)
	}
	if !strings.Contains(api.URL.Description, "YAML") {
		t.Fatalf("url: %q", api.URL.Description)
	}
}

// A key request's tools carry their full spec, pins and what a write acts on
// included, as a connected grant's do: the schema lists each, and planque
// gets them as written. Names alone lost a pin and let a non-text argument
// stand for what a write acts on (the Eval of 13 Nov).
func TestAKeyRequestsToolsCarryTheirFullSpec(t *testing.T) {
	srv, seen := fake(t, true)
	tl := planque.New(srv.URL+"/", "tnt_1", "k_setup", nil)
	var schema struct {
		Properties struct {
			Tools struct {
				Items struct {
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"items"`
			} `json:"tools"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(tl.Spec().InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"tool", "title", "name", "read_only", "setup_reads", "fixed_arguments", "arguments", "resource_argument",
		"amount_argument", "amount_unit", "amount_scale", "unit_lookup", "amount_lookup"} {
		if _, ok := schema.Properties.Tools.Items.Properties[f]; !ok {
			t.Errorf("a tool item has no %s", f)
		}
	}
	api := `{"url":"https://desk.example/openapi.json","base":"https://desk.example/v1","auth":{"in":"header","name":"X-Desk-Key"}}`
	tools := `[{"tool":"replyToTicket","title":"Reply to a ticket","name":"reply_ticket","fixed_arguments":{"workspace":"ws_1"},"resource_argument":"ticket_id"},` +
		`{"tool":"getTicket","title":"Read a ticket","read_only":true,"fixed_arguments":{"workspace":"ws_1"}}]`
	if text, isErr := call(t, tl, `{"action":"request","api":`+api+`,"agent":"support-k7q3x9xz","tools":`+tools+`}`); isErr {
		t.Fatalf("request: %s", text)
	}
	if want := `"tools":` + tools + `}`; len(*seen) != 1 || !strings.HasSuffix((*seen)[0], want) {
		t.Fatalf("sent %v\nwant it to end %s", *seen, want)
	}
}

// A new taf's agent is named from its taf_name, never from the name the
// model gave beside it: "intro-drafts-mail-…" for "Introduction drafts"
// broke the agent-names-its-taf rule.
func TestANewTafsAgentIsNamedFromItsTafName(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, string(b))
		w.Write([]byte(`{"id":"grt_1","status":"pending","server":"https://mcp.vendor.test"}`))
	}))
	defer srv.Close()
	tl := planque.New(srv.URL, "tnt_1", "k_setup", srv.Client())
	for _, req := range []string{
		`{"action":"request","server":"https://mcp.vendor.test","name":"intro-drafts-mail","taf_name":"Introduction drafts","tools":[{"tool":"list_charges","title":"List charges"}]}`,
		`{"action":"request","entry":"connector:composio:gmail","name":"intro-drafts-mail","taf_name":"Introduction drafts"}`,
	} {
		seen = nil
		if _, isErr := call(t, tl, req); isErr || len(seen) == 0 {
			t.Fatalf("%s: %v", req, seen)
		}
		var ask struct{ Agent string }
		_ = json.Unmarshal([]byte(seen[0]), &ask)
		if !regexp.MustCompile(`^introduction-drafts-[a-z2-7]{8}$`).MatchString(ask.Agent) {
			t.Errorf("%s: agent %q", req, ask.Agent)
		}
	}
}

// A taf with no app needs no connection: a request that names no app and no
// tools sends nothing, and its refusal is the draft such a taf takes instead,
// under its agent id. The description says so before any request.
func TestATafWithNoAppIsNeverRequested(t *testing.T) {
	srv, seen := fake(t, true)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	for in, agent := range map[string]string{
		`{"action":"request","name":"review-summaries","taf_name":"Review summaries"}`: `^"review-summaries-[a-z2-7]{8}"$`,
		`{"action":"request","agent":"review-summaries-k7q3x9xz","tools":null}`:        `^"review-summaries-k7q3x9xz"$`,
	} {
		text, isErr := call(t, tl, in)
		id := regexp.MustCompile(`agent_id: ("[^"]*")`).FindStringSubmatch(text)
		if !isErr || !strings.Contains(text, "needs no connection") || !strings.Contains(text, "no_tools: true, cards: []") ||
			id == nil || !regexp.MustCompile(agent).MatchString(id[1]) {
			t.Errorf("%s: %s %v", in, text, isErr)
		}
	}
	// Tools, connect first or a website's sites name an app: refused as a request that lacks its way, as before.
	for _, in := range []string{
		`{"action":"request","name":"review-summaries","taf_name":"Review summaries","tools":[]}`,
		`{"action":"request","agent":"a","tools":[{"tool":"x","title":"Do x"}]}`,
		`{"action":"request","agent":"a","uses":["GMAIL_SEND_EMAIL"]}`,
		`{"action":"request","agent":"a","browser":{"sites":["shop.example"]}}`,
	} {
		if text, isErr := call(t, tl, in); !isErr || !strings.Contains(text, "not two") {
			t.Errorf("%s: %s %v", in, text, isErr)
		}
	}
	if len(*seen) != 0 {
		t.Fatalf("a request with no app reached planque: %v", *seen)
	}
	if d := tl.Spec().Description; !strings.Contains(d, "A taf with no app needs no connection: never request one for it") {
		t.Fatalf("the description doesn't say a taf with no app is never requested: %s", d)
	}
}

// A managed app's profile marks a draft email or reply, as a send, with the
// resource it reaches and outside: true, so Approve counts a draft that can
// reach people outside the company like a send (its disclosure); a draft
// invoice, which reaches no one, says outside: false, since a draft that
// doesn't say is counted as reaching outside.
func TestTheProfileMarksADraftThatReachesPeopleOutside(t *testing.T) {
	spec := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec()
	for _, want := range []string{`"none_until_approved\" (a draft)`, `A send, or a draft email or reply, also carries \"resource\":{\"arg\":<its thread or recipient argument>`, `\"outside\":true}`, "outside the owner's company once sent", `A draft that stays inside, never a message (a draft invoice, a draft page), carries \"resource\"`, `\"outside\":false}`, "a draft that doesn't say is counted as reaching outside"} {
		if !strings.Contains(spec.Description, strings.ReplaceAll(want, `\"`, `"`)) {
			t.Fatalf("the description lacks %q", want)
		}
	}
}

// AgentHolds counts every grant planque lists for the agent, whatever its
// state: an agent with none is one no connection was asked for.
func TestAgentHoldsAnyGrant(t *testing.T) {
	listing := `{"grants":[{"id":"g1","status":"pending"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/accounts/t1/agents/row-counter-szmoih7n/grants" {
			w.Write([]byte(`{"grants":[]}`))
			return
		}
		w.Write([]byte(listing))
	}))
	defer srv.Close()
	tl := planque.New(srv.URL, "t1", "kiff_key_setup", nil)
	if held, err := tl.AgentHolds(context.Background(), "row-counter-szmoih7n"); err != nil || !held {
		t.Fatalf("a pending grant: %v %v", held, err)
	}
	if held, err := tl.AgentHolds(context.Background(), "row-counter"); err != nil || held {
		t.Fatalf("an agent with no grant: %v %v", held, err)
	}
	if _, err := tl.AgentHolds(context.Background(), "../other"); err == nil {
		t.Fatal("an agent id outside the path was asked")
	}
}

// AgentGrantTools reads each of an agent's connections as planque lists it: its id and its app, which an approval names,
// its state, and its tools, with the setup agent's own reads left out.
func TestAgentGrantToolsReadsEachConnection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"grants":[{"id":"g1","vendor":"Google Drive","title":"Google Drive · Demo Shop","account":"","status":"connected","tools":[{"name":"find_file_k3f9","tool":"find_file"},{"name":"about","setup_reads":true}]},` +
			`{"id":"g2","vendor":"Google Sheets","status":"pending","tools":[{"name":"add_row"}],"job_connection":{"grant":"g2","tools":["add_row"]}}]}`))
	}))
	defer srv.Close()
	got, err := planque.New(srv.URL, "t1", "kiff_key_setup", nil).AgentGrantTools(context.Background(), "receipts-x")
	want := []tool.GrantTools{{ID: "g1", Vendor: "Google Drive", Status: "connected", Names: []string{"find_file_k3f9"}, Title: "Google Drive · Demo Shop", Tools: []tool.GrantTool{{Tool: "find_file", Name: "find_file_k3f9"}}},
		{ID: "g2", Vendor: "Google Sheets", Status: "pending", Names: []string{"add_row"}, Title: "Google Sheets", Tools: []tool.GrantTool{{Name: "add_row"}},
			Connection: json.RawMessage(`{"grant":"g2","tools":["add_row"]}`)}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
}
