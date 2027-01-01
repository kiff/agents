package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kiff/agents/schedule"
)

// tools is an agent's reads as a check would find them: a read it has, one that isn't a read, and a
// list that can't be read now; anything else it has none of.
func tools(ctx context.Context, tenant, agent, name string) error {
	switch name {
	case "calendar__list_events":
		return nil
	case "mail__send":
		return &schedule.CheckError{Reason: schedule.ReasonNotARead, Err: errors.New("not a read")}
	case "flaky__list":
		return errors.New("the gateway didn't answer")
	}
	return &schedule.CheckError{Reason: schedule.ReasonNoTool, Err: errors.New("no tool " + name)}
}

// A check's read is asked of the same list a firing reads with, before it's set: a read the agent
// has is fine, one it surely hasn't is a 409 no_tool (or not_a_read) naming it, and a list that
// can't be read now never refuses. A check that kept reading list_emails after its Gmail connection went
// failed every firing with no_tool (Nov 2026).
func TestCheckToolSaysWhetherTheAgentHasTheRead(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "inbox")
	ask := func(tool string) (int, map[string]any) {
		return f.do("t1", "POST", "/agents/inbox/check-tool", map[string]any{"tool": tool})
	}
	// No list to ask: nothing is checked, never a refusal.
	code, body := ask("mail__list_emails")
	f.want(200, code, body, "no HasTool")
	if body["checked"] != false || body["has"] != nil {
		t.Fatalf("without HasTool: %v", body)
	}
	f.server.Schedules.HasTool = tools
	code, body = ask("calendar__list_events")
	f.want(200, code, body, "a read it has")
	if body["has"] != true || body["tool"] != "calendar__list_events" {
		t.Fatalf("has: %v", body)
	}
	code, body = ask("mail__list_emails")
	f.want(409, code, body, "a read it hasn't")
	if body["error"] != "no_tool" || !strings.Contains(body["message"].(string), "mail__list_emails") {
		t.Fatalf("no_tool: %v", body)
	}
	code, body = ask("mail__send")
	f.want(409, code, body, "not a read")
	if body["error"] != "not_a_read" {
		t.Fatalf("not_a_read: %v", body)
	}
	code, body = ask("flaky__list")
	f.want(200, code, body, "a list that can't be read")
	if body["checked"] != false || body["has"] != nil {
		t.Fatalf("unread list: %v", body)
	}
	code, body = ask("")
	f.want(400, code, body, "no tool named")
	code, body = f.do("t1", "POST", "/agents/gone/check-tool", map[string]any{"tool": "calendar__list_events"})
	f.want(404, code, body, "an agent the tenant hasn't")
}

// A schedule's update that sets its check to another read refuses one the agent surely hasn't, and
// keeps the schedule as it was; one that keeps reading what it read is never refused, so a check
// whose read is gone can still be paused or moved.
func TestAScheduleUpdateRefusesACheckOfAReadTheAgentHasnt(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "inbox")
	sc := scheduleBody("morning")
	sc.Agent = "inbox"
	sc.Checks = []schedule.Check{{Tool: "mail__list_emails", Items: "messages", Cursor: "internalDate"}}
	code, body := f.do("t1", "POST", "/schedules", sc)
	f.want(201, code, body, "create")
	f.server.Schedules.HasTool = tools

	// The same read, other times: not checked again.
	moved := sc
	moved.Cron = "0 9 * * *"
	code, body = f.do("t1", "PUT", "/schedules/morning", moved)
	f.want(200, code, body, "the same read, moved")

	other := moved
	other.Checks = []schedule.Check{{Tool: "mail__list_threads", Items: "threads", Cursor: "id"}}
	code, body = f.do("t1", "PUT", "/schedules/morning", other)
	f.want(409, code, body, "another read the agent hasn't")
	if body["error"] != "no_tool" || !strings.Contains(body["message"].(string), "mail__list_threads") {
		t.Fatalf("refused: %v", body)
	}
	if got, _ := f.server.Schedules.Store.Get(ctx, "t1", "morning"); len(got.Checks) == 0 || got.Checks[0].Tool != "mail__list_emails" || got.Cron != "0 9 * * *" {
		t.Fatalf("a refused update changed the schedule: %+v", got)
	}

	// The fix: a read it has.
	fixed := moved
	fixed.Checks = []schedule.Check{{Tool: "calendar__list_events", Items: "items", Cursor: "updated"}}
	code, body = f.do("t1", "PUT", "/schedules/morning", fixed)
	f.want(200, code, body, "a read it has")
	if got, _ := f.server.Schedules.Store.Get(ctx, "t1", "morning"); len(got.Checks) == 0 || got.Checks[0].Tool != "calendar__list_events" {
		t.Fatalf("not set: %+v", got.Checks[0])
	}

	// The same read, moved to another agent that hasn't it: refused, and the schedule stays.
	f.putAgent("t1", "calendar")
	f.server.Schedules.HasTool = func(ctx context.Context, tenant, agent, name string) error {
		if agent == "calendar" {
			return &schedule.CheckError{Reason: schedule.ReasonNoTool, Err: errors.New("no tool " + name)}
		}
		return tools(ctx, tenant, agent, name)
	}
	elsewhere := fixed
	elsewhere.Agent = "calendar"
	code, body = f.do("t1", "PUT", "/schedules/morning", elsewhere)
	f.want(409, code, body, "the same read on an agent that hasn't it")
	if body["error"] != "no_tool" {
		t.Fatalf("moved: %v", body)
	}
	if got, _ := f.server.Schedules.Store.Get(ctx, "t1", "morning"); got.Agent != "inbox" || len(got.Checks) == 0 || got.Checks[0].Tool != "calendar__list_events" {
		t.Fatalf("a refused move changed the schedule: %+v", got)
	}
	f.server.Schedules.HasTool = tools

	// A list that can't be read now never refuses.
	flaky := fixed
	flaky.Checks = []schedule.Check{{Tool: "flaky__list", Items: "data", Cursor: "id"}}
	code, body = f.do("t1", "PUT", "/schedules/morning", flaky)
	f.want(200, code, body, "a list that can't be read")
}

