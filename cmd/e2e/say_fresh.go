package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// A plan for the fresh Coach (fresh_coach) starts where a fresh Coach does: before Coach hears a word, each of Coach's own
// Cards in force is ended, from the person's own session, which only takes away. Coach's own are those tafs cloud drafts for
// its tools (an id of coachCard's) whose subject is Coach's agent (setupAgentID), its reads among them: a fresh Coach holds
// none, since its tools come with a job's own yes, so a new account's Coach has none before its first job, and a Coach that
// holds none starts from none, said so. Any other Card stays: Setup's reads of a sign-in, which come with the sign-in and not
// with a job, and one another agent holds with Coach beside it. An account with no such agent stops the try, so a fresh
// start is never said of a Coach it didn't find. Each ending is a person's act on the try's record (say_record.go). A plan
// without it ends none.

// coachCard begins the id of each of Coach's own Cards, as tafs cloud drafts them for its tools (COACH_CARDS).
const coachCard = "coach-"

// errNoCoach is a fresh Coach's try on an account that doesn't have Coach's agent.
var errNoCoach = errors.New("Coach's agent isn't on the account")

// coachsEnding is what a fresh Coach's start did: how many of Coach's Cards it ended.
type coachsEnding struct{ ended int }

// said is the try's line for it.
func (c coachsEnding) said() string {
	if c.ended == 0 {
		return "a fresh Coach: it holds no Card in force, as a new account's Coach before its first job, so nothing was ended"
	}
	return fmt.Sprintf("a fresh Coach: %d of its Cards ended, so it holds none, as a new account's Coach before its first job", c.ended)
}

// endCoachsCards ends each of Coach's own Cards in force, coach being Coach's agent, once the account is read to have it.
func endCoachsCards(ctx context.Context, kiff *client, coach string) (coachsEnding, error) {
	ag, err := kiff.Do(ctx, http.MethodGet, "/v1/me/agents", nil)
	if err == nil {
		err = ag.Err()
	}
	if err != nil {
		return coachsEnding{}, fmt.Errorf("the account's agents: %w", err)
	}
	if !slices.ContainsFunc(jsonList(ag.Body["agents"]), func(a map[string]any) bool { return a["id"] == coach }) {
		return coachsEnding{}, fmt.Errorf("%w: the account has no agent %s, so nothing was ended", errNoCoach, coach)
	}
	a, err := kiff.Do(ctx, http.MethodGet, "/v1/me/mandates", nil)
	if err == nil {
		err = a.Err()
	}
	if err != nil {
		return coachsEnding{}, fmt.Errorf("Coach's Cards in force: %w", err)
	}
	var out coachsEnding
	for _, c := range jsonList(a.Body["mandates"]) {
		id, _ := c["id"].(string)
		if !strings.HasPrefix(id, coachCard) || c["active"] != true || c["subject"] != coach {
			continue
		}
		e, err := kiff.Do(ctx, http.MethodPost, "/v1/me/mandates/"+url.PathEscape(id)+"/revoke", nil)
		if err == nil {
			err = e.Err()
		}
		if err != nil {
			return out, fmt.Errorf("ending one of Coach's Cards: %w", err)
		}
		out.ended++
	}
	return out, nil
}
