package planque_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/planque"
	"github.com/kiff/agents/tool/show"
)

// A website taf is asked for on planque's browser entry with the sites the
// owner named and planque's browse tools: the tool sends exactly that, and
// refuses a browser without sites or tools, or sites on another entry.
func TestAWebsiteTafAsksPlanquesBrowserForTheNamedSites(t *testing.T) {
	var got map[string]any
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"grant":{"id":"grt_web","status":"pending"}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)

	text, isErr := call(t, tl, `{"action":"request","entry":"browser@1","agent":"orders-a1","taf_name":"Shop orders",`+
		`"browser":{"sites":["shop.example"]},"tools":[{"tool":"browse_open","title":"Open a page"},{"tool":"browse_read","title":"Read a page"}]}`)
	if isErr || !strings.Contains(text, "grt_web") || path != "POST /v1/accounts/tnt_1/catalog/browser@1/grants" {
		t.Fatalf("request: %s (%s)", text, path)
	}
	b, _ := got["browser"].(map[string]any)
	tools, _ := got["tools"].([]any)
	if got["agent"] != "orders-a1" || got["agent_name"] != "Shop orders" || b == nil || len(b["sites"].([]any)) != 1 || b["sites"].([]any)[0] != "shop.example" || len(tools) != 2 {
		t.Fatalf("sent: %v", got)
	}

	path = ""
	for name, in := range map[string]string{
		"no sites":                 `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","browser":{"sites":[]},"tools":[{"tool":"browse_open","title":"Open"}]}`,
		"no tools":                 `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","browser":{"sites":["shop.example"]},"tools":[]}`,
		"no browser":               `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","tools":[{"tool":"browse_open","title":"Open"}]}`,
		"a browser on another app": `{"action":"request","entry":"connector:composio:gmail","agent":"a1","taf_name":"T","browser":{"sites":["shop.example"]}}`,
	} {
		if text, isErr := call(t, tl, in); !isErr {
			t.Errorf("%s: %s", name, text)
		}
	}
	if path != "" {
		t.Fatalf("a refused request reached planque: %s", path)
	}
}

// The hand-over tools are named for the owner's own Chrome only, and only for
// a step that is the person's: the request's description and the error for a
// website taf without tools both say so, so Coach never offers them as a way
// for the taf to do that step itself.
func TestTheHandOverToolsAreNamedForThePersonsOwnStep(t *testing.T) {
	d := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().Description
	for _, w := range []string{
		"in the owner's own Chrome, browse_hand and browse_hand_result too",
		"only when a step is the person's to do in the page (a card number, a check, a click the taf mustn't make)",
		"never doing that step itself",
	} {
		if !strings.Contains(d, w) {
			t.Errorf("description lacks %q", w)
		}
	}

	tl := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil)
	text, isErr := call(t, tl, `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","browser":{"sites":["shop.example"]},"tools":[]}`)
	if !isErr || !strings.Contains(text, "browse_hand and browse_hand_result to hand the person a step that is theirs (the owner's Chrome only)") {
		t.Fatalf("no-tools error: %s", text)
	}
}

