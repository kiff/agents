package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// A person who has said yes stays in the chat: what they approved may begin at once, and come back there by itself. With stay
// the run does as they do. It says how often the new taf ran by itself and how each run ended, holds that to what its card said,
// and keeps what Coach told them of it.
const (
	// stayMost is the longest a chat is watched after the yes, and stayQuiet how long nothing has to move before it's over.
	stayMost, stayQuiet = 8 * time.Minute, 2 * time.Minute
	stayEvery           = 2 * time.Second
)

// selfRun is one run that a taf's own schedule began, as tafs cloud lists them (GET /v1/tafs/{id}/runs).
type selfRun struct {
	Session string `json:"session"`
	Status  string `json:"status"`
	// Answered is when the taf wrote the last of its answer, by its own chat: the run's end, which the list doesn't say.
	Answered string `json:"-"`
}

// ended is whether nothing more comes of it by itself.
func (r selfRun) ended() bool {
	return slices.Contains([]string{"COMPLETED", "ERROR", "CANCELLED"}, r.Status)
}

// tafRuns is what the taf's own schedule has begun so far, each that came to its end with when it answered.
func tafRuns(cloud *client, taf string) func(context.Context) ([]selfRun, error) {
	read := func(ctx context.Context, path string) ([]byte, error) {
		a, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs/"+url.PathEscape(taf)+path, nil)
		if err != nil {
			return nil, err
		}
		return []byte(a.Raw), a.Err()
	}
	answered := map[string]string{} // by the run's session, so that a run's end is read once
	return func(ctx context.Context) ([]selfRun, error) {
		raw, err := read(ctx, "/runs")
		if err != nil {
			return nil, err
		}
		var got struct {
			Runs []selfRun `json:"runs"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(got.Runs, func(r selfRun) bool { return r.Status == "COMPLETED" && answered[r.Session] == "" }) {
			// The whole chat: a job's run is in it, and has no chat of its own to ask for.
			if raw, err = read(ctx, "/conversation"); err != nil {
				return nil, err
			}
			var chat struct {
				Messages []struct {
					Session string `json:"session"`
					At      string `json:"at"`
					From    string `json:"from"`
					Text    string `json:"text"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(raw, &chat); err != nil {
				return nil, fmt.Errorf("the taf's chat: %w", err)
			}
			for _, m := range chat.Messages {
				if m.From != "owner" && strings.TrimSpace(m.Text) != "" {
					answered[m.Session] = m.At
				}
			}
		}
		for i, r := range got.Runs {
			if r.Status == "COMPLETED" {
				got.Runs[i].Answered = answered[r.Session]
			}
		}
		return got.Runs, nil
	}
}

// worksAtSetup is whether the last card its person approved for a new taf said that it works as soon as it's set up.
func worksAtSetup(cards []weeklyThreadCard) bool {
	works := false
	for _, c := range cards {
		if _, ok := startOf(c.Card); ok && c.Answered {
			works = c.Card.AtSetup != nil && c.Card.AtSetup.Runs
		}
	}
	return works
}

// sayStay watches Coach's chat from the hand-over, said messages in, until nothing has moved for stayQuiet: no run at work, no
// new one, Coach silent. Where the card said that the taf works at once, it also waits for that run. A taf that ran when its
// card said nothing of it, didn't when the card did, ran more than once, didn't come to its end, or ended with no word from
// Coach after it fails the run. What came after is told by the two times: a quick run's word may stand there at the first look.
func sayStay(ctx context.Context, chat weeklyChat, session string, said int, works bool, runs func(context.Context) ([]selfRun, error), wait func(context.Context) error, log, private io.Writer) error {
	var th weeklyThread
	var began []selfRun
	seen, quiet, over := "", 0, false
	for read := 0; read <= int(stayMost/stayEvery) && !over; read++ {
		if read > 0 {
			if err := wait(ctx); err != nil {
				return err
			}
		}
		var err error
		if began, err = runs(ctx); err != nil {
			return fmt.Errorf("reading the taf's own runs: %w", err)
		}
		if th, err = chat.Thread(ctx, session); err != nil {
			return fmt.Errorf("reading Coach's chat after the yes: %w", err)
		}
		now := fmt.Sprint(began, len(th.Said), len(th.Cards))
		if now != seen || th.Working || slices.ContainsFunc(began, func(r selfRun) bool { return !r.ended() }) || works && len(began) == 0 {
			seen, quiet = now, 0
			continue
		}
		quiet++
		over = quiet >= int(stayQuiet/stayEvery)
	}
	fmt.Fprintf(log, "  after the yes: its taf ran by itself %d time(s)", len(began))
	for i, r := range began {
		if i == 0 {
			fmt.Fprint(log, ":")
		}
		fmt.Fprintf(log, " %s", r.Status)
	}
	// since is the first message written after the first run's end, and what's shown begins there or at the hand-over.
	since := len(th.Said)
	if len(began) > 0 && began[0].Answered != "" {
		since = above(th.At, began[0].Answered)
	}
	after := th.Said[min(said, since):]
	fmt.Fprintf(log, "; Coach's chat has %d more message(s)\n", len(after))
	fmt.Fprintln(private, "after the yes, in the same chat:")
	for _, l := range after {
		fmt.Fprintf(private, "  %s: %s\n", l.From, l.Text)
	}
	if over {
		fmt.Fprintf(private, "  (then nothing moved for %s, and the run stopped looking)\n", stayQuiet)
	} else {
		fmt.Fprintf(private, "  (the run stopped looking after %s, with something still going on)\n", stayMost)
	}
	switch {
	case !over:
		return errors.New("what the yes began was still going on, or never began, when the run stopped watching")
	case !works && len(began) > 0:
		return errors.New("the taf worked by itself after the yes, and its card says that it doesn't")
	case len(began) > 1:
		return errors.New("the taf's card says that it works once as soon as it's set up, and it ran more than once")
	case len(began) == 1 && began[0].Status != "COMPLETED":
		return fmt.Errorf("the taf's first run ended %s", began[0].Status)
	case len(began) == 1 && began[0].Answered == "":
		return errors.New("the taf's first run ended, and its own chat has no answer of it")
	case len(began) == 1 && !slices.ContainsFunc(th.Said[since:], func(l weeklyLine) bool { return l.From != "owner" }):
		return errors.New("the taf's first run ended, and Coach's chat had no word of it")
	}
	return nil
}
