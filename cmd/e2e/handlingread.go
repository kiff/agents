package main

import (
	"github.com/kiff/agents/cmd/internal/testaccount"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// -handling-read is a one-off on the test account: each of its own tafs'
// running list ("What I'm handling", tafs' docs/chat.md), read through tafs
// cloud's API on the account's session alone, with the GET the apps make when
// a chat opens (GET /v1/tafs/{id}/conversation). It's the read that shows the
// list served to the test account only, and absent while its switch is off.
//
// It prints fields and counts only: whether each answer had the `handling`
// field, how many items, their kinds and states (closed lists, matched whole;
// any other is "other", never printed), how many have an item, a line and a
// since that parses, whether the order holds (what needs the person first,
// then each newest first), and `more`. Never a taf's or an item's id, a line's
// words, a since's time, a message or a name. A read that fails says only its
// status. No phone key: a read signs nothing.
//
// The read is the apps' own: opening a chat sends what waits in it and a
// week-one note that's due, the same as the owner opening it on the phone.

// handlingKinds and handlingStates are the values tafs cloud serves for an
// item's kind and state (tafs' runtime/src/cloud/handling.ts).
var (
	handlingKinds  = map[string]bool{"case": true, "run": true}
	handlingStates = map[string]bool{"waiting_on_you": true, "working": true, "waiting_on_them": true}
)

// handlingTally is what the read found, counts only.
type handlingTally struct {
	tafs       int
	unread     map[string]int
	present    int
	absent     int
	items      int
	kinds      map[string]int
	states     map[string]int
	noItem     int
	noLine     int
	badSince   int
	outOfOrder int
	more       int
	withMore   int
	badMore    int
}

func newHandlingTally() *handlingTally {
	return &handlingTally{unread: map[string]int{}, kinds: map[string]int{}, states: map[string]int{}}
}

// handlingItem is one item as read: its fields' values are counted, never kept.
type handlingItem struct {
	Item  string `json:"item"`
	Kind  string `json:"kind"`
	State string `json:"state"`
	Line  string `json:"line"`
	Since string `json:"since"`
}

// add counts one answer's list: present is whether it had the field.
func (t *handlingTally) add(present bool, items []handlingItem, more *float64) {
	if !present {
		t.absent++
		return
	}
	t.present++
	t.items += len(items)
	// The order: what needs the person first, then the rest; within each, newest first. The state order is checked on
	// every pair; the time order only where both sinces parse.
	first := func(s string) int {
		if s == "waiting_on_you" {
			return 0
		}
		return 1
	}
	var prevAt time.Time
	for i := range items {
		it := &items[i]
		t.kinds[closed(handlingKinds, it.Kind)]++
		t.states[closed(handlingStates, it.State)]++
		if strings.TrimSpace(it.Item) == "" {
			t.noItem++
		}
		if strings.TrimSpace(it.Line) == "" {
			t.noLine++
		}
		at, err := time.Parse(time.RFC3339Nano, it.Since)
		if err != nil {
			t.badSince++
			at = time.Time{}
		}
		if i > 0 {
			a, b := first(items[i-1].State), first(it.State)
			if a > b || a == b && !at.IsZero() && !prevAt.IsZero() && at.After(prevAt) {
				t.outOfOrder++
			}
		}
		prevAt = at
	}
	switch {
	case more == nil || *more < 0 || *more != float64(int(*more)):
		t.badMore++
	case *more > 0:
		t.more += int(*more)
		t.withMore++
	}
}

func (t *handlingTally) print(out io.Writer) {
	line := func(m map[string]int) string {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] || m[keys[i]] == m[keys[j]] && keys[i] < keys[j] })
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s %d", k, m[k])
		}
		if len(parts) == 0 {
			return "none"
		}
		return strings.Join(parts, ", ")
	}
	fmt.Fprintf(out, "handling-read: tafs %d (chats not read: %s)\n", t.tafs, line(t.unread))
	fmt.Fprintf(out, "handling-read: answers with the handling field: %d; without it: %d\n", t.present, t.absent)
	fmt.Fprintf(out, "handling-read: items %d (kinds: %s; states: %s)\n", t.items, line(t.kinds), line(t.states))
	fmt.Fprintf(out, "handling-read: items with no item id: %d; with no line: %d; whose since doesn't parse: %d\n", t.noItem, t.noLine, t.badSince)
	fmt.Fprintf(out, "handling-read: items out of order (needs-you first, then newest first): %d\n", t.outOfOrder)
	fmt.Fprintf(out, "handling-read: more: %d in all, on %d tafs; lists whose more is missing or not a count: %d\n", t.more, t.withMore, t.badMore)
}

// runHandlingRead is -handling-read, on the account's session alone. It
// makes only GETs, which KIFF never asks a device to sign
// (testaccount.SignedPath), so it takes no phone key.
func runHandlingRead(ctx context.Context, apiBase, cloudBase string, cfg config, out io.Writer) error {
	if cfg.session == "" {
		return errors.New("-handling-read: E2E_KIFF_SESSION is required")
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	me, err := testaccount.KIFFSession(apiBase, cfg.session, "", nil, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return errors.New("handling-read: KIFF didn't take the phone's session")
	}
	cloud := &client{Base: strings.TrimRight(cloudBase, "/"), HTTP: hc, Auth: bearerAuth(cfg.session)}
	t, err := readHandling(ctx, cloud)
	if t != nil {
		t.print(out)
	}
	return err
}

// readHandling reads each of the account's tafs' chat and counts its list.
func readHandling(ctx context.Context, cloud *client) (*handlingTally, error) {
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs", nil)
	if err != nil {
		return nil, errors.New("handling-read: the tafs: not answered")
	}
	if a.Err() != nil {
		return nil, fmt.Errorf("handling-read: the tafs: %d", a.Status)
	}
	var list struct {
		Tafs []struct {
			ID string `json:"id"`
		} `json:"tafs"`
	}
	if json.Unmarshal([]byte(a.Raw), &list) != nil {
		return nil, errors.New("handling-read: the tafs: not the list's shape")
	}
	t := newHandlingTally()
	for _, taf := range list.Tafs {
		if taf.ID == "" {
			continue
		}
		t.tafs++
		c, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs/"+url.PathEscape(taf.ID)+"/conversation", nil)
		switch {
		case err != nil:
			t.unread["not answered"]++
			continue
		case c.Err() != nil:
			t.unread[fmt.Sprint(c.Status)]++
			continue
		}
		var chat struct {
			Handling *[]handlingItem `json:"handling"`
			More     *float64        `json:"more"`
		}
		if json.Unmarshal([]byte(c.Raw), &chat) != nil {
			t.unread["not the chat's shape"]++
			continue
		}
		if chat.Handling == nil {
			t.add(false, nil, nil)
			continue
		}
		t.add(true, *chat.Handling, chat.More)
	}
	return t, nil
}
