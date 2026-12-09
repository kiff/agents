package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// anExport is an export as KIFF serves it for subject: two answers, one of them
// from a device that's still on the list, and two devices, one removed.
func anExport(subject string) map[string]any {
	return map[string]any{
		"schema_version": exportMineSchema,
		"generated_at":   "2026-12-09T23:00:00Z",
		"subject":        subject,
		"answers": []any{
			map[string]any{"hold_id": "hld_1", "answer": "approve", "separation_of_duties": false, "signed": true,
				"device": "Phone", "device_id": "dev_1", "at": "2026-12-09T22:00:00Z"},
			map[string]any{"hold_id": "hld_2", "answer": "decline", "role": "owner", "separation_of_duties": true, "signed": false,
				"at": "2026-12-09T22:10:00Z"},
		},
		"devices": []any{
			map[string]any{"id": "dev_1", "name": "Phone", "platform": "android", "kind": "phone", "key_store": "strongbox",
				"created_at": "2026-12-01T10:00:00Z", "last_used_at": "2026-12-09T22:00:00Z"},
			map[string]any{"id": "dev_2", "name": "Old phone", "platform": "ios", "key_store": "secure_enclave",
				"created_at": "2026-11-01T10:00:00Z", "removed_at": "2026-11-20T10:00:00Z"},
		},
	}
}

// exportServer is a KIFF that answers GET /v1/me/export/mine with body and
// status, and records every other call.
func exportServer(t *testing.T, status int, body map[string]any) (*testaccount.Client, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/me/export/mine" {
			http.Error(w, "not here", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return &testaccount.Client{Base: srv.URL, HTTP: srv.Client()}, &calls
}

// The person's own export reads clean, with counts only in the log: never an
// answer, a device's name or an id. Its one call is the GET.
func TestExportMineReadsTheOwnExportAndPrintsCountsOnly(t *testing.T) {
	kiffc, calls := exportServer(t, http.StatusOK, anExport("usr_owner"))
	var out bytes.Buffer
	if err := exportMine(context.Background(), kiffc, "usr_owner", &out); err != nil {
		t.Fatalf("exportMine: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{"status: 200", "subject is the session's own: true", "answers: 2 (signed: 1; from a device not on the list: 0)",
		"devices: 2 (removed: 1)", "truncated: no", "nothing sent"} {
		if !strings.Contains(got, want) {
			t.Errorf("the log lacks %q:\n%s", want, got)
		}
	}
	for _, never := range []string{"usr_owner", "hld_1", "dev_1", "Phone", "approve", "decline", "strongbox"} {
		if strings.Contains(got, never) {
			t.Errorf("the public log names %q:\n%s", never, got)
		}
	}
	if len(*calls) != 1 || (*calls)[0] != "GET /v1/me/export/mine" {
		t.Errorf("calls: %v, want only the GET", *calls)
	}
}

// Each way an export could hold more than the person's own data, or less than
// a whole export, stops the read.
func TestExportMineStopsOnWhatIsntThePersonsOwn(t *testing.T) {
	cases := map[string]struct {
		status int
		edit   func(map[string]any)
		want   string
	}{
		"another subject":       {200, func(b map[string]any) { b["subject"] = "usr_other" }, "subject isn't the session's own"},
		"a signature beside":    {200, func(b map[string]any) { b["answers"].([]any)[0].(map[string]any)["signature"] = "MEUCIQ" }, "answer 0: an unknown field signature"},
		"a device's public key": {200, func(b map[string]any) { b["devices"].([]any)[0].(map[string]any)["public_key"] = "BASE64" }, "devices[].public_key"},
		"a key in key_store": {200, func(b map[string]any) {
			b["devices"].([]any)[1].(map[string]any)["key_store"] = "-----BEGIN PUBLIC KEY-----"
		}, "key_store isn't a label"},
		"a token at the top": {200, func(b map[string]any) { b["session_token"] = "x" }, "an unknown field session_token"},
		"another schema":     {200, func(b map[string]any) { b["schema_version"] = "kiff.export.v1" }, "schema_version"},
		"answers missing":    {200, func(b map[string]any) { delete(b, "answers") }, "answers isn't a list"},
		"a truncation unknown key": {200, func(b map[string]any) {
			b["truncated"] = map[string]any{"answers": true, "limit": 1000, "devices": true}
		}, "truncated: an unknown field devices"},
		"refused": {403, func(map[string]any) {}, "answered 403"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			body := anExport("usr_owner")
			c.edit(body)
			kiffc, _ := exportServer(t, c.status, body)
			var out bytes.Buffer
			err := exportMine(context.Background(), kiffc, "usr_owner", &out)
			if err == nil {
				t.Fatalf("read clean:\n%s", out.String())
			}
			if !strings.Contains(out.String()+err.Error(), c.want) {
				t.Errorf("want %q in:\n%s%v", c.want, out.String(), err)
			}
		})
	}
}

// A truncated export is read, and says so with its limit.
func TestExportMineSaysWhenTheExportIsTruncated(t *testing.T) {
	body := anExport("usr_owner")
	body["truncated"] = map[string]any{"answers": true, "limit": 1000}
	kiffc, _ := exportServer(t, http.StatusOK, body)
	var out bytes.Buffer
	if err := exportMine(context.Background(), kiffc, "usr_owner", &out); err != nil {
		t.Fatalf("exportMine: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "truncated: answers true, at the limit of 1000") {
		t.Errorf("the log:\n%s", out.String())
	}
}

// An answer from a device that isn't on the person's list is counted, so the
// log shows it.
func TestExportMineCountsAnAnswerFromADeviceNotOnTheList(t *testing.T) {
	body := anExport("usr_owner")
	body["answers"].([]any)[1].(map[string]any)["device_id"] = "dev_9"
	kiffc, _ := exportServer(t, http.StatusOK, body)
	var out bytes.Buffer
	if err := exportMine(context.Background(), kiffc, "usr_owner", &out); err != nil {
		t.Fatalf("exportMine: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "from a device not on the list: 1") {
		t.Errorf("the log:\n%s", out.String())
	}
}

// Without the session and the phone's key, nothing is read.
func TestExportMineNeedsTheSessionAndThePhone(t *testing.T) {
	err := runExportMine(context.Background(), "http://127.0.0.1:1", config{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "E2E_KIFF_SESSION and E2E_PHONE_KEY") {
		t.Fatalf("err = %v", err)
	}
}
