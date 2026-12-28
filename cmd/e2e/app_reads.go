package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// -app-reads makes the reads an app makes for Home and for Connect apps, as the
// test account's person, several at once and twice over, with no model and
// nothing written. tafs cloud says in its own log what memory each copy took;
// the run says in which minutes to look, and how full the account is, since a
// quick answer on an empty one says nothing of a full one.

// homeReads are what an app asks tafs cloud for as Home opens.
var homeReads = []string{"/v1/home?can=phone_line,reconnect", "/v1/brief", "/v1/ready", "/v1/usage/balance"}

const connectApps = "/v1/connect/apps"

// logosAtOnce is how many logos load side by side as the list of apps is drawn.
const logosAtOnce = 8

var logoPath = regexp.MustCompile(`/v1/logos/[0-9a-f]{32}`)

// appRead is one read's answer: how it ended, how long it took and what it held.
type appRead struct {
	path   string
	status int
	took   time.Duration
	body   string
	err    error
}

func (r appRead) failed() bool { return r.err != nil || r.status != http.StatusOK }

// readTogether reads every path, at most atOnce side by side, in the paths' order.
func readTogether(ctx context.Context, cloud *client, paths []string, atOnce int) []appRead {
	reads := make([]appRead, len(paths))
	slots := make(chan struct{}, atOnce)
	var wg sync.WaitGroup
	for i, p := range paths {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			began := time.Now()
			a, err := cloud.Do(ctx, http.MethodGet, p, nil)
			reads[i] = appRead{path: p, status: a.Status, took: time.Since(began), body: a.Raw, err: err}
		})
	}
	wg.Wait()
	return reads
}

// appReads is the reads, twice over. An error is a read that didn't come back
// whole: a minute with one in it isn't a minute to take a figure from.
func appReads(ctx context.Context, cloud *client, now func() time.Time, out io.Writer) error {
	failed := 0
	say := func(r appRead) {
		name, _, _ := strings.Cut(r.path, "?")
		if r.failed() {
			failed++
			fmt.Fprintf(out, "  not read: %s: status %d, after %d ms\n", name, r.status, r.took.Milliseconds())
			return
		}
		fmt.Fprintf(out, "  read: %s: %d ms, %d KB\n", name, r.took.Milliseconds(), (len(r.body)+1023)/1024)
	}
	for round := 1; round <= 2; round++ {
		fmt.Fprintf(out, "round %d, from %s UTC\n", round, now().UTC().Format("15:04:05"))
		home := readTogether(ctx, cloud, homeReads, len(homeReads))
		for _, r := range home {
			say(r)
		}
		if n, ok := listed(home[0].body, "tafs"); ok {
			fmt.Fprintf(out, "  Home lists %d tafs\n", n)
		} else {
			fmt.Fprintln(out, "  how many tafs Home lists couldn't be read")
		}
		apps := readTogether(ctx, cloud, []string{connectApps}, 1)[0]
		say(apps)
		logos := logoPath.FindAllString(apps.body, -1)
		slices.Sort(logos)
		logos = slices.Compact(logos)
		var slowest time.Duration
		missing := 0
		for _, r := range readTogether(ctx, cloud, logos, logosAtOnce) {
			slowest = max(slowest, r.took)
			if r.failed() {
				missing++
			}
		}
		fmt.Fprintf(out, "  logos: %d named, %d not given, %d at once, the slowest %d ms\n", len(logos), missing, logosAtOnce, slowest.Milliseconds())
		fmt.Fprintf(out, "round %d, to %s UTC\n", round, now().UTC().Format("15:04:05"))
	}
	fmt.Fprintln(out, "Not shown by this run: the memory each copy took, which is in tafs cloud's own log for these minutes, and whether a logo was drawn or was kept from before.")
	if failed > 0 {
		return fmt.Errorf("%d reads of Home and Connect apps didn't come back whole", failed)
	}
	return nil
}

// listed is how many entries the list under key holds, and whether there is one.
func listed(body, key string) (int, bool) {
	var o map[string]json.RawMessage
	var l []json.RawMessage
	if json.Unmarshal([]byte(body), &o) != nil || json.Unmarshal(o[key], &l) != nil || l == nil {
		return 0, false
	}
	return len(l), true
}

// runAppReads is the mode on the test stack.
func runAppReads(ctx context.Context, env func(string) string, out *redacting) error {
	if env("E2E_STACK") != "test" {
		return errors.New("-app-reads runs on the test stack alone: E2E_STACK=test")
	}
	_, chat, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	return appReads(ctx, chat.cloud(), time.Now, out)
}
