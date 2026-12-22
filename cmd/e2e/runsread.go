package main

import (
	agentsrun "github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"

	"cmp"

	"github.com/kiff/agents/cmd/internal/testaccount"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// -runs-read is a one-off on the test account: its own tafs and their runs,
// read through tafs cloud's API as the owner's phone (GET /v1/tafs, then each
// taf's GET /v1/tafs/{id}/runs and each run's report), with the same calls the
// apps make. No service key, no table, no other account. It prints codes and
// counts only: how many tafs in each state, how many runs in the window and
// how each ended, and each cause by its code. Never a taf's or a run's id, a
// name, a message, a report's text or an error's words: an error that isn't a
// kiff/agents' error is one of its own fixed sentences (runErrors), counted
// by that sentence's name; any other error is "other", with its length, never
// printed. Each run is counted under its taf's browser way (GET /v1/tafs/{id}
// browse.way: cloud, chrome, or none), since the run doesn't name it.

// runsReadWindow is how far back a run counts.
const runsReadWindow = 72 * time.Hour

// tafStates and reportStatuses are the values tafs cloud sends for a taf's
// status (contracts/tafs.json, tafs-paused.json; a halted taf) and a run
// report's (its report(): idle, terminated, running): closed lists, matched
// whole. Any other is counted as "other", never printed.
var (
	tafStates      = map[string]bool{"active": true, "paused": true, "halted": true}
	reportStatuses = map[string]bool{"idle": true, "terminated": true, "running": true}
)

// closed is v when list holds it, "none" when it's empty, else "other".
func closed(list map[string]bool, v string) string {
	switch {
	case v == "":
		return "none"
	case list[v]:
		return v
	}
	return "other"
}

// runErrors are kiff/agents' own run errors (runner.Failed*, run's), by the
// name each is printed under: a closed list, matched whole.
var runErrors = map[string]string{
	runner.FailedBuild:          "failed_build",
	runner.FailedStart:          "failed_start",
	runner.FailedRun:            "failed_run",
	runner.FailedTime:           "failed_time",
	runner.FailedAIUnavailable:  "ai_unavailable",
	runner.FailedAILimitAccount: "ai_limit_account",
	runner.FailedAILimitService: "ai_limit_service",
	runner.FailedSwitching:      "switching_versions",
	runner.FailedNoAccess:       "no_access",
	runner.FailedNoReply:        "no_reply_24h",
	runner.FailedHalted:         "halted",
	runner.FailedTools:          "tools_refused",
	runner.FailedFirstTurn:      "failed_first_turn",
	agentsrun.NeedsYou:          "stopped_3_times",
	agentsrun.NeverStarted:      "never_started",
	agentsrun.CouldNotContinue:  "could_not_continue",
	"its lease ran out: the invocation crashed or timed out": "lease_ran_out",
	"no invocation claimed it in time":                       "never_claimed",
}

// runsReadTally is what the read found, counts only.
type runsReadTally struct {
	tafs      int
	states    map[string]int
	runs      int
	full      int
	ways      map[string]int
	ends      map[string]int
	causes    map[string]int
	wordsLen  []int
	unreadRun int
}

func newRunsReadTally() *runsReadTally {
	return &runsReadTally{states: map[string]int{}, ways: map[string]int{}, ends: map[string]int{}, causes: map[string]int{}}
}

// cause is how a run's error is counted: its code, "words" (never shown),
// or "" for none.
func (t *runsReadTally) cause(e string) {
	e = strings.TrimSpace(e)
	switch {
	case e == "":
	case runErrors[e] != "":
		t.causes[runErrors[e]]++
	default:
		t.causes["other"]++
		t.wordsLen = append(t.wordsLen, len(e))
	}
}

func (t *runsReadTally) print(out io.Writer) {
	line := func(m map[string]int) string {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] || m[keys[i]] == m[keys[j]] && keys[i] < keys[j] })
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s %d", k, m[k])
		}
		if len(parts) == 0 {
			return "none"
		}
		return strings.Join(parts, ", ")
	}
	fmt.Fprintf(out, "runs-read: tafs %d (states: %s)\n", t.tafs, line(t.states))
	fmt.Fprintf(out, "runs-read: runs in the last %d h: %d (ended: %s; reports not read: %d)\n", int(runsReadWindow.Hours()), t.runs, line(t.ends), t.unreadRun)
	fmt.Fprintf(out, "runs-read: tafs whose runs answer was full (20, its most; their count is a floor): %d\n", t.full)
	fmt.Fprintf(out, "runs-read: runs by the taf's browser way: %s\n", line(t.ways))
	fmt.Fprintf(out, "runs-read: causes: %s\n", line(t.causes))
	if len(t.wordsLen) > 0 {
		sort.Ints(t.wordsLen)
		fmt.Fprintf(out, "runs-read: \"other\" errors (not printed), lengths: %v\n", t.wordsLen)
	}
	fmt.Fprintln(out, "runs-read: the runs API names no step a run stopped at and no browser it used")
}

