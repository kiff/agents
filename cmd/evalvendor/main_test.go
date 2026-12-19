package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The test binary runs main itself when asked (the no-leak tests read all it
// writes, stderr and a panic included): with EVALVENDOR_TEST_KEYS, the four
// keys a test made in place of planque's, and EVALVENDOR_TEST_PANIC, a client
// that panics with the address it was asked for.
func TestMain(m *testing.M) {
	if os.Getenv("EVALVENDOR_MAIN") == "1" {
		if keys := os.Getenv("EVALVENDOR_TEST_KEYS"); keys != "" {
			for i, k := range strings.Split(keys, ",") {
				apps[i].key = k
			}
		}
		if os.Getenv("EVALVENDOR_TEST_PANIC") == "1" {
			client.Transport = panicky{}
		}
		os.Args = append([]string{os.Args[0]}, strings.Fields(os.Getenv("EVALVENDOR_ARGS"))...)
		main()
		return
	}
	os.Exit(m.Run())
}

type panicky struct{}

func (panicky) RoundTrip(r *http.Request) (*http.Response, error) { panic(r.URL.String()) }

// serverKey is planque's: the same vectors as kiff/planque's
// TestServerKeyIsSameServers at 1f16422, the fixed key included.
func TestServerKeyIsPlanques(t *testing.T) {
	const a = "https://fakevendor.example/billing/v1"
	for _, same := range []string{"HTTPS://FakeVendor.Example/billing/v1", a + "/", "https://fakevendor.example:443/billing/v1", " " + a,
		"http://fakevendor.example:80/billing/v1|http://fakevendor.example/billing/v1"} {
		x, y, ok := strings.Cut(same, "|")
		if !ok {
			x, y = same, a
		}
		if serverKey(x) == "" || serverKey(x) != serverKey(y) {
			t.Errorf("%s: a different key from %s", x, y)
		}
	}
	for _, other := range []string{"https://fakevendor.example/Billing/v1", "https://fakevendor.example:8443/billing/v1", "http://fakevendor.example/billing/v1",
		"https://fakevendor.example/billing/v1?x=1", "https://fakevendor.example.evil/billing/v1", "https://fakevendor.example/billing"} {
		if serverKey(other) == serverKey(a) {
			t.Errorf("%s: the same key", other)
		}
	}
	for _, none := range []string{"", "fakevendor.example/billing/v1", "https://user@fakevendor.example/billing/v1", "::"} {
		if k := serverKey(none); k != "" {
			t.Errorf("%q: key %s", none, k)
		}
	}
	if k := serverKey(a); k != "13552d6e2549e0eeb776e9ae6dbd97661e952be2a347c850e85fb0e12e32799b" {
		t.Errorf("serverKey(%s) = %s", a, k)
	}
}

// The root is cmd/e2e's: the MCP server's address without /mcp.
func TestVendorRootIsE2Es(t *testing.T) {
	for in, want := range map[string]string{
		"https://v.example/mcp": "https://v.example", "https://v.example/mcp/": "https://v.example",
		"https://v.example": "https://v.example", " https://v.example/x/mcp ": "https://v.example/x", "": "",
	} {
		if got := vendorRoot(in); got != want {
			t.Errorf("vendorRoot(%q) = %q, want %q", in, got, want)
		}
	}
}

// The keys are planque#731's four and planque#741's payments key, in this order.
func TestTheKeysArePlanques(t *testing.T) {
	want := []app{
		{"sheets", "b0f2698ddce0fdd8e6e4fbcff094e6ac014ba1f41dde1d7decb6a1575a6f9226"},
		{"desk", "bbe53a4ac097da6b46f615bf49e654ce0222c3d0d2126e3b2c367d2c7b56f99c"},
		{"mail", "97cd8fb922d8fc01e6a6cd600728637ec68fce7243d000e5ae73abc61d3a4dba"},
		{"billing", "f457cee12f442e5ef4fdb7f6ba75c962df07b5c188df6b3700ab589c1fa0f3a5"},
		{"payments", "52ee596a8e348eeb4833e55c3bfcdd5b1d9c81a5648437252f2e6bb28f8e8b0a"},
	}
	if len(apps) != len(want) {
		t.Fatalf("%d apps", len(apps))
	}
	for i := range want {
		if apps[i] != want[i] {
			t.Errorf("app %d is %v, want %v", i, apps[i], want[i])
		}
	}
}

// vendor is a fake vendor whose four descriptions name base/<app>/v1, or
// what describe says for an app.
func vendor(t *testing.T, describe func(app string, w http.ResponseWriter, r *http.Request) bool) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/openapi.json")
		if !ok || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if describe != nil && describe(app, w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"openapi": "3.0.3", "servers": [{"url": "` + srv.URL + "/" + app + `/v1"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// keysOf are the five apps' keys on base, and planque's file holding them:
// the payments server's is base/mcp's, the MCP server's own address.
func keysOf(base string) ([]app, string) {
	var as []app
	var file strings.Builder
	for _, a := range apps {
		k := serverKey(base + "/" + a.name + "/v1")
		if a.name == payments {
			k = serverKey(base + "/mcp")
		}
		as = append(as, app{a.name, k})
		file.WriteString("\teval" + a.name + "Key = \"" + k + "\"\n")
	}
	return as, file.String()
}

func lines(out string) map[string]string {
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		name, verdict, _ := strings.Cut(l, ": ")
		got[name] = verdict
	}
	return got
}

// An app is equal only when live planque has its key and both addresses have
// it; anything else, read or not, is not equal.
func TestEqualOnlyWhenEveryAddressHasTheKey(t *testing.T) {
	srv := vendor(t, nil)
	keys, live := keysOf(srv.URL)
	other := vendor(t, func(app string, w http.ResponseWriter, r *http.Request) bool {
		if app != "mail" {
			return false
		}
		_, _ = w.Write([]byte(`{"servers": [{"url": "https://elsewhere.example/mail/v1"}]}`))
		return true
	})
	otherKeys, otherLive := keysOf(other.URL)
	broken := vendor(t, func(app string, w http.ResponseWriter, r *http.Request) bool {
		switch app {
		case "desk":
			w.WriteHeader(http.StatusInternalServerError)
		case "sheets":
			// A redirect to the same, right description: followed, it
			// would read as equal.
			if r.URL.RawQuery != "" {
				return false
			}
			w.Header().Set("Location", "/sheets/openapi.json?moved=1")
			w.WriteHeader(http.StatusFound)
		case "billing":
			_, _ = w.Write([]byte(`{"servers": []}`))
		default:
			return false
		}
		return true
	})
	brokenKeys, brokenLive := keysOf(broken.URL)
	all := func(v string) map[string]string {
		return map[string]string{"sheets": v, "desk": v, "mail": v, "billing": v, "payments": v}
	}
	but := func(v, app, w string) map[string]string {
		m := all(v)
		m[app] = w
		return m
	}
	for _, c := range []struct {
		name, vendor, live string
		keys               []app
		want               map[string]string
	}{
		{"every address has its key", srv.URL + "/mcp", live, keys, all("equal")},
		// The REST apps are found under the root; the payments server is
		// the address Coach is given, and this one has no row.
		{"no /mcp, the same root", srv.URL, live, keys, but("equal", "payments", "not equal")},
		{"the payments server with a trailing slash", srv.URL + "/mcp/", live, keys, all("equal")},
		{"another host for the same server", strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/mcp", live, keys, all("not equal")},
		{"another scheme", strings.Replace(srv.URL, "http://", "https://", 1) + "/mcp", live, keys, all("not equal")},
		{"a path under the root", srv.URL + "/x/mcp", live, keys, all("not equal")},
		{"a user in the address", strings.Replace(srv.URL, "http://", "http://u@", 1) + "/mcp", live, keys, all("not equal")},
		{"no vendor", "", live, keys, all("not equal")},
		{"an address that can't be read", "http://[::1", live, keys, all("not equal")},
		{"live planque without the keys", srv.URL + "/mcp", "", keys, all("not equal")},
		{"live planque without billing's", srv.URL + "/mcp", strings.Replace(live, keys[3].key, "0", 1), keys,
			but("equal", "billing", "not equal")},
		// Live planque before planque#741: Eval C's setup, 9 Dec.
		{"live planque without the payments server's", srv.URL + "/mcp", strings.Replace(live, keys[4].key, "0", 1), keys,
			but("equal", "payments", "not equal")},
		{"mail's description names another server", other.URL + "/mcp", otherLive, otherKeys,
			but("equal", "mail", "not equal")},
		{"a 500, a redirect, no server", broken.URL + "/mcp", brokenLive, brokenKeys,
			map[string]string{"sheets": "not equal", "desk": "not equal", "mail": "equal", "billing": "not equal", "payments": "equal"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			code := run(c.vendor, c.live, c.keys, client, &out)
			got := lines(out.String())
			for app, want := range c.want {
				if got[app] != want {
					t.Errorf("%s: %q, want %q", app, got[app], want)
				}
			}
			wantCode := 0
			for _, v := range c.want {
				if v != "equal" {
					wantCode = 1
				}
			}
			if code != wantCode {
				t.Errorf("exit %d, want %d", code, wantCode)
			}
		})
	}
}

var oneLinePerApp = regexp.MustCompile(`\A(sheets: (equal|not equal)\ndesk: (equal|not equal)\nmail: (equal|not equal)\nbilling: (equal|not equal)\npayments: (equal|not equal)\n|evalvendor: stopped\n)\z`)

// Whatever happens, the command writes the five lines and nothing else, on
// stdout and stderr together: never the vendor's address, its host, its port
// or a key it made, not on a mismatch, an error or a panic.
func TestItPrintsOneLinePerAppAndNothingElse(t *testing.T) {
	srv := vendor(t, nil)
	broken := vendor(t, func(app string, w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusInternalServerError)
		return true
	})
	moved := vendor(t, func(app string, w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Location", "https://elsewhere.example/"+app)
		w.WriteHeader(http.StatusFound)
		return true
	})
	// A connection dropped mid-answer: Go's error names the address.
	dropped := vendor(t, func(app string, w http.ResponseWriter, r *http.Request) bool {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
		return true
	})
	dir := t.TempDir()
	// Each case's keys are made from its own vendor's address, so its
	// description is read, and its errors are met.
	for _, c := range []struct {
		name, vendor, keysFrom string
		noPlanque, panics      bool
		code                   int
	}{
		{"equal", srv.URL + "/mcp", srv.URL, false, false, 0},
		{"not equal", strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/mcp", srv.URL, false, false, 1},
		{"a 500", broken.URL + "/mcp", broken.URL, false, false, 1},
		{"a redirect", moved.URL + "/mcp", moved.URL, false, false, 1},
		{"a dropped connection", dropped.URL + "/mcp", dropped.URL, false, false, 1},
		{"an address that can't be read", "http://[::1%zz/mcp", "http://[::1%zz", false, false, 1},
		{"nothing listening", "http://127.0.0.1:1/mcp", "http://127.0.0.1:1", false, false, 1},
		{"no planque file", srv.URL + "/mcp", srv.URL, true, false, 1},
		{"a panic with the address in it", srv.URL + "/mcp", srv.URL, false, true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			keys, live := keysOf(c.keysFrom)
			var made []string
			for _, k := range keys {
				made = append(made, k.key)
			}
			livePath := filepath.Join(dir, "eval_apps.go")
			if c.noPlanque {
				livePath = filepath.Join(dir, "none.go")
			} else if err := os.WriteFile(livePath, []byte(live), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), "EVALVENDOR_MAIN=1", "E2E_VENDOR="+c.vendor, "EVALVENDOR_ARGS=-planque "+livePath,
				"EVALVENDOR_TEST_KEYS="+strings.Join(made, ","))
			if c.panics {
				cmd.Env = append(cmd.Env, "EVALVENDOR_TEST_PANIC=1")
			}
			out, err := cmd.CombinedOutput()
			code := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != c.code {
				t.Errorf("exit %d, want %d", code, c.code)
			}
			if !oneLinePerApp.Match(out) {
				t.Errorf("it wrote more than one line per app: %d bytes", len(out))
			}
			if c.panics && string(out) != "evalvendor: stopped\n" {
				t.Errorf("a panic didn't stop with the fixed words")
			}
			for _, secret := range append([]string{c.vendor, vendorRoot(c.vendor), "127.0.0.1", "localhost", "elsewhere", "::1"}, made...) {
				if secret != "" && bytes.Contains(out, []byte(secret)) {
					t.Errorf("it wrote something derived from the vendor's address")
				}
			}
		})
	}
}

// The Eval runs the check in its preflight, before its first step that calls
// a model, whenever the connect or the setup suite runs (the setup's refund
// case connects the payments server): a "not equal" refuses the run,
// and every later step that spends checks that refusal. E2E_VENDOR is in the
// preflight's env alone, never the job's, and nothing there echoes it or puts
// it on a command line.
func TestTheEvalChecksTheVendorBeforeItSpends(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	head, body, ok := strings.Cut(string(b), "\n    steps:\n")
	if !ok {
		t.Fatal("no steps")
	}
	if strings.Contains(head, "E2E_VENDOR") {
		t.Error("E2E_VENDOR is in the job's env, not the preflight's alone")
	}
	var names, steps []string
	for _, part := range strings.Split(body, "\n      - ")[1:] {
		name, _, _ := strings.Cut(part, "\n")
		names, steps = append(names, strings.TrimPrefix(name, "name: ")), append(steps, part)
	}
	pre := slices.Index(names, "Can this run open the gate?")
	if pre < 0 {
		t.Fatal("no preflight")
	}
	p := steps[pre]
	_, run, _ := strings.Cut(p, "\n        run: |\n")
	if !strings.Contains(p, "\n          E2E_VENDOR: ${{ (inputs.stack == 'test' && secrets.TEST_E2E_VENDOR || (inputs.stack != 'test' && secrets.E2E_VENDOR || '')) }}\n") {
		t.Error("the preflight doesn't take E2E_VENDOR from its env")
	}
	// The check, for the connect suite, refuses the run and stops on "not
	// equal", before the partial run's own checks (which exit early).
	check := strings.Index(run, "go run ./cmd/evalvendor -planque planque-eval-apps.go")
	partial := strings.Index(run, `[ "$PARTIAL" = true ] || exit 0`)
	if check < 0 || partial < 0 || check > partial {
		t.Fatal("the preflight doesn't run cmd/evalvendor before a partial run's early exit")
	}
	if !strings.Contains(run[:check], "*,all,* | *,connect,* | *,setup,*)") {
		t.Error("the check doesn't run for the connect and setup suites and all")
	}
	if !strings.HasSuffix(run[:check], "if ! ") {
		t.Error("the check's result isn't tested")
	}
	stop := run[check:partial]
	refused, exit, fi := strings.Index(stop, `echo "refused=true" >> "$GITHUB_OUTPUT"`), strings.Index(stop, "exit 1"), strings.Index(stop, "fi\n")
	if refused < 0 || exit < 0 || fi < 0 || refused > fi || exit > fi {
		t.Error("a \"not equal\" doesn't refuse the run and stop it")
	}
	// Live planque's file, at the deploy the preflight just read.
	if !strings.Contains(run, `contents/internal/planque/eval_apps.go?ref=$live`) || !strings.Contains(run, "deployed-now.txt") {
		t.Error("the keys aren't read at live planque's commit")
	}
	for _, leak := range []string{"set -x", "$E2E_VENDOR", "${E2E_VENDOR", "xtrace", "printenv", "env |"} {
		if strings.Contains(run, leak) {
			t.Errorf("the preflight's script holds %q", leak)
		}
	}
	// Every step after it that spends (a model's turns, a suite) runs only if
	// the preflight held: its outcome, never its refused output, which a
	// preflight that was skipped (a tafs_ref that isn't a commit stops the
	// step before it) or that failed before writing it leaves empty.
	for i, s := range steps[pre+1:] {
		if (strings.Contains(s, "go run ./cmd/e2e") || strings.Contains(s, "go run ./cmd/eval ") || strings.Contains(s, "ANTHROPIC_API_KEY")) &&
			!strings.Contains(s, "steps.preflight.outcome == 'success'") {
			t.Errorf("step %q spends whatever the preflight said", names[pre+1+i])
		}
	}
}

// The free keys run (eval-describe.yml, app keys) runs the same check against
// live planque's rows, with E2E_VENDOR in its step's env alone, and fails
// when the check does.
func TestTheFreeKeysRunChecksLivePlanque(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval-describe.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "options: [sheets, desk, mail, billing, keys]") {
		t.Error("keys isn't an app the run takes")
	}
	_, step, ok := strings.Cut(s, "      - name: Each fake app's key against live planque's reviewed rows\n")
	if !ok {
		t.Fatal("no keys step")
	}
	for _, want := range []string{
		"if: ${{ inputs.app == 'keys' }}",
		"\n          E2E_VENDOR: ${{ secrets.E2E_VENDOR }}\n",
		"set -o pipefail\n",
		"infra/eval-deployed.sh > deployed-now.txt",
		`contents/internal/planque/eval_apps.go?ref=$live`,
		"go run ./cmd/evalvendor -planque planque-eval-apps.go",
	} {
		if !strings.Contains(step, want) {
			t.Errorf("the keys step doesn't hold %q", want)
		}
	}
	_, run, _ := strings.Cut(step, "\n        run: |\n")
	for _, leak := range []string{"set -x", "$E2E_VENDOR", "${E2E_VENDOR", "xtrace", "printenv", "env |"} {
		if strings.Contains(run, leak) {
			t.Errorf("the keys step's script holds %q", leak)
		}
	}
	if !strings.Contains(s, "if: ${{ inputs.app != 'keys' }}") {
		t.Error("describe runs for keys too")
	}
}

// The copies' keys are planque's (eval_apps.go evalPayments2Key,
// evalPayments3Key, evalDesk2Key).
func TestTheCopiesKeysArePlanques(t *testing.T) {
	want := []copyApp{
		{app{"payments", "e7cdd4b52eb4cc071162b96ed321812aace91a111c775b96e3dab418a429170d"}, "2"},
		{app{"payments", "48d5850f8504db6b1da2875dc9235ddad7aa3ca5cd8c29a869aed704d9fa48a9"}, "3"},
		{app{"desk", "c618d5b91272315665e1081b0d47744ba4e432f8ee083e519cbeafd48fd69b9a"}, "2"},
	}
	if !slices.Equal(copies, want) {
		t.Fatalf("copies %v, want %v", copies, want)
	}
}

// A copy is equal only when live planque has its key and its own addresses
// have it: its MCP address for payments, its API and its description's
// server for the desk. A copy live planque doesn't review is not equal, and
// the line never names an address.
func TestACopyIsEqualOnlyWhereLivePlanqueReviewsIt(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/i/2/desk/openapi.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"servers": [{"url": "` + srv.URL + `/i/2/desk/v1"}]}`))
	}))
	defer srv.Close()
	cs := []copyApp{
		{app{payments, serverKey(srv.URL + "/i/2/mcp")}, "2"},
		{app{payments, serverKey(srv.URL + "/i/3/mcp")}, "3"},
		{app{"desk", serverKey(srv.URL + "/i/2/desk/v1")}, "2"},
	}
	live := `"` + cs[0].key + `" "` + cs[2].key + `"`
	var out strings.Builder
	runCopies(srv.URL+"/mcp", live, cs, srv.Client(), &out)
	got := lines(out.String())
	if got["payments copy 2"] != "equal" || got["payments copy 3"] != "not equal" || got["desk copy 2"] != "equal" || len(got) != 3 {
		t.Fatalf("lines: %v", got)
	}
	if strings.Contains(out.String(), srv.URL) || strings.Contains(out.String(), cs[0].key) {
		t.Fatal("a line names an address or a key")
	}
	out.Reset()
	runCopies("https://another.example/mcp", live, cs, srv.Client(), &out)
	if got := lines(out.String()); got["payments copy 2"] != "not equal" || got["desk copy 2"] != "not equal" {
		t.Fatalf("another vendor's copies: %v", got)
	}
}

// The test stack's keys are planque's (eval_apps.go at 0eeaf36,
// evalTestSheetsKey … evalTestDesk2Key): one per app and copy, each a SHA-256
// key, none of them production's.
func TestTheTestKeysArePlanques(t *testing.T) {
	hexKey := regexp.MustCompile(`^[0-9a-f]{64}$`)
	prod := map[string]bool{}
	for _, a := range apps {
		prod[a.key] = true
		if !hexKey.MatchString(testKeys[a.name]) {
			t.Errorf("%s: test key %q", a.name, testKeys[a.name])
		}
	}
	for _, cp := range copies {
		prod[cp.key] = true
		if !hexKey.MatchString(testCopyKeys[cp.name+" "+cp.n]) {
			t.Errorf("%s copy %s: test key %q", cp.name, cp.n, testCopyKeys[cp.name+" "+cp.n])
		}
	}
	if len(testKeys) != len(apps) || len(testCopyKeys) != len(copies) {
		t.Fatalf("%d test keys for %d apps, %d for %d copies", len(testKeys), len(apps), len(testCopyKeys), len(copies))
	}
	seen := map[string]bool{}
	for _, m := range []map[string]string{testKeys, testCopyKeys} {
		for name, k := range m {
			if prod[k] || seen[k] {
				t.Errorf("%s: its test key is production's or another's", name)
			}
			seen[k] = true
		}
	}
}

// A vendor whose addresses have only the test keys is equal when live planque
// carries those keys, and not equal when it carries production's alone.
func TestATestVendorIsEqualOnlyWhereLivePlanqueHasItsKeys(t *testing.T) {
	srv := vendor(t, nil)
	keys, live := keysOf(srv.URL)
	was := testKeys
	t.Cleanup(func() { testKeys = was })
	testKeys = map[string]string{}
	for _, a := range keys {
		testKeys[a.name] = a.key
	}
	// Production's keys stay the apps' own: none of them is this vendor's.
	// Live planque with production's keys alone: the vendor serves a test key,
	// planque carries another key for the same app, so the two never meet.
	var prodOnly strings.Builder
	for _, a := range apps {
		prodOnly.WriteString("\t\"" + a.key + "\"\n")
	}
	for name, liveFile := range map[string]string{"with the test keys": live, "production's keys alone": prodOnly.String()} {
		var out bytes.Buffer
		code := run(srv.URL+"/mcp", liveFile, apps, client, &out)
		got := lines(out.String())
		want, wantCode := "equal", 0
		if liveFile != live {
			want, wantCode = "not equal", 1
		}
		for _, a := range apps {
			if got[a.name] != want {
				t.Errorf("%s, %s: %q, want %q", name, a.name, got[a.name], want)
			}
		}
		if code != wantCode {
			t.Errorf("%s: exit %d, want %d", name, code, wantCode)
		}
	}
}
