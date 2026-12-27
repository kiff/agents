package drafts_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
)

// apps is planque as a claim sees it: who asked for which draft, and its answer.
type apps struct {
	asked  []string
	answer drafts.Connected
	err    error
}

func (a *apps) ConnectDraft(_ context.Context, tenant, draft, key string) (drafts.Connected, error) {
	a.asked = append(a.asked, tenant+" "+draft+" "+key)
	return a.answer, a.err
}

// The apps are asked for with the key the claim stored, and only for the draft that key was claimed for. Asked again, it asks
// again: planque says what stands.
func TestTheClaimedKeyConnectsItsOwnDraft(t *testing.T) {
	s, k, _ := newService()
	p := &apps{answer: drafts.Connected{Outcome: drafts.ConnectAnswered, Apps: []drafts.Connection{{Grant: "grt_1", App: "Mail", Status: "failed"}}}}
	s.Planque = p
	submit(t, s)
	if out := s.Connect(ctx, "t1", "drf_1", "kiff/taf-1"); out.Outcome != drafts.ConnectUnread || len(p.asked) != 0 {
		t.Fatalf("before the claim: %+v, asked %v", out, p.asked)
	}
	// A draft that names a reference with no claim asks for nothing.
	if err := s.Store.Put(ctx, "t1", "drf_unclaimed", drafts.Record{AgentID: "agent-1", KeyRef: "kiff/taf-0"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Keys.Create(ctx, "t1", "kiff/taf-0", "kiff_key_unclaimed"); err != nil {
		t.Fatal(err)
	}
	if out := s.Connect(ctx, "t1", "drf_unclaimed", "kiff/taf-0"); out.Outcome != drafts.ConnectUnread || len(p.asked) != 0 {
		t.Fatalf("with no claim: %+v, asked %v", out, p.asked)
	}
	k.confirmed["drf_1"] = true
	if _, err := s.Claim(ctx, "t1", "drf_1", "kiff/taf-1"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out := s.Connect(ctx, "t1", "drf_1", "kiff/taf-1"); out.Outcome != drafts.ConnectAnswered || len(out.Apps) != 1 || out.Apps[0].Status != "failed" {
			t.Fatalf("connect: %+v", out)
		}
	}
	if strings.Join(p.asked, "; ") != "t1 drf_1 kiff_key_taf; t1 drf_1 kiff_key_taf" {
		t.Fatalf("asked %v", p.asked)
	}
	// Another taf's reference, another draft and another account ask planque for nothing.
	if err := s.Keys.Create(ctx, "t1", "kiff/taf-2", "kiff_key_other"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][3]string{{"t1", "drf_1", "kiff/taf-2"}, {"t1", "drf_9", "kiff/taf-1"}, {"t2", "drf_1", "kiff/taf-1"}} {
		if out := s.Connect(ctx, tc[0], tc[1], tc[2]); out.Outcome != drafts.ConnectUnread || len(out.Apps) != 0 {
			t.Errorf("%v: %+v", tc, out)
		}
	}
	if len(p.asked) != 2 {
		t.Fatalf("asked %v", p.asked)
	}
}

// What couldn't be read is said as such, with a line that holds no key and none of the error's words.
func TestAPlanqueThatCouldntBeReadIsUnread(t *testing.T) {
	s, k, _ := newService()
	var log bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&log, nil))
	submit(t, s)
	k.confirmed["drf_1"] = true
	if _, err := s.Claim(ctx, "t1", "drf_1", "kiff/taf-1"); err != nil {
		t.Fatal(err)
	}
	if out := s.Connect(ctx, "t1", "drf_1", "kiff/taf-1"); out.Outcome != drafts.ConnectUnread {
		t.Fatalf("with no planque: %+v", out)
	}
	s.Planque = &apps{answer: drafts.Connected{Outcome: drafts.ConnectAnswered}, err: errors.New("dial kiff_key_taf: down")}
	if out := s.Connect(ctx, "t1", "drf_1", "kiff/taf-1"); out.Outcome != drafts.ConnectUnread {
		t.Fatalf("with planque down: %+v", out)
	}
	if l := log.String(); strings.Count(l, "weren't connected") != 2 || strings.Contains(l, "kiff_key_taf") {
		t.Fatalf("logged %s", l)
	}
}
