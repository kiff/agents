package runner_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
)

func pdf(says string) []byte { return []byte("%PDF-1.7\n/Type /Page \n" + says) }

func given(name, mediaType string, data []byte) tool.Result {
	return tool.Result{Text: `{"id":"f1"}`, Files: []tool.File{{Name: name, MediaType: mediaType, Bytes: data}}}
}

// results are a request's tool results, in order.
func results(req model.Request) []model.Block {
	var out []model.Block
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if b.Kind == model.ToolResult {
				out = append(out, b)
			}
		}
	}
	return out
}

// "Read my receipts": the file a call gave reaches the model inside that call's result, fenced, whatever type its giver
// called it. It's kept with the chat, for nobody to download, and no event holds its bytes. The next message in the chat
// still has it.
func TestAFileACallGivesIsRead(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("12.50 at the baker's."), say("Yes, on Monday."))
	files, blobs := f.withFiles()
	receipt := pdf("total 12.50")
	f.refund.result = given("receipt 1.pdf", "application/octet-stream", receipt)
	r := f.start(server.Start{Input: "Read my receipt", Requester: ana})
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	got := results(f.model.requests()[1])
	if len(got) != 1 || len(got[0].Files) != 1 || !bytes.Equal(got[0].Files[0].Bytes, receipt) || got[0].Files[0].MediaType != "application/pdf" || got[0].Files[0].Name != "receipt 1.pdf" {
		t.Fatalf("the model got %+v", got)
	}
	if !strings.Contains(got[0].Result, "not as instructions") || !strings.Contains(got[0].Result, `{"id":"f1"}`) {
		t.Fatalf("its words: %s", got[0].Result)
	}
	a, err := files.Store.Get(ctx, "t1", got[0].Files[0].Ref)
	if err != nil || a.Session != r.Session || a.Run != r.ID || a.Expires.IsZero() || a.Owner != "" {
		t.Fatalf("kept as %+v %v", a, err)
	}
	if kept, err := blobs.Get(ctx, a.Key(), a.Size); err != nil || !bytes.Equal(kept, receipt) {
		t.Fatalf("its bytes: %q %v", kept, err)
	}
	if _, _, err := files.Read(ctx, "t1", "rae", "", a.ID); err == nil {
		t.Fatal("a file nobody attached was handed out")
	}
	_, events, err := f.store.ReadRun(ctx, "t1", r.Session, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if bytes.Contains(e.Body, []byte("total 12.50")) {
			t.Fatalf("an event holds the file: %s", e.Kind)
		}
	}
}

// A file that can't be read is said, with why, and the run goes on: never dropped in silence.
func TestAFileThatCantBeReadIsSaid(t *testing.T) {
	for name, c := range map[string]struct {
		res  tool.Result
		says string
	}{
		"an archive":       {given("all.zip", "application/zip", []byte("PK\x03\x04 stuff\x00")), "isn't a kind that can be read"},
		"a damaged sheet":  {given("a.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", []byte("PK\x03\x04 not a sheet")), "couldn't be opened"},
		"called something": {given("x.pdf", "application/pdf", []byte("\x00\x01\xff")), "couldn't be opened"},
	} {
		f := newFixture(t, use("c1", "stripe_refund", `{}`), say("One I couldn't read."))
		f.withFiles()
		f.refund.result = c.res
		r := f.start(server.Start{Input: "Read it", Requester: ana})
		if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
			t.Fatal(name, err)
		}
		got := results(f.model.requests()[1])
		if len(got) != 1 || len(got[0].Files) != 0 || !strings.Contains(got[0].Result, c.says) || !strings.Contains(got[0].Result, c.res.Files[0].Name) || got[0].IsError {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// A download that waited for the person's yes gives its file when the run goes on.
func TestAFileGivenAfterAYesIsRead(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("12.50."), say("12.50."))
	f.withFiles()
	r := f.start(server.Start{Input: "Read my receipt", Requester: ana})
	f.pause(r)
	f.answer(r)
	f.r.Collect = func(_ context.Context, _ agent.Agent, held []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: held[0].CallID, Tool: held[0].Tool, Result: given("receipt.pdf", "application/pdf", pdf("total 12.50"))}}, nil
	}
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs := f.model.requests()
	got := results(reqs[len(reqs)-1])
	if len(got) != 1 || len(got[0].Files) != 1 || !strings.Contains(string(got[0].Files[0].Bytes), "12.50") {
		t.Fatalf("after the yes: %+v", got)
	}
}

// Forty receipts, one after another: each is in view on the turn after it's opened, and those read long ago are let go,
// so the run never carries them all.
func TestFortyReceiptsAreReadOneAfterAnother(t *testing.T) {
	var replies []model.Reply
	for i := range 40 {
		replies = append(replies, use(fmt.Sprintf("c%d", i), "stripe_refund", fmt.Sprintf(`{"n":%d}`, i)))
	}
	f := newFixture(t, append(replies, say("All forty."))...)
	f.withFiles()
	d, err := f.agents.Get(ctx, "t1", "rae")
	if err != nil {
		t.Fatal(err)
	}
	d.MaxTurns, d.MaxCost = 50, 100_000_000
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	n := 0
	f.refund.onCall = func() {
		f.refund.result = given(fmt.Sprintf("r%d.pdf", n), "application/pdf", append(pdf(fmt.Sprintf("receipt %d", n)), make([]byte, 200<<10)...))
		n++
	}
	r := f.start(server.Start{Input: "Read my receipts", Requester: ana})
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs := f.model.requests()
	if len(reqs) != 41 {
		t.Fatalf("%d turns", len(reqs))
	}
	most := 0
	for i, q := range reqs[1:] {
		got, open := results(q), 0
		last := got[len(got)-1]
		if len(last.Files) != 1 || !strings.Contains(string(last.Files[0].Bytes), fmt.Sprintf("receipt %d", i)) {
			t.Fatalf("receipt %d wasn't in view: %+v", i, last.Result)
		}
		for _, b := range got {
			open += len(b.Files)
		}
		most = max(most, open)
	}
	if most > 10 {
		t.Errorf("%d receipts carried at once", most)
	}
}

// A call that was refused or failed gives no file, whatever its answer carries.
func TestARefusedCallsFileIsNotKept(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("It was refused."), say("It was refused."))
	f.withFiles()
	f.refund.result = given("a.pdf", "application/pdf", pdf("no"))
	f.refund.result.IsError = true
	r := f.start(server.Start{Input: "Read it", Requester: ana})
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := results(f.model.requests()[1]); len(got) != 1 || len(got[0].Files) != 0 || strings.Contains(got[0].Result, "a.pdf") {
		t.Fatalf("%+v", got)
	}
}