// A website taf in the owner's own Chrome is asked for by naming the driver,
// and the Chrome the owner chose when several are paired: the tool sends both
// to planque as Coach gave them, and refuses any other driver or a Chrome named
// without it, so a request that says Chrome never comes out as planque's hosted
// browser when both are offered.
func TestAWebsiteTafInTheOwnersChromeNamesItsDriver(t *testing.T) {
	var got map[string]any
	reached := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"grant":{"id":"grt_chrome","status":"pending"}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)

	text, isErr := call(t, tl, `{"action":"request","entry":"browser@1","agent":"scout-a1","taf_name":"Shopping scout",`+
		`"browser":{"sites":["otto.de"],"driver":"extension"},"tools":[{"tool":"browse_open","title":"Open a page"},{"tool":"browse_read","title":"Read a page"}]}`)
	if isErr || !strings.Contains(text, "grt_chrome") {
		t.Fatalf("request: %s", text)
	}
	if b, _ := got["browser"].(map[string]any); b["driver"] != "extension" {
		t.Fatalf("sent: %v", got)
	}

	// With several Chromes paired, the owner's choice is named, and sent as given.
	text, isErr = call(t, tl, `{"action":"request","entry":"browser@1","agent":"scout-a1","taf_name":"Shopping scout",`+
		`"browser":{"sites":["otto.de"],"driver":"extension","chrome_name":"tafs chrome MacBook"},"tools":[{"tool":"browse_open","title":"Open a page"}]}`)
	if b, _ := got["browser"].(map[string]any); isErr || b["chrome_name"] != "tafs chrome MacBook" || b["driver"] != "extension" {
		t.Fatalf("named Chrome: %s, sent %v", text, got)
	}

	reached = 0
	for _, browser := range []string{`"chrome_name":"tafs chrome MacBook"`, `"driver":"extension","chrome_name":""`} {
		in := `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","browser":{"sites":["shop.example"],` + browser + `},"tools":[{"tool":"browse_open","title":"Open"}]}`
		if text, isErr := call(t, tl, in); !isErr {
			t.Errorf("%s: %s", browser, text)
		}
	}
	for _, driver := range []string{`"hosted"`, `"chrome"`, `""`, `1`} {
		in := `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","browser":{"sites":["shop.example"],"driver":` + driver + `},"tools":[{"tool":"browse_open","title":"Open"}]}`
		if text, isErr := call(t, tl, in); !isErr {
			t.Errorf("driver %s: %s", driver, text)
		}
	}
	if reached != 0 {
		t.Fatalf("a refused driver reached planque %d times", reached)
	}

	// The description and the schema name it, so Coach knows it can ask for the owner's Chrome.
	spec := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec()
	if !strings.Contains(spec.Description, `driver \"extension\" for the owner's own Chrome`) && !strings.Contains(spec.Description, `driver "extension" for the owner's own Chrome`) {
		t.Errorf("description doesn't name the driver: %s", spec.Description)
	}
	if !strings.Contains(string(spec.InputSchema), `"driver":{"type":"string","enum":["extension"]}`) || !strings.Contains(string(spec.InputSchema), `"chrome_name":{"type":"string","maxLength":64}`) {
		t.Errorf("schema doesn't name the driver and the Chrome")
	}
}

// The answer says where planque made a website taf run, from planque's grant,
// never from what was asked: a request that meant the owner's Chrome but came
// back hosted says hosted, so Coach tells the owner the way the grant has.
func TestAWebsiteTafsAnswerSaysTheWayPlanqueMadeIt(t *testing.T) {
	answer := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	ask := func(browser string) map[string]any {
		t.Helper()
		text, isErr := call(t, tl, `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","browser":`+browser+`,"tools":[{"tool":"browse_open","title":"Open a page"}]}`)
		if isErr {
			t.Fatalf("request: %s", text)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(text), &got); err != nil {
			t.Fatalf("answer %s: %v", text, err)
		}
		return got
	}
	answer = `{"grant":{"id":"grt_1","status":"pending","request":{"browser":{"sites":["otto.de"],"driver":"extension","chrome_name":"tafs chrome MacBook"}}}}`
	if got := ask(`{"sites":["otto.de"],"driver":"extension","chrome_name":"tafs chrome MacBook"}`); got["way"] != "chrome" || got["chrome_name"] != "tafs chrome MacBook" {
		t.Fatalf("the owner's Chrome: %v", got)
	}
	// Asked for the Chrome, made hosted (both offered, no driver honoured): the answer says hosted, with no Chrome.
	answer = `{"grant":{"id":"grt_2","status":"pending","request":{"browser":{"sites":["otto.de"]}}}}`
	if got := ask(`{"sites":["otto.de"],"driver":"extension"}`); got["way"] != "hosted" || got["chrome_name"] != nil {
		t.Fatalf("made hosted: %v", got)
	}
	// An app's grant has no way.
	answer = `{"grant":{"id":"grt_3","status":"pending","request":{}}}`
	if got := ask(`{"sites":["otto.de"]}`); got["way"] != nil {
		t.Fatalf("no browser in the answer: %v", got)
	}
}

