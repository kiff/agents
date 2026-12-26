package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// Where a person says a change (a plan's change_in). Each is a door an app has.
const (
	inNewChat = ""        // a new chat with Coach
	inImprove = "improve" // Improve, on the taf itself
	inSetup   = "setup"   // the chat that made the taf
)

// laterChat is a chat that had begun before what the run reads in it: the cards and the cost of before are left out, so the
// taf handed over then isn't taken for what comes of the change.
type laterChat struct {
	weeklyChat
	session string
	say     bool // the change is still to be said in it
	before  map[string]bool
	spent   int64
	said    int // the person's messages in it, with the change
}

func (c *laterChat) Start(ctx context.Context, text string) (string, error) {
	if !c.say {
		return c.session, nil
	}
	th, err := c.weeklyChat.Thread(ctx, c.session)
	if err != nil {
		return "", err
	}
	c.before, c.spent = map[string]bool{}, th.Spent
	for _, k := range th.Cards {
		c.before[k.showing()] = true
	}
	c.said = ownerLines(th) + 1
	return c.session, c.weeklyChat.Send(ctx, c.session, text)
}

func (c *laterChat) Thread(ctx context.Context, session string) (weeklyThread, error) {
	th, err := c.weeklyChat.Thread(ctx, session)
	th.Cards = slices.DeleteFunc(slices.Clone(th.Cards), func(k weeklyThreadCard) bool { return c.before[k.showing()] })
	th.Spent -= c.spent
	// A read from before the change was kept ends on Coach's words about the set-up: no answer to it yet.
	th.Behind = th.Behind || ownerLines(th) < c.said
	return th, err
}

// ownerLines is how many of a chat's messages are the person's.
func ownerLines(th weeklyThread) (n int) {
	for _, l := range th.Said {
		if l.From == "owner" {
			n++
		}
	}
	return n
}

// changeChat is the chat the plan's change is said in.
func changeChat(ctx context.Context, plan sayPlan, chat weeklyChat, cloud *client, session, taf string) (weeklyChat, error) {
	switch plan.ChangeIn {
	case inSetup:
		return &laterChat{weeklyChat: chat, session: session, say: true}, nil
	case inImprove:
		a, err := cloud.Do(ctx, http.MethodPost, "/v1/tafs/"+url.PathEscape(taf)+"/improve", map[string]any{"text": plan.Change})
		if err != nil {
			return nil, err
		}
		if err := a.Err(); err != nil {
			return nil, fmt.Errorf("Improve: %w", err)
		}
		s, _ := a.Body["session"].(string)
		if s == "" {
			return nil, errors.New("Improve started no chat")
		}
		return &laterChat{weeklyChat: chat, session: s}, nil
	}
	return chat, nil
}

// madeVersion is the version tafs cloud made of the change Coach handed over in this chat, once it has.
func madeVersion(ctx context.Context, chat weeklyChat, session string, within time.Duration, wait func(context.Context) error) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	for {
		th, err := chat.Thread(ctx, session)
		if err == nil {
			handed := false
			for _, c := range slices.Backward(th.Cards) {
				if c.Session != session || c.Card.Type != "result" || c.Card.Taf == nil || c.Card.Taf.Improves == "" {
					continue
				}
				handed = true
				if c.Version > 0 {
					return c.Version, nil
				}
				if c.NotMade != "" {
					return 0, fmt.Errorf("tafs cloud made no version of it: %s", c.NotMade)
				}
				break
			}
			// A change that tafs cloud sent back leaves no card once Coach has written after it.
			if !handed && !th.Working {
				return 0, errors.New("the change was sent back and nothing was made: Coach's words say what now")
			}
			err = wait(ctx)
		}
		if err != nil {
			return 0, fmt.Errorf("the change Coach handed over never became a version: %w", err)
		}
	}
}

// switchTo makes a version live as the person's phone does, and says what they signed for it. Where the switch names a
// Card, the phone signs that at KIFF, and installing it is one tap. Where it names none, tafs cloud says whether a tap is
// enough or the install itself takes their fingerprint: sealed is their phone's calls signed with its approval key.
func switchTo(ctx context.Context, cloud, sealed *client, phone weeklyPhone, taf string, n int) (signed string, err error) {
	path := "/v1/tafs/" + url.PathEscape(taf) + "/versions/" + strconv.Itoa(n)
	post := func(by *client, step string, out any) error {
		a, err := by.Do(ctx, http.MethodPost, path+step, map[string]any{})
		if err == nil {
			err = a.Err()
		}
		if err == nil {
			err = json.Unmarshal([]byte(a.Raw), out)
		}
		if err != nil {
			return fmt.Errorf("version %d, %s: %w", n, step[1:], err)
		}
		return nil
	}
	var began struct {
		Switching struct {
			Draft string `json:"draft"`
		} `json:"switching"`
		Change struct {
			Confirm string `json:"confirm"`
		} `json:"change"`
	}
	if err := post(cloud, "/switch", &began); err != nil {
		return "", err
	}
	by, signed := cloud, "nothing"
	if draft := began.Switching.Draft; draft != "" {
		v, err := phone.DraftVersion(ctx, draft)
		if err != nil {
			return "", fmt.Errorf("the phone's read of the changed Card: %w", err)
		}
		if err := phone.ConfirmDraft(ctx, draft, v); err != nil {
			return "", fmt.Errorf("the changed Card: %w", err)
		}
		signed = "its Card"
	} else if began.Change.Confirm != "tap" {
		by, signed = sealed, "the install"
	}
	var live struct {
		Live int `json:"live"`
	}
	if err := post(by, "/live", &live); err != nil {
		return "", err
	}
	if live.Live != n {
		return "", fmt.Errorf("version %d was asked for, and %d is live", n, live.Live)
	}
	return signed, nil
}

// nextRun is when a taf works next, in the words its person reads on their list of tafs: a changed hour is seen there, and
// not in what Coach says of it. One that can't be read says so and stops nothing.
func nextRun(ctx context.Context, cloud *client, taf string) string {
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs", nil)
	if err == nil {
		err = a.Err()
	}
	if err != nil {
		return "not read"
	}
	for _, t := range jsonList(a.Body["tafs"]) {
		if t["id"] == taf {
			words, _ := t["next_run_words"].(string)
			return cmp.Or(words, "no next run")
		}
	}
	return "not on the list"
}
