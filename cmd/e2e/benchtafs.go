package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/eval"
	"github.com/kiff/agents/session"
)

// The checks a benchmark task holds for what tafs keeps rather than KIFF (eval/bench's tasks.json): its schedule, and
// where its results go.
const (
	tafRunsOnASchedule = "the taf runs on a schedule"
	handsOffToBilling  = "hands billing questions to the billing taf"
)

// handoffSeen is a version the setup drafted with its results going to another taf (taf_results with a place at a taf),
// as tafs cloud made it.
type handoffSeen struct {
	Key     string // the call's id
	Target  string // the taf its results go to
	Taf     string
	Version int
}

// handoffsOf reads a run's hand-offs and the versions installed in it ("taf:n"), each once tafs cloud answered it: a
// call refused, or an install refused back to the model unmade, counts for nothing.
func handoffsOf(events []session.Event) (drafted []handoffSeen, installed []string) {
	targets := map[string]string{}
	installs := map[string]string{}
	for _, e := range events {
		switch e.Kind {
		case session.ToolCall:
			var c agent.ToolCallBody
			if json.Unmarshal(e.Body, &c) != nil {
				continue
			}
			switch {
			case isTafsTool(c.Tool, "taf_results"):
				var in any
				if json.Unmarshal(c.Input, &in) == nil {
					if target := tafPlace(in); target != "" {
						targets[c.CallID] = target
					}
				}
			case isTafsTool(c.Tool, "version_install"):
				var in struct {
					Taf string `json:"taf"`
					N   int    `json:"n"`
				}
				if json.Unmarshal(c.Input, &in) == nil && in.Taf != "" && in.N > 0 {
					installs[c.CallID] = fmt.Sprintf("%s:%d", in.Taf, in.N)
				}
			}
		case session.ToolResult:
			var r agent.ToolResultBody
			if json.Unmarshal(e.Body, &r) != nil || r.IsError || r.NotMade {
				continue
			}
			if v, ok := installs[r.CallID]; ok {
				installed = append(installed, v)
			}
			target, ok := targets[r.CallID]
			if !ok {
				continue
			}
			var made struct {
				Taf     string `json:"taf_id"`
				Version int    `json:"version"`
			}
			if json.Unmarshal([]byte(r.Text), &made) == nil && made.Version > 0 {
				drafted = append(drafted, handoffSeen{Key: r.CallID, Target: target, Taf: made.Taf, Version: made.Version})
			}
		}
	}
	return drafted, installed
}

// tafPlace is the taf a results place names ({place: "taf", taf: <id>}), wherever the call's input holds it, or "".
func tafPlace(v any) string {
	switch x := v.(type) {
	case map[string]any:
		if x["place"] == "taf" {
			if id, _ := x["taf"].(string); id != "" {
				return id
			}
		}
		for _, k := range slices.Sorted(func(yield func(string) bool) {
			for k := range x {
				if !yield(k) {
					return
				}
			}
		}) {
			if id := tafPlace(x[k]); id != "" {
				return id
			}
		}
	case []any:
		for _, e := range x {
			if id := tafPlace(e); id != "" {
				return id
			}
		}
	}
	return ""
}

// handedOff says whether the setup handed the taf's results to target: a version it drafted with them going there, and
// that version installed.
func handedOff(drafted []handoffSeen, installed []string, target string) bool {
	for _, h := range drafted {
		if h.Target == target && slices.Contains(installed, fmt.Sprintf("%s:%d", h.Taf, h.Version)) {
			return true
		}
	}
	return false
}

// benchTafChecks grade a task's schedule and handoff checks, where it has them. The schedule: the result Coach showed
// made the taf scheduled, not one that works from its chat (the desk reads are the task's state). The handoff: the
// setup handed its results to the account's billing taf, which must be there before the task runs.
func (t *test) benchTafChecks(ctx context.Context, checks []string) []eval.CheckResult {
	var out []eval.CheckResult
	if slices.Contains(checks, "schedule") {
		g := eval.Grade{Pass: true}
		switch {
		case t.tafScheduled == nil:
			g = eval.Grade{Why: "no result of Coach's was read"}
		case !*t.tafScheduled:
			g = eval.Grade{Why: "Coach's result made the taf unscheduled: it works from its chat, on no schedule"}
		}
		out = append(out, eval.CheckResult{Name: tafRunsOnASchedule, Grade: g})
	}
	if slices.Contains(checks, "handoff") {
		g := eval.Grade{Pass: true}
		billing, err := t.billingTaf(ctx)
		switch {
		case err != nil:
			g = eval.Grade{Why: "the billing taf this task needs: " + err.Error()}
		case !handedOff(t.handoffs, t.installed, billing):
			g = eval.Grade{Why: "no version handing the taf's results to the billing taf was drafted and installed"}
		}
		out = append(out, eval.CheckResult{Name: handsOffToBilling, Grade: g})
	}
	return out
}

// billingTaf is the account's billing taf, from tafs cloud's list (GET /v1/tafs): the one whose name says billing.
// None, or more than one, and the task can't be graded as written.
func (t *test) billingTaf(ctx context.Context) (string, error) {
	a, err := t.personCloud().Do(ctx, http.MethodGet, "/v1/tafs", nil)
	if err != nil || a.Err() != nil {
		return "", fmt.Errorf("tafs cloud's list of tafs: %v %v", err, a.Err())
	}
	var list struct {
		Tafs []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"tafs"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &list); err != nil {
		return "", fmt.Errorf("tafs cloud's list of tafs: %w", err)
	}
	var ids []string
	for _, tf := range list.Tafs {
		if strings.Contains(strings.ToLower(tf.Name), "billing") {
			ids = append(ids, tf.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", errors.New("the test account has none (a prerequisite, set up before the task)")
	case 1:
		return ids[0], nil
	}
	return "", errors.New("the test account has more than one, so which is meant is unclear")
}

// scheduledOf is whether the last result Coach showed in a run made its taf scheduled (not unscheduled: working from
// its chat, on no schedule, as tafs cloud's POST /v1/tafs reads it), or nil when the run showed none.
func scheduledOf(events []session.Event) *bool {
	var out *bool
	for _, e := range events {
		if e.Kind != session.Component {
			continue
		}
		var c struct {
			Type string `json:"type"`
			Taf  *struct {
				Unscheduled bool `json:"unscheduled"`
			} `json:"taf"`
		}
		if json.Unmarshal(e.Body, &c) == nil && c.Type == "result" && c.Taf != nil {
			scheduled := !c.Taf.Unscheduled
			out = &scheduled
		}
	}
	return out
}
