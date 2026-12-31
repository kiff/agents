package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// A plan for the fresh Coach (fresh_coach) starts where a fresh Coach does: before Coach hears a word, each Card in force
// whose subject is Coach's agent (setupAgentID) is ended, from the person's own session, which only takes away. A fresh
// Coach holds none of its own Cards, its reads among them: its tools come with a job's own yes, so a new account's Coach has
// none before its first job, and a Coach that holds none starts from none, said so. One another agent holds, Coach beside
// it, is theirs too and stays. Each ending is a person's act on the try's record (say_record.go). A plan without it ends none.

// coachsEnding is what a fresh Coach's start did: how many of Coach's Cards it ended.
type coachsEnding struct{ ended int }

// said is the try's line for it.
func (c coachsEnding) said() string {
	if c.ended == 0 {
		return "a fresh Coach: it holds no Card in force, as a new account's Coach before its first job, so nothing was ended"
	}
	return fmt.Sprintf("a fresh Coach: %d of its Cards ended, so it holds none, as a new account's Coach before its first job", c.ended)
}

// endCoachsCards ends each Card in force whose subject is coach, Coach's agent.
func endCoachsCards(ctx context.Context, kiff *client, coach string) (coachsEnding, error) {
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
		if id == "" || c["active"] != true || c["subject"] != coach {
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
