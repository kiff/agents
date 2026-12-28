package planque_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/tool/planque"
)

// planque is asked with the taf's own key for the draft and nothing else, and each way it can answer keeps its own word.
func TestADraftsAppsAreAskedForWithTheTafsOwnKey(t *testing.T) {
	var got []string
	status, answer, kind := http.StatusOK, "", "application/json"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.EscapedPath()+" "+r.Header.Get("Authorization")+" body="+string(body))
		w.Header().Set("Content-Type", kind)
		if status == http.StatusTemporaryRedirect {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	by := planque.DraftConnector(srv.Client(), srv.URL+"/")
	for _, tc := range []struct {
		name, answer string
		status       int
		outcome      string // "" is an error: nothing is known
		apps         []drafts.Connection
	}{
		{"each app its own end", `{"connections":[{"grant":"grt_1","app":"Mail","status":"connected"},{"grant":"grt_2","app":"Sheets","status":"changed"},{"grant":"grt_3","app":"Files","status":"failed"}]}`, 200, drafts.ConnectAnswered,
			[]drafts.Connection{{Grant: "grt_1", App: "Mail", Status: "connected"}, {Grant: "grt_2", App: "Sheets", Status: "changed"}, {Grant: "grt_3", App: "Files", Status: "failed"}}},
		{"a word nobody knows yet isn't connected", `{"connections":[{"grant":"grt_1","app":"Mail","status":"queued"}]}`, 200, drafts.ConnectAnswered, []drafts.Connection{{Grant: "grt_1", App: "Mail", Status: "failed"}}},
		{"no approval that names an app", `{"error":"no approval of that draft connects anything"}`, 404, drafts.ConnectNone, nil},
		{"an approval that doesn't check", `{"error":"that draft's approval doesn't check: nothing was connected"}`, 403, drafts.ConnectRefused, nil},
		{"a page that isn't there", "404 page not found", 404, "", nil},
		{"somebody else's 403", `{"Message":"Forbidden"}`, 403, "", nil},
		{"KIFF wasn't read", `{"error":"KIFF couldn't say what was approved; ask again"}`, 502, "", nil},
		{"the key isn't taken", `{"error":"KIFF did not accept the key"}`, 401, "", nil},
		{"an answer with no list", `{}`, 200, "", nil},
		{"an answer cut short", `{"connections":[{"grant":"grt_1"`, 200, "", nil},
		{"a redirect", ``, 307, "", nil},
	} {
		status, answer, got = tc.status, tc.answer, nil
		out, err := by.ConnectDraft(context.Background(), "t1", "drf/1", "kiff_k_taf")
		if (err != nil) != (tc.outcome == "") || out.Outcome != tc.outcome || !slices.Equal(out.Apps, tc.apps) {
			t.Errorf("%s: %+v, %v", tc.name, out, err)
		}
		if err != nil && strings.Contains(err.Error(), "kiff_k_taf") {
			t.Errorf("%s: the key is in the error: %v", tc.name, err)
		}
		if len(got) != 1 || got[0] != "POST /v1/accounts/t1/drafts/drf%2F1/connect Bearer kiff_k_taf body={}" {
			t.Errorf("%s: asked %v", tc.name, got)
		}
	}
}

// planque slower than the call waits is no answer, and the key is in no word of it.
func TestAPlanqueThatDoesntAnswerIsUnread(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(stop)
	hc := srv.Client()
	hc.Timeout = 50 * time.Millisecond
	out, err := planque.DraftConnector(hc, srv.URL).ConnectDraft(context.Background(), "t1", "drf_1", "kiff_k_taf")
	if err == nil || out.Outcome != "" || strings.Contains(err.Error(), "kiff_k_taf") {
		t.Fatalf("%+v, %v", out, err)
	}
	// A way out that names what it was sent.
	hc.Transport = sayingTheKey{}
	out, err = planque.DraftConnector(hc, srv.URL).ConnectDraft(context.Background(), "t1", "drf_1", "kiff_k_taf")
	if err == nil || out.Outcome != "" || strings.Contains(err.Error(), "kiff_k_taf") || !strings.Contains(err.Error(), "[key]") {
		t.Fatalf("%+v, %v", out, err)
	}
}

type sayingTheKey struct{}

func (sayingTheKey) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, errors.New("not sent: " + r.Header.Get("Authorization"))
}

// Only a claim has a draft's apps connected. A tool, or a step of a run, that took the connector, or that named planque's
// address for it, would let the taf's own model ask for its apps.
func TestOnlyAClaimConnectsADraftsApps(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		uses := func(name string) {
			if !slices.Contains(got[name], rel) {
				got[name] = append(got[name], rel)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if n.Sel.Name == "ConnectDraft" || n.Sel.Name == "DraftConnector" {
					uses(n.Sel.Name)
				}
			case *ast.BasicLit:
				if n.Kind == token.STRING && strings.Contains(n.Value, "/connect\"") {
					uses("the address")
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"DraftConnector": "cmd/lambda/main.go",
		"ConnectDraft":   "drafts/connect.go",
		"the address":    "tool/planque/connect.go",
	} {
		if !slices.Equal(got[name], []string{want}) {
			t.Errorf("%s is used in %v, not in %s alone", name, got[name], want)
		}
	}
}
