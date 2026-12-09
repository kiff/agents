package main

// -export-mine reads, as the test account's owner, what KIFF's Download my
// data gives a person (GET /v1/me/export/mine) and checks it: the person's own
// answers and devices, nothing else, and never a key or a signature. Nothing is
// sent, and the public log gets counts only: never an answer, a device's name or
// an id.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// exportMineSchema is the schema KIFF's export names (kiff/cloud
// handlers.ExportMineSchemaVersion).
const exportMineSchema = "kiff.export.mine.v1"

// The fields KIFF's export may hold, at each level (kiff/cloud handlers
// exportMine, exportMineAnswer, exportMineDevice, exportMineTruncated). A field
// outside them stops the read: a new field is read before it ships.
var (
	exportMineTop       = []string{"schema_version", "generated_at", "subject", "answers", "devices", "truncated"}
	exportMineAnswer    = []string{"hold_id", "answer", "role", "separation_of_duties", "signed", "device", "device_id", "at"}
	exportMineDevice    = []string{"id", "name", "platform", "kind", "key_store", "created_at", "last_used_at", "removed_at"}
	exportMineTruncated = []string{"answers", "limit"}
)

// secretName is a field name that would carry key material or a credential,
// wherever it is in the export.
var secretName = regexp.MustCompile(`(?i)(key|signature|secret|token|password|credential)`)

// keyStoreLabel is what a device's key_store may hold: a label for where its
// key lives (secure_enclave, strongbox, …), never the key.
var keyStoreLabel = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// runExportMine is -export-mine, as the owner's phone of the test account.
func runExportMine(ctx context.Context, apiBase string, cfg config, out io.Writer) error {
	if cfg.session == "" || cfg.phone == "" {
		return errors.New("-export-mine: E2E_KIFF_SESSION and E2E_PHONE_KEY are required")
	}
	pk, err := testaccount.ParsePhone(cfg.phone)
	if err != nil {
		return err
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	me, err := testaccount.KIFFSession(apiBase, cfg.session, "", pk, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return fmt.Errorf("KIFF didn't take the phone's session: %v %v", err, me.Err())
	}
	tenant, _ := me.Body["tenant_id"].(string)
	subject, _ := me.Body["subject"].(string)
	if subject == "" {
		return errors.New("KIFF's GET /v1/me names no subject")
	}
	return exportMine(ctx, testaccount.KIFFSession(apiBase, cfg.session, tenant, pk, hc), subject, out)
}

// exportMine is runExportMine on a session already read: one GET, checked,
// with counts printed.
func exportMine(ctx context.Context, kiffc *testaccount.Client, subject string, out io.Writer) error {
	fmt.Fprintln(out, "== -export-mine: GET /v1/me/export/mine as the test account's owner (nothing sent)")
	a, err := kiffc.Do(ctx, http.MethodGet, "/v1/me/export/mine", nil)
	if err != nil {
		return fmt.Errorf("GET /v1/me/export/mine: %v", err)
	}
	fmt.Fprintf(out, "status: %d\n", a.Status)
	if a.Status != http.StatusOK {
		return fmt.Errorf("GET /v1/me/export/mine answered %d, not 200", a.Status)
	}
	if a.Body == nil {
		return errors.New("GET /v1/me/export/mine: the answer isn't a JSON object")
	}
	summary, problems := checkExportMine(a.Body, subject)
	for _, line := range summary {
		fmt.Fprintln(out, line)
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(out, "PROBLEM: "+p)
		}
		return fmt.Errorf("-export-mine: %d problem(s) in the export", len(problems))
	}
	fmt.Fprintln(out, "the export holds the person's own answers and devices only, with no key or signature")
	fmt.Fprintln(out, "nothing sent: only GET /v1/me and GET /v1/me/export/mine")
	return nil
}

// checkExportMine reads an export for the session's subject: what to print
// (counts only) and what's wrong with it.
func checkExportMine(body map[string]any, subject string) (summary, problems []string) {
	problems = append(problems, unknownFields("the export", body, exportMineTop)...)
	schema, _ := body["schema_version"].(string)
	if schema != exportMineSchema {
		problems = append(problems, fmt.Sprintf("schema_version is %q, not %q", schema, exportMineSchema))
	}
	own, _ := body["subject"].(string)
	if own != subject {
		problems = append(problems, "subject isn't the session's own")
	}
	answers, okA := body["answers"].([]any)
	devices, okD := body["devices"].([]any)
	if !okA {
		problems = append(problems, "answers isn't a list")
	}
	if !okD {
		problems = append(problems, "devices isn't a list")
	}
	ids := map[string]bool{}
	removed := 0
	for i, d := range devices {
		dev, ok := d.(map[string]any)
		if !ok {
			problems = append(problems, fmt.Sprintf("device %d isn't an object", i))
			continue
		}
		problems = append(problems, unknownFields(fmt.Sprintf("device %d", i), dev, exportMineDevice)...)
		if id, _ := dev["id"].(string); id != "" {
			ids[id] = true
		}
		if ks, has := dev["key_store"]; has {
			if s, _ := ks.(string); !keyStoreLabel.MatchString(s) {
				problems = append(problems, fmt.Sprintf("device %d: key_store isn't a label", i))
			}
		}
		if dev["removed_at"] != nil {
			removed++
		}
	}
	signed, elsewhere := 0, 0
	for i, x := range answers {
		ans, ok := x.(map[string]any)
		if !ok {
			problems = append(problems, fmt.Sprintf("answer %d isn't an object", i))
			continue
		}
		problems = append(problems, unknownFields(fmt.Sprintf("answer %d", i), ans, exportMineAnswer)...)
		if s, _ := ans["signed"].(bool); s {
			signed++
		}
		if id, _ := ans["device_id"].(string); id != "" && !ids[id] {
			elsewhere++
		}
	}
	for _, name := range secretFields("", body) {
		problems = append(problems, "a field named like key material or a credential: "+name)
	}
	summary = []string{
		"schema_version: " + schema,
		fmt.Sprintf("subject is the session's own: %v", own == subject),
		fmt.Sprintf("answers: %d (signed: %d; from a device not on the list: %d)", len(answers), signed, elsewhere),
		fmt.Sprintf("devices: %d (removed: %d)", len(devices), removed),
	}
	switch t := body["truncated"].(type) {
	case nil:
		summary = append(summary, "truncated: no")
	case map[string]any:
		problems = append(problems, unknownFields("truncated", t, exportMineTruncated)...)
		summary = append(summary, fmt.Sprintf("truncated: answers %v, at the limit of %v", t["answers"], t["limit"]))
	default:
		problems = append(problems, "truncated isn't an object")
	}
	return summary, problems
}

// unknownFields names the fields of obj that aren't in known.
func unknownFields(where string, obj map[string]any, known []string) []string {
	var out []string
	for k := range obj {
		if !slices.Contains(known, k) {
			out = append(out, where+": an unknown field "+k)
		}
	}
	sort.Strings(out)
	return out
}

// secretFields names every field, at any depth, whose name reads as key
// material or a credential. key_store is a device's label, checked by value.
func secretFields(path string, v any) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, sub := range x {
			name := strings.TrimPrefix(path+"."+k, ".")
			if k != "key_store" && secretName.MatchString(k) {
				out = append(out, name)
			}
			out = append(out, secretFields(name, sub)...)
		}
	case []any:
		for _, sub := range x {
			out = append(out, secretFields(path+"[]", sub)...)
		}
	}
	sort.Strings(out)
	return out
}