// A Chrome name that isn't one the owner paired, or none when several are
// paired, is planque's to refuse: the tool passes planque's refusal to Coach
// as it came, with nothing made, so Coach asks the owner which Chrome from the
// paired list instead of guessing one.
func TestAChromeNameNotOnThePairedListIsRefusedByPlanque(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Browser struct {
				ChromeName string `json:"chrome_name"`
			} `json:"browser"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "application/json")
		if got.Browser.ChromeName != "tafs chrome MacBook" {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"no paired Chrome is named \"` + got.Browser.ChromeName + `\": name one of the paired Chromes in browser.chrome_name"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"grant":{"id":"grt_ok","status":"pending","request":{"browser":{"sites":["otto.de"],"driver":"extension","chrome_name":"tafs chrome MacBook"}}}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	ask := func(name string) (string, bool) {
		return call(t, tl, `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","browser":{"sites":["otto.de"],"driver":"extension","chrome_name":"`+name+`"},"tools":[{"tool":"browse_open","title":"Open a page"}]}`)
	}
	if text, isErr := ask("Work PC"); !isErr || !strings.Contains(text, "planque answered 400") || !strings.Contains(text, "name one of the paired Chromes") || strings.Contains(text, "grt_") {
		t.Fatalf("a Chrome not paired: %s", text)
	}
	if text, isErr := ask("tafs chrome MacBook"); isErr || !strings.Contains(text, `"way":"chrome"`) {
		t.Fatalf("the paired Chrome: %s", text)
	}
}

// Under the Card limits, a Chrome job names only the sites it writes on, with
// their kinds in acts, or none when it only reads; it never sends a scope.
// Each refusal is the tool's own, so none reaches planque.
func TestAChromeJobUnderTheCardLimitsNamesItsWriteSitesAndNeverAScope(t *testing.T) {
	var got map[string]any
	reached := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		body, _ := io.ReadAll(r.Body)
		got = nil
		_ = json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"grant":{"id":"grt_named","status":"pending"}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	ask := func(browser string) (string, bool) {
		return call(t, tl, `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","browser":`+browser+`,"tools":[{"tool":"browse_open","title":"Open a page"}]}`)
	}

	// The named sites and their kinds go to planque as Coach wrote them.
	if text, isErr := ask(`{"sites":["shop.example","mail.example"],"acts":{"shop.example":["sign_in","submit"],"mail.example":[]},"driver":"extension"}`); isErr || !strings.Contains(text, "grt_named") {
		t.Fatalf("named sites: %s", text)
	}
	b, _ := got["browser"].(map[string]any)
	acts, _ := b["acts"].(map[string]any)
	if len(acts) != 2 || len(acts["shop.example"].([]any)) != 2 || len(acts["mail.example"].([]any)) != 0 {
		t.Fatalf("sent: %v", got)
	}
	// A job that only reads names none, in the owner's Chrome: planque decides.
	if text, isErr := ask(`{"sites":[],"driver":"extension"}`); isErr {
		t.Fatalf("a read-only Chrome job: %s", text)
	}

	reached = 0
	for name, browser := range map[string]string{
		"a scope":                    `{"sites":["shop.example"],"scope":"full","driver":"extension"}`,
		"a scope with no sites":      `{"sites":[],"scope":"full","driver":"extension"}`,
		"an empty scope":             `{"sites":["shop.example"],"scope":"","driver":"extension"}`,
		"no sites, hosted":           `{"sites":[]}`,
		"acts, hosted":               `{"sites":["shop.example"],"acts":{"shop.example":["submit"]}}`,
		"a site acts doesn't name":   `{"sites":["shop.example"],"acts":{"other.example":["submit"]},"driver":"extension"}`,
		"a purchase":                 `{"sites":["shop.example"],"acts":{"shop.example":["purchase"]},"driver":"extension"}`,
		"a kind twice":               `{"sites":["shop.example"],"acts":{"shop.example":["submit","submit"]},"driver":"extension"}`,
		"kinds that aren't a list":   `{"sites":["shop.example"],"acts":{"shop.example":"submit"},"driver":"extension"}`,
		"a null list of kinds":       `{"sites":["shop.example"],"acts":{"shop.example":null},"driver":"extension"}`,
		"acts that aren't an object": `{"sites":["shop.example"],"acts":["submit"],"driver":"extension"}`,
	} {
		text, isErr := ask(browser)
		if !isErr {
			t.Errorf("%s: %s", name, text)
		}
		if strings.Contains(name, "scope") && text != planque.NoScope {
			t.Errorf("%s: %s", name, text)
		}
	}
	if reached != 0 {
		t.Fatalf("a refused ask reached planque %d times", reached)
	}

	spec := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec()
	if !strings.Contains(spec.Description, "never a scope") || !strings.Contains(string(spec.InputSchema), `"acts":{"type":"object"`) {
		t.Errorf("the description or the schema doesn't name acts")
	}
}

