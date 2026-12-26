package kiff_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// busyGateway answers browse_open busy (planque's browser_busy, nothing sent) the first busyLeft times, then with
// the page, and notes each call's operation. As KIFF's gateway does, it names the code of a connection's refusal that
// sent nothing in its own part of the answer (connection_refusal).
func busyGateway(t *testing.T, busyLeft int, structured map[string]any) (*httptest.Server, *[]string) {
	t.Helper()
	return busyAt(t, busyLeft, structured, false)
}

// busyAt is busyGateway; unnamed, KIFF names no refusal of the connection's: the answer is the vendor's own words.
func busyAt(t *testing.T, busyLeft int, structured map[string]any, unnamed bool) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var ops []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var msg struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(req.Body).Decode(&msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any = map[string]any{"capabilities": map[string]any{}}
		switch msg.Method {
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "browse_open_4vxj", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			var p struct {
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			op, _ := p.Arguments["kiff_operation_id"].(string)
			mu.Lock()
			ops = append(ops, op)
			busy := busyLeft > 0
			busyLeft--
			mu.Unlock()
			if busy {
				call := map[string]any{"state": "forwarded", "sent": "yes"}
				if structured["refused_by"] == "connection" && structured["sent"] == false && !unnamed {
					call["connection_refusal"] = structured["code"]
				}
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Refused by planque: this account's browser is busy with another call; try again in about 1 seconds. Nothing was sent."}},
					"isError": true, "structuredContent": structured,
					"_meta": map[string]any{"dev.kiff/call": call}}
			} else {
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"title":"TVs"}`}},
					"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "forwarded", "sent": "yes"}}}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv, &ops
}

func busyCall(t *testing.T, srv *httptest.Server, input string) tool.Result {
	t.Helper()
	tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	ctx := tool.WithCall(run.WithRef(context.Background(), run.Ref{Session: "s1", Run: "run-a"}), "toolu_1")
	out, err := tools[0].Call(ctx, json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var busyAnswer = map[string]any{"refused_by": "connection", "code": "browser_busy", "sent": false, "retry_after": 1}

// A connection busy with another call (nothing sent) is waited for, the time it said, and the call made once more, as
// an operation of its own: the model gets the page. Busy again, the model gets that answer, marked busy, and the
// call isn't made a third time.
func TestABusyConnectionIsWaitedForAndCalledOnceMore(t *testing.T) {
	unit := kiff.BusyUnit
	kiff.BusyUnit = 20 * time.Millisecond
	t.Cleanup(func() { kiff.BusyUnit = unit })

	srv, ops := busyGateway(t, 1, busyAnswer)
	began := time.Now()
	out := busyCall(t, srv, `{"url":"https://shop.example/","kiff_operation_id":"mine"}`)
	if out.IsError || out.State == tool.StateBusy || out.Text != `{"title":"TVs"}` {
		t.Fatalf("after the wait: %+v", out)
	}
	if len(*ops) != 2 || (*ops)[0] == (*ops)[1] || (*ops)[1] == "" {
		t.Fatalf("operations: %v", *ops)
	}
	if time.Since(began) < 20*time.Millisecond {
		t.Fatal("it didn't wait the time the connection said")
	}

	srv, ops = busyGateway(t, 5, busyAnswer)
	out = busyCall(t, srv, `{"url":"https://shop.example/"}`)
	if !out.IsError || out.State != tool.StateBusy || out.MaySend() || len(*ops) != 2 {
		t.Fatalf("busy twice: %+v, %d calls", out, len(*ops))
	}
}

// Only planque's own busy answer is waited for: one that says it sent something, another code, another refuser, no
// wait, or a wait past MaxBusyWait goes back to the model as it came, once, and isn't marked busy.
func TestOnlyABusyAnswerThatSentNothingIsWaitedFor(t *testing.T) {
	unit := kiff.BusyUnit
	kiff.BusyUnit = time.Millisecond
	t.Cleanup(func() { kiff.BusyUnit = unit })
	for name, sc := range map[string]map[string]any{
		"sent":          {"refused_by": "connection", "code": "browser_busy", "sent": true, "retry_after": 1},
		"no sent":       {"refused_by": "connection", "code": "browser_busy", "retry_after": 1},
		"another code":  {"refused_by": "connection", "code": "page_changed", "sent": false, "retry_after": 1},
		"another party": {"refused_by": "kiff", "code": "browser_busy", "sent": false, "retry_after": 1},
		"no wait":       {"refused_by": "connection", "code": "browser_busy", "sent": false},
	} {
		srv, ops := busyGateway(t, 5, sc)
		out := busyCall(t, srv, `{"url":"https://shop.example/"}`)
		if !out.IsError || out.State == tool.StateBusy || len(*ops) != 1 {
			t.Errorf("%s: %+v, %d calls", name, out, len(*ops))
		}
	}
	// A vendor's own server can write those words: with no refusal named by KIFF the call was sent, and is made once.
	srv, ops := busyAt(t, 5, busyAnswer, true)
	if out := busyCall(t, srv, `{"url":"https://shop.example/"}`); !out.IsError || out.State == tool.StateBusy || !out.MaySend() || len(*ops) != 1 {
		t.Errorf("a vendor's own words: %+v, %d calls", out, len(*ops))
	}
	long := map[string]any{"refused_by": "connection", "code": "browser_busy", "sent": false, "retry_after": kiff.MaxBusyWait + 1}
	srv, ops = busyGateway(t, 5, long)
	if out := busyCall(t, srv, `{"url":"https://shop.example/"}`); out.State != tool.StateBusy || len(*ops) != 1 {
		t.Errorf("a wait past the most: %+v, %d calls", out, len(*ops))
	}
}

// planque's browser can say to wait up to 150 s (a fresh task's start plus its worker's longest spacing per host), and
// that wait is taken: the model gets the page, not a busy answer it would retry at once inside the window. A wait the
// run's deadline can't hold goes back to the model, once.
func TestALongBusyWaitIsTakenWhenTheRunHasTheTime(t *testing.T) {
	unit := kiff.BusyUnit
	kiff.BusyUnit = time.Millisecond
	t.Cleanup(func() { kiff.BusyUnit = unit })
	for _, wait := range []int{45, 120, 150} {
		long := map[string]any{"refused_by": "connection", "code": "browser_busy", "sent": false, "retry_after": wait}
		srv, ops := busyGateway(t, 1, long)
		if out := busyCall(t, srv, `{"url":"https://shop.example/"}`); out.IsError || out.Text != `{"title":"TVs"}` || len(*ops) != 2 {
			t.Fatalf("a %d s wait: %+v, %d calls", wait, out, len(*ops))
		}
	}

	srv, ops := busyGateway(t, 1, busyAnswer)
	tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(tool.WithCall(run.WithRef(context.Background(), run.Ref{Session: "s1", Run: "run-a"}), "toolu_1"), time.Second)
	defer cancel()
	out, err := tools[0].Call(ctx, json.RawMessage(`{"url":"https://shop.example/"}`))
	if err != nil || out.State != tool.StateBusy || len(*ops) != 1 {
		t.Fatalf("no room for the wait: %+v %v, %d calls", out, err, len(*ops))
	}
}
