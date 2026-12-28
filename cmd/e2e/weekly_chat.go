package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// liveWeeklyChat is Coach's chat on tafs cloud, as the owner's phone uses it
// (docs/api.md, docs/chat.md): a new chat with the owner's request, the chat
// read until Coach is done, and its cards answered as data.
type liveWeeklyChat struct {
	t     *test
	coach string // Coach's taf id on tafs cloud (GET /v1/setup)
	// can is what the phone says it can sign as it reads the chat.
	can []string
	// quick is a line the person writes right after their request, while Coach is at work on it.
	quick *quickLine
}

func (c *liveWeeklyChat) cloud() *client {
	return &client{Base: strings.TrimRight(c.t.cfg.cloud, "/"), HTTP: c.t.hc, Auth: c.t.cfg.asPerson}
}

// coachOf is the account's Coach on tafs cloud.
func coachOf(ctx context.Context, cl *client) (string, error) {
	a, err := cl.Do(ctx, http.MethodGet, "/v1/setup", nil)
	if err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", fmt.Errorf("tafs cloud's setup: %w", err)
	}
	var out struct {
		Setup *struct {
			ID string `json:"id"`
		} `json:"setup"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &out); err != nil || out.Setup == nil || out.Setup.ID == "" {
		return "", errors.New("the account has no Coach on tafs cloud")
	}
	return out.Setup.ID, nil
}

func (c *liveWeeklyChat) messages() string {
	return "/v1/tafs/" + url.PathEscape(c.coach) + "/messages"
}

// say writes a line as an app does, under an id of its own (client_message_id). tafs cloud lets a line join the run at work
// only when it has one: without it, each begins a run by itself.
func (c *liveWeeklyChat) say(ctx context.Context, line map[string]any) (testaccount.Answer, error) {
	line["client_message_id"] = lineID()
	return c.cloud().Do(ctx, http.MethodPost, c.messages(), line)
}

// lineID is a random UUID.
func lineID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (c *liveWeeklyChat) Start(ctx context.Context, text string) (string, error) {
	a, err := c.say(ctx, map[string]any{"text": text, "new_chat": true})
	if err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", err
	}
	s, _ := a.Body["session"].(string)
	if s == "" {
		return "", errors.New("tafs cloud started no chat")
	}
	c.t.out.hide(s, "<the chat>")
	if c.quick != nil {
		run, _ := a.Body["run"].(string)
		return s, c.quick.write(ctx, c, s, run)
	}
	return s, nil
}

func (c *liveWeeklyChat) Send(ctx context.Context, session, text string) error {
	a, err := c.say(ctx, map[string]any{"text": text, "session": session})
	if err != nil {
		return err
	}
	return a.Err()
}

// Thread reads the chat with the phone's signed read of its grants, so
// tafs cloud marks each approval card with what its tap signs (signs).
func (c *liveWeeklyChat) Thread(ctx context.Context, session string) (weeklyThread, error) {
	proof, err := c.t.phone.GrantsProof(ctx)
	if err != nil {
		return weeklyThread{}, err
	}
	path := "/v1/tafs/" + url.PathEscape(c.coach) + "/conversation/" + url.PathEscape(session)
	if len(c.can) > 0 {
		path += "?can=" + strings.Join(c.can, ",")
	}
	a, err := c.cloud().DoWith(ctx, http.MethodGet, path, nil, http.Header{"Planque-Device-Signature": {proof}})
	if err != nil {
		return weeklyThread{}, err
	}
	if err := a.Err(); err != nil {
		return weeklyThread{}, err
	}
	return threadOf([]byte(a.Raw))
}

// endCode is the form of a code for how a run ended.
var endCode = regexp.MustCompile(`^[a-z_]{1,40}$`)

// threadOf reads tafs cloud's thread: whether Coach is at work, and its cards,
// each with whether it's answered and, on an approval, what it showed.
func threadOf(raw []byte) (weeklyThread, error) {
	var w struct {
		// Working is the run Coach is at work in; null when it isn't.
		Working *struct {
			Run string `json:"run"`
		} `json:"working"`
		// Failed is the newest run's end, where it ended in an error.
		Failed *struct {
			Code string `json:"code"`
		} `json:"failed"`
		Usage struct {
			Cost int64 `json:"cost_micro_usd"`
		} `json:"usage"`
		Components []struct {
			At        string          `json:"at"`
			Session   string          `json:"session"`
			Run       string          `json:"run"`
			Seq       int64           `json:"seq"`
			Component json.RawMessage `json:"component"`
			Answer    json.RawMessage `json:"answer"`
		} `json:"components"`
		Messages []struct {
			ID   string `json:"id"`
			At   string `json:"at"`
			From string `json:"from"`
			Text string `json:"text"`
			Work *struct {
				Steps []struct {
					Tool   string `json:"tool"`
					Words  string `json:"words"`
					Error  bool   `json:"error"`
					Failed bool   `json:"failed"`
				} `json:"steps"`
			} `json:"work"`
			Refused json.RawMessage `json:"refused"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return weeklyThread{}, fmt.Errorf("tafs cloud's thread: %w", err)
	}
	th := weeklyThread{Working: w.Working != nil, Spent: w.Usage.Cost}
	if w.Failed != nil {
		th.Ended = "failed" // the code goes to the public log, so only a code's own form passes
		if endCode.MatchString(w.Failed.Code) {
			th.Ended = w.Failed.Code
		}
	}
	for _, m := range w.Messages {
		if strings.TrimSpace(m.Text) != "" {
			th.Said, th.IDs = append(th.Said, weeklyLine{m.From, m.Text}), append(th.IDs, m.ID)
			th.At = append(th.At, m.At)
		}
		if len(m.Refused) > 0 && string(m.Refused) != "null" {
			th.Refused++
		}
		if m.Work == nil {
			continue
		}
		for _, st := range m.Work.Steps {
			if st.Failed || st.Error {
				th.Failed = append(th.Failed, firstOf(st.Words, st.Tool))
			}
		}
	}
	for _, s := range w.Components {
		var c weeklyThreadCard
		c.Session, c.Run, c.Seq = s.Session, s.Run, s.Seq
		c.After = above(th.At, s.At)
		if err := json.Unmarshal(s.Component, &c.Card); err != nil {
			continue
		}
		var extra struct {
			Tools []string `json:"tools"`
			Signs *struct {
				Card  bool   `json:"card"`
				Takes string `json:"takes"`
			} `json:"signs"`
		}
		_ = json.Unmarshal(s.Component, &extra)
		c.Tools = extra.Tools
		if extra.Signs != nil {
			card := extra.Signs.Card
			c.Signs, c.NoButton = &card, extra.Signs.Takes == "none"
		}
		c.Answered = len(s.Answer) > 0 && string(s.Answer) != "null"
		var answer struct {
			Outcome struct {
				Taf     string `json:"taf_id"`
				Version int    `json:"version"`
				Failed  string `json:"failed"`
			} `json:"outcome"`
		}
		_ = json.Unmarshal(s.Answer, &answer)
		c.TafID, c.Version, c.NotMade = answer.Outcome.Taf, answer.Outcome.Version, answer.Outcome.Failed
		th.Cards = append(th.Cards, c)
	}
	return th, nil
}

// above is how many of a chat's messages were written before a moment, or in it: Coach says its line, then shows its card.
func above(messages []string, at string) int {
	n := 0
	for n < len(messages) && messages[n] <= at {
		n++
	}
	return n
}

func (c *liveWeeklyChat) Answer(ctx context.Context, component string, answer json.RawMessage, session string) error {
	path := "/v1/tafs/" + url.PathEscape(c.coach) + "/components/" + url.PathEscape(component) + "/answer"
	a, err := c.cloud().Do(ctx, http.MethodPost, path, map[string]any{"answer": answer, "session": session})
	if err != nil {
		return err
	}
	return a.Err()
}
