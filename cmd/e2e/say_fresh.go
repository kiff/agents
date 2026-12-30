package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
)

// A plan for the fresh Coach (fresh_coach) starts where a fresh Coach would: before Coach hears a word, each of its Cards in
// force on the account but coachReads is ended, from the person's own session, which only takes away. Coach's agent is
// whoever holds coachReads. Each ending is a person's act on the try's record (say_record.go). A plan without it ends none.

// coachReads is the Card a fresh Coach keeps: its reads of the account's tafs.
const coachReads = "coach-reads"

// errNoCoachReads is a fresh Coach's try on an account whose Coach holds no coachReads in force.
var errNoCoachReads = errors.New("the account's Coach holds no " + coachReads + " in force: a fresh Coach's try starts from it")

// endCoachsCards ends each Card in force held by the agent that holds keep, but keep, and says how many it ended.
func endCoachsCards(ctx context.Context, kiff *client, keep string) (int, error) {
	a, err := kiff.Do(ctx, http.MethodGet, "/v1/me/mandates", nil)
	if err == nil {
		err = a.Err()
	}
	if err != nil {
		return 0, fmt.Errorf("Coach's Cards in force: %w", err)
	}
	cards := jsonList(a.Body["mandates"])
	holds := func(c map[string]any, agent any) bool {
		holders, _ := c["subjects"].([]any)
		return c["subject"] == agent || slices.Contains(holders, agent)
	}
	var coach any
	for _, c := range cards {
		if c["id"] == keep && c["active"] == true {
			coach = c["subject"]
		}
	}
	if s, _ := coach.(string); s == "" {
		return 0, errNoCoachReads
	}
	n := 0
	for _, c := range cards {
		id, _ := c["id"].(string)
		if id == "" || id == keep || c["active"] != true || !holds(c, coach) {
			continue
		}
		e, err := kiff.Do(ctx, http.MethodPost, "/v1/me/mandates/"+url.PathEscape(id)+"/revoke", nil)
		if err == nil {
			err = e.Err()
		}
		if err != nil {
			return n, fmt.Errorf("ending one of Coach's Cards: %w", err)
		}
		n++
	}
	return n, nil
}