// runRunsRead is -runs-read, on the account's session alone. It makes only
// GETs, which KIFF never asks a device to sign (testaccount.SignedPath), so it
// takes no phone key: a key in reach of this read would be a device that can
// sign that account's approvals.
func runRunsRead(ctx context.Context, apiBase, cloudBase string, cfg config, now time.Time, out io.Writer) error {
	if cfg.session == "" {
		return errors.New("-runs-read: E2E_KIFF_SESSION is required")
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	me, err := testaccount.KIFFSession(apiBase, cfg.session, "", nil, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return errors.New("runs-read: KIFF didn't take the phone's session")
	}
	cloud := &client{Base: strings.TrimRight(cloudBase, "/"), HTTP: hc, Auth: bearerAuth(cfg.session)}
	t, err := readRuns(ctx, cloud, now)
	if t != nil {
		t.print(out)
	}
	return err
}

// readRuns reads the account's tafs and their runs in the window. A read
// that fails says only its status, never the answer's words.
func readRuns(ctx context.Context, cloud *client, now time.Time) (*runsReadTally, error) {
	failed := func(what string, a testaccount.Answer, err error) error {
		if err != nil {
			return fmt.Errorf("runs-read: %s: not answered", what)
		}
		return fmt.Errorf("runs-read: %s: %d", what, a.Status)
	}
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs", nil)
	if err != nil || a.Err() != nil {
		return nil, failed("the tafs", a, err)
	}
	var list struct {
		Tafs []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"tafs"`
	}
	if json.Unmarshal([]byte(a.Raw), &list) != nil {
		return nil, errors.New("runs-read: the tafs: not the list's shape")
	}
	t := newRunsReadTally()
	since := now.Add(-runsReadWindow)
	for _, taf := range list.Tafs {
		if taf.ID == "" {
			continue
		}
		t.tafs++
		t.states[closed(tafStates, taf.Status)]++
		way := "not read"
		if d, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs/"+url.PathEscape(taf.ID), nil); err == nil && d.Err() == nil {
			var one struct {
				Taf struct {
					Browse *struct {
						Way string `json:"way"`
					} `json:"browse"`
				} `json:"taf"`
				Browse *struct {
					Way string `json:"way"`
				} `json:"browse"`
			}
			if json.Unmarshal([]byte(d.Raw), &one) == nil {
				switch b := cmp.Or(one.Taf.Browse, one.Browse); {
				case b == nil:
					way = "none"
				case b.Way == "cloud" || b.Way == "chrome":
					way = b.Way
				default:
					way = "other"
				}
			}
		}
		base := "/v1/tafs/" + url.PathEscape(taf.ID) + "/runs"
		r, err := cloud.Do(ctx, http.MethodGet, base, nil)
		if err != nil || r.Err() != nil {
			t.ends["runs not read"]++
			continue
		}
		var runs struct {
			Runs []struct {
				Session string    `json:"session"`
				At      time.Time `json:"at"`
				Error   *string   `json:"error"`
			} `json:"runs"`
		}
		if json.Unmarshal([]byte(r.Raw), &runs) != nil {
			t.ends["runs not read"]++
			continue
		}
		if len(runs.Runs) >= 20 {
			t.full++
		}
		for _, run := range runs.Runs {
			if run.At.Before(since) || run.Session == "" {
				continue
			}
			t.runs++
			t.ways[way]++
			if run.Error != nil {
				t.cause(*run.Error)
			}
			rep, err := cloud.Do(ctx, http.MethodGet, base+"/"+url.PathEscape(run.Session), nil)
			if err != nil || rep.Err() != nil {
				t.unreadRun++
				continue
			}
			var report struct {
				Report struct {
					Status string `json:"status"`
				} `json:"report"`
			}
			if json.Unmarshal([]byte(rep.Raw), &report) != nil {
				t.unreadRun++
				continue
			}
			t.ends[closed(reportStatuses, report.Report.Status)]++
		}
	}
	return t, nil
}
