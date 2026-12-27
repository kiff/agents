package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// coachToolsAt is Coach's own tools as tafs cloud says they stand (GET /v1/setup): given, or still to give.
type coachToolsAt struct {
	State string `json:"state"`
	Early bool   `json:"talks_first"`
}

// coachToolNames are Coach's own tools, as tafs cloud's contract has them (testdata/setup-coach.json).
var coachToolNames = []string{
	"tafs_state", "taf_run", "taf_check", "taf_task", "run_stop", "taf_pause", "taf_resume", "taf_phone_line", "taf_door_api",
	"taf_results", "taf_dial", "taf_estimate", "taf_offering", "web_read", "taf_labels", "mission_create", "mission",
	"business_context", "version_try", "version_install", "app_look", "app_act",
}

// sayCoachTools writes in the public log, before a change is asked for, whether Coach has its own tools. Without them it can
// read no taf, so it changes one's hour or its instructions only by a guess, and rightly doesn't: a run that then ends with
// nothing changed says nothing of the change.
func sayCoachTools(ctx context.Context, cloud *client, out io.Writer) {
	switch at, err := readCoachTools(ctx, cloud); {
	case err != nil:
		fmt.Fprintln(out, "  Coach's own tools: couldn't be read")
	case at.State == "given" && !at.Early:
		fmt.Fprintln(out, "  Coach's own tools: given")
	case at.State == "given":
		fmt.Fprintln(out, "  Coach's own tools: not offered yet, so it has none of them")
	default:
		fmt.Fprintf(out, "  Coach's own tools: missing, tafs cloud says %q. Not here: %s\n", at.State, strings.Join(coachToolNames, ", "))
	}
}

func readCoachTools(ctx context.Context, cloud *client) (coachToolsAt, error) {
	var out struct {
		Tools coachToolsAt `json:"tools"`
	}
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/setup", nil)
	if err == nil {
		err = a.Err()
	}
	if err == nil {
		err = json.Unmarshal([]byte(a.Raw), &out)
	}
	if err != nil {
		return coachToolsAt{}, fmt.Errorf("Coach's tools couldn't be read: %w", err)
	}
	return out.Tools, nil
}

// setCoachAside ends the chats with Coach that earlier runs left waiting for an answer, as "Set all aside" does in the apps: a
// new person has none, and while one waits tafs cloud doesn't offer Coach's tools. One press takes what one read of the
// account's paused runs shows, a hundred at most, so it's pressed until nothing is left.
func setCoachAside(ctx context.Context, cloud *client, out io.Writer) error {
	n := 0
	for range setAsidePresses {
		var l struct {
			Aside []string `json:"set_aside"`
		}
		a, err := cloud.Do(ctx, http.MethodPost, "/v1/home/coach-waiting/set-aside", map[string]any{})
		if err == nil {
			err = a.Err()
		}
		if err == nil {
			err = json.Unmarshal([]byte(a.Raw), &l)
		}
		if err != nil {
			return fmt.Errorf("the chats that earlier runs left waiting couldn't be set aside: %w", err)
		}
		if len(l.Aside) == 0 {
			if n > 0 {
				fmt.Fprintf(out, "  %d chat(s) with Coach that earlier runs left waiting: set aside\n", n)
			}
			return nil
		}
		n += len(l.Aside)
	}
	return fmt.Errorf("chats with Coach still wait after %d were set aside", n)
}

// setAsidePresses is how often "Set all aside" is pressed before a run gives up.
const setAsidePresses = 10
