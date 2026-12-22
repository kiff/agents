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

// A setup read KIFF refuses as closed on the reader Card is the owner's to
// open: its words say to tell them what couldn't be looked at, go on, and ask
// for it only on their yes, in the chat. Any other refusal is passed on as it
// came.
func TestAClosedSetupReadIsOfferedOnceAndAskedOnlyOnAYes(t *testing.T) {
	g := &gateway{res: tool.Result{Text: "Refused by KIFF (blocked: mandate_category_closed). Tell the owner it's closed on their Card until they open it.", IsError: true}}
	tl := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).ReadThrough(g)
	text, isErr := call(t, tl, `{"action":"read","grant":"grt_1","tool":"app_details_x1"}`)
	if !isErr || !strings.HasSuffix(text, "\n"+planque.ClosedRead) {
		t.Fatalf("a closed read: %q (error %v)", text, isErr)
	}
	for _, want := range []string{"closed until the owner opens it", "what you couldn't look at and that they can let you", "go on meanwhile",
		"Only if they say yes, ask with reads_again", "don't raise it again", "Never send"} {
		if !strings.Contains(strings.ToLower(planque.ClosedRead), strings.ToLower(want)) {
			t.Fatalf("ClosedRead doesn't say %q: %q", want, planque.ClosedRead)
		}
	}
	for _, res := range []tool.Result{
		{Text: "Refused by KIFF (blocked: no_mandate).", IsError: true},
		{Text: "mandate_category_closed appears in the vendor's own fields", IsError: false},
	} {
		g.res = res
		if text, _ := call(t, tl, `{"action":"read","grant":"grt_1","tool":"app_details_x1"}`); text != res.Text {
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
		w.Write([]byte(`{"id":"grt_1","status":"reads_pending","setup_reads":["app_details_x1"],"digest":"d1","request":{"v":"planque.grant.v1"}}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	ctx := run.WithRef(context.Background(), run.Ref{Session: "ses_1"})
	r, err := tl.Call(ctx, json.RawMessage(`{"action":"reads_again","grant":"grt_1","setup_reads":["app_details_x1"],"agent":"someone_else","tools":[{"tool":"x"}]}`))
	if err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if len(seen) != 1 || seen[0] != `POST /v1/accounts/tnt_1/grants/grt_1/setup-reads Bearer k_setup {"session":"ses_1","setup_reads":["app_details_x1"]}` {
		t.Fatalf("sent %q", seen)
	}
	if r.Text != `{"id":"grt_1","status":"reads_pending","setup_reads":["app_details_x1"]}` {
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

// The tool's own description says the same: the owner's yes comes before the
// ask, and the approval is shown in the chat.
func TestTheDescriptionAsksForAClosedReadOnlyOnAYes(t *testing.T) {
	d := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().Description
	if !strings.Contains(d, "opens only on the owner's approval, here") || !strings.Contains(d, "only if they say yes, reads_again {grant, setup_reads}") {
		t.Fatal("the description doesn't say a closed read is asked for only on the owner's yes")
	}
}
