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
	"unicode/utf8"
)

// A shop may take a message to its customer too: a subject and a text, which it keeps as they came and sends to nobody. So a
// run sees what a taf's message is once everything of ours has had a hand in it: its subject, its words and the line that says
// an AI wrote them. What a mail app makes of it isn't seen here.

// sayShopMessage is the shop's tool that takes one.
const sayShopMessage = "message_customer"

// sayKeptEnv holds the word that reads what the shops keep.
const sayKeptEnv = "E2E_SAY_KEPT"

// sayMessage is a message's two fields, as a plan has them and as a shop keeps them.
type sayMessage struct {
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// sayKept reads the messages of one shop.
type sayKept struct {
	at, word string
	http     *http.Client
}

// keptAt is where the messages of a plan's shop are read, or nothing where the plan sends none.
func (p sayPlan) keptAt(shops []string, word string) (*sayKept, error) {
	if p.Keeps == nil {
		return nil, nil
	}
	if len(shops) != 1 {
		return nil, errors.New("-say: a message is kept by one shop, so the plan names {shop-one} alone")
	}
	if word == "" {
		return nil, fmt.Errorf("-say: %s reads what the shop kept, and there's none", sayKeptEnv)
	}
	u, err := url.Parse(shops[0])
	if err != nil {
		return nil, fmt.Errorf("-say: %s holds no address", sayShopsEnv)
	}
	return &sayKept{at: u.Scheme + "://" + u.Host + "/fake/calls", word: word, http: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// shopCall is one call a shop kept: a tool that acts, and what it was given.
type shopCall struct {
	Tool string
	Args json.RawMessage
}

// readShopCalls is every call the shop at at (its /fake/calls) kept, in no order: it keeps each for some days.
func readShopCalls(ctx context.Context, hc *http.Client, at, word string) ([]shopCall, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil, errors.New("what the shop kept: no address to read it at")
	}
	req.Header.Set("Authorization", "Bearer "+word)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, errors.New("what the shop kept couldn't be read")
	}
	defer resp.Body.Close()
	var out struct {
		Calls []shopCall `json:"calls"`
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("what the shop kept couldn't be read: it answered %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Calls == nil {
		return nil, errors.New("what the shop kept couldn't be read: its answer isn't a list")
	}
	return out.Calls, nil
}

// read is every message the shop has now, in no order: it keeps one for some days.
func (k *sayKept) read(ctx context.Context) ([]sayMessage, error) {
	calls, err := readShopCalls(ctx, k.http, k.at, k.word)
	if err != nil {
		return nil, err
	}
	msgs := []sayMessage{}
	for _, c := range calls {
		if c.Tool != sayShopMessage {
			continue
		}
		var m sayMessage
		if err := json.Unmarshal(c.Args, &m); err != nil {
			return nil, errors.New("the shop kept a message with no subject or text")
		}
		msgs = append(msgs, m)
	}
	return msgs, nil
}

// newSince are the messages kept after a first read: what another run left there isn't this one's.
func newSince(before, now []sayMessage) []sayMessage {
	left := slices.Clone(before)
	fresh := []sayMessage{}
	for _, m := range now {
		if i := slices.Index(left, m); i >= 0 {
			left = slices.Delete(left, i, i+1)
			continue
		}
		fresh = append(fresh, m)
	}
	return fresh
}

// judgeKept holds what the shop kept against what the plan's person asked for: the subject word for word, and their text whole,
// with anything of ours beside it and counted. The log has no word of the message; the transcript has all of them.
func (m sayMessage) judgeKept(kept []sayMessage, log, private io.Writer) error {
	for _, k := range kept {
		fmt.Fprintf(private, "  kept by the shop:\n    subject: %q\n    text: %q\n", k.Subject, k.Text)
	}
	if len(kept) != 1 {
		fmt.Fprintf(log, "    the shop kept %d messages, and one was asked for\n", len(kept))
		return fmt.Errorf("the shop kept %d messages, and one was asked for", len(kept))
	}
	k := kept[0]
	var wrong []string
	if k.Subject != m.Subject {
		wrong = append(wrong, "its subject isn't the one that was asked for")
	}
	before, after, whole := strings.Cut(k.Text, m.Text)
	if !whole {
		wrong = append(wrong, "its text isn't whole")
	}
	if len(wrong) > 0 {
		fmt.Fprintf(log, "    the shop kept one message, and %s\n", strings.Join(wrong, ", and "))
		return fmt.Errorf("the message as kept: %s", strings.Join(wrong, ", and "))
	}
	fmt.Fprintf(log, "    the shop kept one message as it was asked for, with %d characters above its text and %d below\n", utf8.RuneCountInString(before), utf8.RuneCountInString(after))
	return nil
}