// With look the read is made, once and with its arguments, and the answer says how it went in fixed
// words and what the answer holds by its fields: never a value of it. A read that isn't the agent's is refused before anything is made.
func TestALookSaysWhetherTheAppAnswered(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "inbox")
	f.server.Schedules.HasTool = tools
	ask := func(body map[string]any) (int, map[string]any) {
		return f.do("t1", "POST", "/agents/inbox/check-tool", body)
	}
	look := map[string]any{"tool": "calendar__list_events", "look": true, "arguments": map[string]any{"max": 1}}

	code, body := ask(look)
	f.want(200, code, body, "a service that makes no read")
	if body["looked"] != false || body["reason"] != "not_looked" {
		t.Fatalf("no probe: %v", body)
	}

	var made []schedule.Check
	var fails error
	f.server.Schedules.Probe = func(_ context.Context, _, _ string, c schedule.Check) (string, error) {
		made = append(made, c)
		return "the app's own words", fails
	}
	code, body = ask(look)
	f.want(200, code, body, "looked")
	if body["looked"] != true || body["holds"] != "text, whose fields can't be named" || body["reason"] != nil || len(made) != 1 || string(made[0].Arguments) != `{"max":1}` {
		t.Fatalf("looked: %v, made %v", body, made)
	}
	for _, c := range []struct {
		err            error
		reason, vendor any
		refused        any
	}{
		{&schedule.CheckError{Reason: schedule.ReasonReadNotMade, Vendor: "400 FAILED_PRECONDITION", App: true, Err: errors.New("the app's own words")}, "read_not_made", "400 FAILED_PRECONDITION", true},
		{&schedule.CheckError{Reason: schedule.ReasonReadNotMade, Err: errors.New("held")}, "read_not_made", nil, nil},
		{&schedule.CheckError{Reason: schedule.ReasonReadNotMade, Connection: "waits_for_approval", Err: errors.New("kept back")}, "read_not_made", nil, nil},
		{&schedule.CheckError{Reason: schedule.ReasonNotLooked, Err: errors.New("waits")}, "not_looked", nil, nil},
		{&schedule.CheckError{Reason: schedule.ReasonAsksFirst, Err: errors.New("asks")}, "asks_first", nil, nil},
		{&schedule.CheckError{Reason: schedule.ReasonCountSpent, Err: errors.New("spent")}, "count_spent", nil, nil},
		{schedule.ErrHalted, "halted", nil, nil},
		{schedule.ErrSwitching, "not_looked", nil, nil},
		{errors.New("the app's own words"), "read_failed", nil, nil},
	} {
		fails = c.err
		code, body = ask(look)
		f.want(200, code, body, "a look that failed")
		if body["looked"] != false || body["holds"] != nil || body["reason"] != c.reason || body["vendor"] != c.vendor || body["refused"] != c.refused {
			t.Fatalf("%v: %v", c.err, body)
		}
		var ce *schedule.CheckError
		if said, _ := body["connection"].(string); errors.As(c.err, &ce) && said != ce.Connection {
			t.Fatalf("%v: the connection's code came as %q", c.err, said)
		}
		if b, _ := json.Marshal(body); strings.Contains(string(b), "own words") {
			t.Fatalf("the app's words came back: %s", b)
		}
	}

	made = nil
	code, body = ask(map[string]any{"tool": "mail__send", "look": true})
	f.want(409, code, body, "a look with what isn't a read")
	code, body = ask(map[string]any{"tool": "calendar__list_events"})
	f.want(200, code, body, "asked, not made")
	code, body = ask(map[string]any{"tool": "calendar__list_events", "arguments": map[string]any{}})
	f.want(400, code, body, "arguments with no look")
	code, body = ask(map[string]any{"tool": "calendar__list_events", "look": true, "arguments": []any{}})
	f.want(400, code, body, "arguments that aren't an object")
	if len(made) != 0 {
		t.Fatalf("made %v", made)
	}
}

// A check's look has to hold the check's list: what it lacks is said in our words and its fields' names, never the app's.
func TestALookWithACheckSaysWhatItsAnswerLacks(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "inbox")
	f.server.Schedules.HasTool = tools
	f.server.Schedules.Probe = func(context.Context, string, string, schedule.Check) (string, error) {
		return `{"value":[{"id":"1","subject":"the app's own words","receivedDateTime":"2026-12-05T14:00:00Z"}]}`, nil
	}
	ask := func(cursor string) map[string]any {
		code, body := f.do("t1", "POST", "/agents/inbox/check-tool", map[string]any{"tool": "calendar__list_events", "look": true, "items": "emails", "cursor": cursor})
		f.want(200, code, body, cursor)
		return body
	}
	if b := ask("receivedDateTime"); b["looked"] != true || b["check"] != nil || b["holds"] != "the answer: value (list); value[]: id (text), receivedDateTime (time), subject (text)" {
		t.Errorf("a check that reads: %v", b)
	}
	b := ask("created")
	if b["looked"] != false || b["holds"] != nil || b["connection"] != nil || b["reason"] != "no_cursor_field" || b["refused"] != nil || b["check"] != `the check's items have no "created" field; those that hold a time are "receivedDateTime"` {
		t.Errorf("a check that can't: %v", b)
	}
}