// How to buy comes with each answer about a connection that pays, a taf's that buys already among them, and with no other: not
// with a browser that only reads, not with a list of everybody's, and not in what everybody reads.
func TestHowToBuyComesWithAConnectionThatPays(t *testing.T) {
	// As planque answers: what was asked stands in the grant's request, inside "grant" on its catalog's entry and flat at a look,
	// and a taf's list names each connection's tools.
	const wasAsked = `[{"tool":"browse_open","name":"browse_open"},{"tool":"browse_pay","name":"browse_pay_ab12"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tools := json.RawMessage(wasAsked)
		if strings.Contains(r.URL.Path, "grt_reads") || strings.Contains(r.URL.Path, "/agents/reads/") {
			tools = json.RawMessage(`[{"tool":"browse_open"}]`)
		}
		if r.Method == http.MethodPost {
			var ask struct{ Tools json.RawMessage }
			_ = json.NewDecoder(r.Body).Decode(&ask)
			tools = ask.Tools
		}
		switch grant := fmt.Sprintf(`{"id":"grt_web","status":"pending","request":{"tools":%s}}`, tools); {
		case strings.Contains(r.URL.Path, "/catalog/"):
			fmt.Fprintf(w, `{"grant":%s}`, grant)
		case strings.HasSuffix(r.URL.Path, "/grants") || strings.HasSuffix(r.URL.Path, "/asked-grants"):
			fmt.Fprintf(w, `{"grants":[{"id":"grt_web","tools":%s}]}`, tools)
		default:
			fmt.Fprint(w, grant)
		}
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	const (
		looks = `{"tool":"browse_open","title":"Open a page"},{"tool":"browse_checkout","title":"Read the checkout"}`
		pays  = looks + `,{"tool":"browse_pay","title":"Pay"}`
	)
	ask := func(tools string) string {
		return `{"action":"request","entry":"browser@1","agent":"a1","taf_name":"T","browser":{"sites":["shop.example"],"currency":"EUR"},"tools":[` + tools + `]}`
	}
	for _, c := range []struct {
		who, call string
		told      bool
	}{
		{"a connection that pays", ask(pays), true},
		{"one that only looks", ask(looks), false},
		{"one given its pay later", `{"action":"tools","grant":"grt_web","tools":[` + pays + `]}`, true},
		{"one given looks later", `{"action":"tools","grant":"grt_web","tools":[` + looks + `]}`, false},
		{"a look at one that pays, in any chat", `{"action":"status","grant":"grt_web"}`, true},
		{"a look at one that only looks", `{"action":"status","grant":"grt_reads"}`, false},
		{"the connections of a taf that buys", `{"action":"grants","agent":"buys"}`, true},
		{"those of a taf that doesn't", `{"action":"grants","agent":"reads"}`, false},
		{"everybody's connections, one that pays among them", `{"action":"grants"}`, false},
	} {
		text, isErr := call(t, tl, c.call)
		var g struct{ Buying string }
		if err := json.Unmarshal([]byte(text), &g); isErr || err != nil {
			t.Fatalf("%s: %s", c.who, text)
		}
		if told := g.Buying == show.Buying; told != c.told || !told && g.Buying != "" {
			t.Errorf("%s: told %v, want %v: %.200s", c.who, told, c.told, g.Buying)
		}
	}
	if spec := tl.Spec(); strings.Contains(spec.Description+string(spec.InputSchema), show.Buying[:60]) {
		t.Error("everybody reads how to buy")
	}
}
