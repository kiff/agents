package planque_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/planque"
)

// A setup read KIFF refuses as closed on the reader Card is opened only by
// the owner's approval in the chat: its words say to ask for it again with
// reads_again and show the approval, and never send the owner elsewhere.
// Any other refusal is passed on as it came.
func TestAClosedSetupReadSaysToAskAgainHere(t *testing.T) {
	g := &gateway{res: tool.Result{Text: "Refused by KIFF (blocked: mandate_category_closed). Tell the owner it's closed on their Card until they open it.", IsError: true}}
	tl := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).ReadThrough(g)
	text, isErr := call(t, tl, `{"action":"read","grant":"grt_1","tool":"stripe_api_details_x1"}`)
	if !isErr || !strings.HasSuffix(text, "\n"+planque.ClosedRead) || !strings.Contains(planque.ClosedRead, "reads_again") ||
		!strings.Contains(planque.ClosedRead, "Never send the owner to a Card screen") {
		t.Fatalf("a closed read: %q (error %v)", text, isErr)
	}
	for _, res := range []tool.Result{
		{Text: "Refused by KIFF (blocked: no_mandate).", IsError: true},
		{Text: "mandate_category_closed appears in the vendor's own fields", IsError: false},
	} {
		g.res = res
		if text, _ := call(t, tl, `{"action":"read","grant":"grt_1","tool":"stripe_api_details_x1"}`); text != res.Text {
			t.Fatalf("%q came back as %q", res.Text, text)
		}
	}
}

// reads_again asks planque for Setup's reads again on a connected grant, and
// nothing more: the reads alone and the chat, never an agent, a tool or an
// entry. The answer is the grant, that it waits for the owner, and the reads.
func TestReadsAgainAsksForTheReadsAlone(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/guide") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		w.Write([]byte(`{"id":"grt_1","status":"reads_pending","setup_reads":["stripe_api_details_x1"],"digest":"d1","request":{"v":"planque.grant.v1"}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	ctx := run.WithRef(context.Background(), run.Ref{Session: "ses_1"})
	r, err := tl.Call(ctx, json.RawMessage(`{"action":"reads_again","grant":"grt_1","setup_reads":["stripe_api_details_x1"],"agent":"someone_else","tools":[{"tool":"x"}]}`))
	if err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if len(seen) != 1 || seen[0] != `POST /v1/accounts/tnt_1/grants/grt_1/setup-reads Bearer k_setup {"session":"ses_1","setup_reads":["stripe_api_details_x1"]}` {
		t.Fatalf("sent %q", seen)
	}
	if r.Text != `{"id":"grt_1","status":"reads_pending","setup_reads":["stripe_api_details_x1"]}` {
		t.Fatalf("answered %s", r.Text)
	}
	if tl.Reads(json.RawMessage(`{"action":"reads_again"}`)) {
		t.Fatal("reads_again counted as a read: it asks the owner for something")
	}
	for _, in := range []string{
		`{"action":"reads_again","grant":"grt_1"}`,
		`{"action":"reads_again","grant":"grt_1","setup_reads":[]}`,
		`{"action":"reads_again","grant":"grt_1","setup_reads":["a","a"]}`,
		`{"action":"reads_again","setup_reads":["a"]}`,
		`{"action":"reads_again","grant":"../x","setup_reads":["a"]}`,
	} {
		if _, isErr := call(t, tl, in); !isErr {
			t.Fatalf("%s was sent", in)
		}
	}
	if len(seen) != 1 {
		t.Fatalf("a refused reads_again reached planque: %q", seen)
	}
}

// The tool tells Coach where the owner opens a closed read, the approval in
// the chat, and never promises what that approval offers: an app that doesn't
// mark the read read-only, or an app without the pick yet, offers no "it only
// reads", and the card says what it does offer.
func TestTheDescriptionPromisesNothingTheApprovalDoesntShow(t *testing.T) {
	d := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().Description
	if !strings.Contains(d, "reads_again {grant, setup_reads}") || !strings.Contains(d, "Don't tell the owner what that approval will offer") ||
		strings.Contains(d, "the owner may say there that it only reads") || !strings.Contains(d, "Never send the owner to a Card screen") {
		t.Fatal("the description of reads_again promises the approval's pick, or names no place in the chat")
	}
}
