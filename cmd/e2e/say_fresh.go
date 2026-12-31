package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// A plan for the fresh Coach (fresh_coach) starts where a fresh Coach would: before Coach hears a word, each of its Cards in
// force on the account but coachReads is ended, from the person's own session, which only takes away. Coach's agent is
// whoever holds Coach's own Cards: tafs cloud drafts each with an id of coachCard's, coachReads among them. Coach's tools
// come with a job's own yes, so a new account's Coach can hold none before its first job: then
// nothing is ended, and the try starts from there, as a new person's does. Each ending is a person's act on the try's
// record (say_record.go). A plan without it ends none.

// coachReads is the Card a fresh Coach keeps where it holds one: its reads of the account's tafs.
const coachReads = "coach-reads"

// coachCard begins the id of each of Coach's own Cards, as tafs cloud drafts them (COACH_CARDS), stable from one draft to
// the next.
const coachCard = "coach-"

// errTwoCoaches is an account whose Cards in force name two agents as Coach: which one is the Coach a try starts isn't
// known, and nothing is ended.
var errTwoCoaches = errors.New("two agents hold Cards of Coach's in force: which one is the account's Coach isn't known, so nothing was ended")

// coachsEnding is what a fresh Coach's start did: how many of Coach's Cards it ended, and whether Coach holds keep, or no
// Card at all (none, a new account's Coach).
type coachsEnding struct {
	ended      int
	kept, none bool
}

// said is the try's line for it.
func (c coachsEnding) said(keep string) string {
	switch {
	case c.none:
		return "a fresh Coach: it holds no Card in force, as a new account's Coach before its first job, so nothing was ended"
	case c.kept:
		return fmt.Sprintf("a fresh Coach: %d of its Cards ended, %s kept", c.ended, keep)
	}
	return fmt.Sprintf("a fresh Coach: %d of its Cards ended; it held no %s", c.ended, keep)
}

// endCoachsCards ends each Card in force whose subject is Coach's agent, but keep.
func endCoachsCards(ctx context.Context, kiff *client, keep string) (coachsEnding, error) {
	a, err := kiff.Do(ctx, http.MethodGet, "/v1/me/mandates", nil)
	if err == nil {
		err = a.Err()
	}
	if err != nil {
		return coachsEnding{}, fmt.Errorf("Coach's Cards in force: %w", err)
	}
	cards := jsonList(a.Body["mandates"])
	coach, kept := "", false
	for _, c := range cards {
		id, _ := c["id"].(string)
		subject, _ := c["subject"].(string)
		if !strings.HasPrefix(id, coachCard) || c["active"] != true || subject == "" {
			continue
		}
		if coach != "" && subject != coach {
			return coachsEnding{}, errTwoCoaches
		}
		coach, kept = subject, kept || id == keep
	}
	if coach == "" {
		return coachsEnding{none: true}, nil
	}
	out := coachsEnding{kept: kept}
	for _, c := range cards {
		id, _ := c["id"].(string)
		// Coach's own Cards alone: one another agent holds, Coach beside it, is theirs too and stays.
		if id == "" || id == keep || c["active"] != true || c["subject"] != coach {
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
