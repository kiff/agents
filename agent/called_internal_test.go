package agent

import (
	"strings"
	"testing"

	"github.com/kiff/agents/run"
)

// A pause with nothing in it isn't an events-only one: the owner's note stays
// the default whenever the run can't show it only waited for an app's event.
func TestEventsOnlyNeedsAtLeastOneEventAndNothingElse(t *testing.T) {
	for _, c := range []struct {
		name string
		qs   []run.Requirement
		want bool
	}{
		{"none", nil, false},
		{"one event", []run.Requirement{{Kind: run.KindEvent}}, true},
		{"two events", []run.Requirement{{Kind: run.KindEvent}, {Kind: run.KindEvent}}, true},
		{"an event and a hold", []run.Requirement{{Kind: run.KindEvent}, {}}, false},
		{"a card", []run.Requirement{{Kind: run.KindCard}}, false},
		{"a resume", []run.Requirement{{Kind: run.KindResume}}, false},
	} {
		if got := eventsOnly(c.qs); got != c.want {
			t.Errorf("%s: eventsOnly = %v, want %v", c.name, got, c.want)
		}
	}
}

// A Called line outlives its run, and a session's view shows it: an argument
// the tool's schema marks writeOnly or format password never stays in it, at
// any depth, whatever its name. Everything else stays as the call sent it.
func TestACalledLineHidesWhatTheSchemaMarksWriteOnly(t *testing.T) {
	schema := []byte(`{"type":"object","properties":{
		"user":{"type":"string"},
		"pw":{"type":"string","format":"password"},
		"token":{"type":"string"},
		"auth":{"type":"object","properties":{"secret":{"type":"string","writeOnly":true},"realm":{"type":"string"}}}}}`)
	got := string(withoutWriteOnly(schema, []byte(`{"user":"ana","pw":"hunter2","token":"t1","auth":{"secret":"s3","realm":"r"}}`)))
	for _, gone := range []string{"hunter2", "s3"} {
		if strings.Contains(got, gone) {
			t.Fatalf("%q kept: %s", gone, got)
		}
	}
	for _, kept := range []string{`"user":"ana"`, `"token":"t1"`, `"realm":"r"`, `"pw":"[hidden]"`, `"secret":"[hidden]"`} {
		if !strings.Contains(got, kept) {
			t.Fatalf("want %s in %s", kept, got)
		}
	}
	// An array's items are read against its schema's items, at any depth.
	arr := []byte(`{"type":"object","properties":{
		"users":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"password":{"type":"string","writeOnly":true}}}},
		"pins":{"type":"array","items":{"type":"string","format":"password"}},
		"tags":{"type":"array","items":{"type":"string"}}}}`)
	got = string(withoutWriteOnly(arr, []byte(`{"users":[{"name":"ana","password":"p1"},{"name":"bo","password":"p2"}],"pins":["1234"],"tags":["x"]}`)))
	for _, gone := range []string{"p1", "p2", "1234"} {
		if strings.Contains(got, gone) {
			t.Fatalf("%q kept: %s", gone, got)
		}
	}
	for _, kept := range []string{`"name":"ana"`, `"name":"bo"`, `"password":"[hidden]"`, `"pins":["[hidden]"]`, `"tags":["x"]`} {
		if !strings.Contains(got, kept) {
			t.Fatalf("want %s in %s", kept, got)
		}
	}
	// Nothing marked, or nothing to read: the input as it was, byte for byte.
	same := `{"user":"ana", "token":"t1"}`
	if got := string(withoutWriteOnly(schema, []byte(same))); got != same {
		t.Fatalf("unmarked input changed: %s", got)
	}
	for _, in := range []string{`[1,2]`, `"x"`, `not json`} {
		if got := string(withoutWriteOnly(schema, []byte(in))); got != in {
			t.Fatalf("%s became %s", in, got)
		}
	}
	if got := string(withoutWriteOnly([]byte(`nope`), []byte(`{"pw":"x"}`))); got != `{"pw":"x"}` {
		t.Fatalf("an unreadable schema changed the input: %s", got)
	}
}
