package kiff_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/registry/secretsmanager"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool/kiff"
)

// Answers reads kiff_pending page by page, keeps only the asked holds KIFF
// has answered, as a run records them, and stops once each asked hold is
// found.
func TestAnswersReadsKIFFsAnswersOnHeldCalls(t *testing.T) {
	pages := map[string]string{
		"": `{"calls":[
		  {"state":"held","answer":"approved","exception_id":"exc_1"},
		  {"state":"held","answer":"waiting","exception_id":"exc_2"},
		  {"state":"held","answer":"refused","exception_id":"exc_other"},
		  {"state":"unknown","exception_id":""}],"next_cursor":"p2"}`,
		"p2": `{"calls":[
		  {"state":"held","answer":"withdrawn","exception_id":"exc_3"},
		  {"state":"held","answer":"ended","exception_id":"exc_4"}],"next_cursor":"p3"}`,
		"p3": `{"calls":[{"state":"held","answer":"approved","exception_id":"exc_never"}]}`,
	}
	var cursors []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string `json:"name"`
				Arguments struct {
					Cursor string `json:"cursor"`
				} `json:"arguments"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		result := map[string]any{}
		if msg.Method == "tools/call" {
			if msg.Params.Name != "kiff_pending" {
				t.Errorf("called %s", msg.Params.Name)
			}
			cursors = append(cursors, msg.Params.Arguments.Cursor)
			result = map[string]any{"content": []any{}, "structuredContent": json.RawMessage(pages[msg.Params.Arguments.Cursor])}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
	}))
	defer srv.Close()
	got, err := kiff.New(srv.URL, testKey, srv.Client()).Answers(context.Background(), []string{"exc_1", "exc_2", "exc_3", "exc_4"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"exc_1": "approved", "exc_3": "invalidated", "exc_4": "expired"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("answers %v, want %v", got, want)
	}
	if !reflect.DeepEqual(cursors, []string{"", "p2"}) {
		t.Fatalf("read pages %q: want it to stop once every hold was found", cursors)
	}
}

// A gateway that hangs fails Answers within the client's timeout, so the
// continue answers 503 instead of waiting with it.
func TestAnswersFailsWhenTheGatewayHangs(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	start := time.Now()
	_, err := kiff.New(srv.URL, testKey, &http.Client{Timeout: 100 * time.Millisecond}).Answers(context.Background(), []string{"exc_1"})
	if err == nil {
		t.Fatal("a hanging gateway gave answers")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("took %v: the client's timeout must bound it", took)
	}
}

// Each way an ask can fail says whether asking again can help: KIFF's no to the agent's own key, and an agent or a key
// that's gone, can't; KIFF that couldn't check the key, is busy, breaks or can't be reached may answer the next time.
func TestAnAskThatKIFFRefusesIsToldFromOneItDidntAnswer(t *testing.T) {
	r := run.Run{Tenant: "t1", Agent: "rae", Requirements: []run.Requirement{{Exception: "exc_1"}}}
	status := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "a valid agent key is required", status)
	}))
	defer srv.Close()
	agents := func(gateway string) oneGateway { return oneGateway{gateway: gateway} }
	for want, statuses := range map[bool][]int{true: {401, 403}, false: {400, 404, 429, 500, 502, 503}} {
		for _, status = range statuses {
			_, err := kiff.Answerer(agents(srv.URL), secrets{}, srv.Client())(context.Background(), r)
			if err == nil || errors.Is(err, run.ErrAskRefused) != want {
				t.Errorf("%d: %v, refused should be %v", status, err, want)
			}
		}
	}
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	for name, c := range map[string]struct {
		agents registry.Agents
		keys   registry.Secrets
		want   bool
	}{
		"nobody there":          {agents(down.URL), secrets{}, false},
		"the agent is gone":     {oneGateway{err: registry.ErrNotFound}, secrets{}, true},
		"the agents' store":     {oneGateway{err: errors.New("throttled")}, secrets{}, false},
		"the key is gone":       {agents(srv.URL), noKey{fmt.Errorf("%w: it was removed", secretsmanager.ErrNotFound)}, true},
		"the keys' store fails": {agents(srv.URL), noKey{errors.New("throttled")}, false},
	} {
		if _, err := kiff.Answerer(c.agents, c.keys, http.DefaultClient)(context.Background(), r); err == nil || errors.Is(err, run.ErrAskRefused) != c.want {
			t.Errorf("%s: %v, refused should be %v", name, err, c.want)
		}
	}
}

// oneGateway is a store of one agent at gateway, or one that answers err.
type oneGateway struct {
	registry.Agents
	gateway string
	err     error
}

func (g oneGateway) Get(context.Context, string, string) (registry.Definition, error) {
	return registry.Definition{Gateway: g.gateway}, g.err
}

type noKey struct{ err error }

func (n noKey) Key(context.Context, string, string) (string, error) { return "", n.err }
