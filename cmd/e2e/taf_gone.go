package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/tool/kiff"
)

// tafRemoveCalls is how often a taf's Delete is asked for: tafs cloud says which of its steps are left, and goes on with them.
const tafRemoveCalls = 3

// listedTaf is one taf of the account as tafs cloud lists it to its person.
type listedTaf struct {
	ID    string `json:"id"`
	Agent string `json:"kiff_agent"`
	// NextRun is there for a taf with a timetable.
	NextRun json.RawMessage `json:"next_run"`
}

func (l listedTaf) timed() bool { return len(l.NextRun) > 0 && string(l.NextRun) != "null" }

func listedTafs(ctx context.Context, cloud *client) ([]listedTaf, error) {
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs", nil)
	if err == nil {
		err = a.Err()
	}
	var out struct {
		Tafs *[]listedTaf `json:"tafs"`
	}
	if err == nil {
		err = json.Unmarshal([]byte(a.Raw), &out)
	}
	if err == nil && out.Tafs == nil {
		err = errors.New("the answer has no list")
	}
	if err != nil {
		return nil, fmt.Errorf("the account's tafs can't be read: %w", err)
	}
	return *out.Tafs, nil
}

// removeTaf is a person's Delete of one taf, signed by their phone. tafs cloud ends its connections, archives it in KIFF and
// frees its name, and says when all of it is done.
func removeTaf(ctx context.Context, sealed *client, id string) error {
	var failed []string
	for range tafRemoveCalls {
		a, err := sealed.Do(ctx, http.MethodDelete, "/v1/tafs/"+url.PathEscape(id), nil)
		if err == nil {
			err = a.Err()
		}
		if err != nil {
			return err
		}
		var got struct {
			Done   bool     `json:"done"`
			Failed []string `json:"failed"`
		}
		if err := json.Unmarshal([]byte(a.Raw), &got); err != nil {
			return err
		}
		if got.Done {
			return nil
		}
		failed = got.Failed
	}
	return fmt.Errorf("after %d calls these are left: %v", tafRemoveCalls, failed)
}

// takeTafAway takes a run's own taf off both lists, tafs cloud's and KIFF's, and reads both after. One left on tafs cloud's
// alone keeps its name there, and a later run's taf finds it taken.
func takeTafAway(ctx context.Context, cloud, sealed, kiffc *client, agent string) error {
	tafs, err := listedTafs(ctx, cloud)
	if err != nil {
		return err
	}
	for _, l := range tafs {
		if l.Agent == agent {
			if err := removeTaf(ctx, sealed, l.ID); err != nil {
				return fmt.Errorf("tafs cloud: %w", err)
			}
		}
	}
	// A taf that was never handed over is KIFF's alone.
	c, err := testaccount.Sweep(ctx, kiffc, []string{agent})
	if err != nil {
		return err
	}
	if c.Left() > 0 {
		return errors.New("it's still on the account in KIFF")
	}
	if tafs, err = listedTafs(ctx, cloud); err != nil {
		return err
	}
	for _, l := range tafs {
		if l.Agent == agent {
			return errors.New("it's still in tafs cloud's list")
		}
	}
	return nil
}

// runFinishedTafs is -finished-tafs: on the test stack's account alone (sayPin), the tafs that KIFF has archived already and
// tafs cloud still lists.
func runFinishedTafs(ctx context.Context, env func(string) string, most int, out *redacting) error {
	if env("E2E_STACK") != "test" {
		return errors.New("-finished-tafs runs on the test stack alone: E2E_STACK=test")
	}
	t, chat, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	owner, err := testaccount.SetUpOwnerPhone(ctx, kiff.APIURL, t.cfg.planque, t.cfg.session, t.cfg.phone, env("E2E_APPROVAL_KEY"), t.hc)
	if err != nil {
		return err
	}
	t.kiff, t.phone = owner.KIFF, owner.Phone
	hideAccount(out, t.phone)
	return finishedTafs(ctx, chat.cloud(), t.sealed(), t.kiff, most, out)
}

// finishedTafs removes up to most of them, one at a time, and stops at the first that isn't removed whole. A taf that KIFF
// still lets work stays, and so do one with a timetable, one that names no agent of KIFF's, and Coach. Both lists are read
// again at the end. The log is public: counts, never a taf's id or name.
func finishedTafs(ctx context.Context, cloud, sealed, kiffc *client, most int, out io.Writer) error {
	if most < 1 {
		return errors.New("-finished-tafs: say how many at most")
	}
	before, err := listedTafs(ctx, cloud)
	if err != nil {
		return err
	}
	works, setup, err := testaccount.PhoneAccess(ctx, kiffc)
	if err != nil {
		return err
	}
	if setup == "" || !works[setup] {
		return errors.New("nothing was done: KIFF's list of the account lacks Coach, so it isn't taken for whole")
	}
	var finished []listedTaf
	stay := map[string]bool{}
	timed := 0
	for _, l := range before {
		switch {
		case l.ID == "":
			return errors.New("nothing was done: a taf in the list has no id")
		case l.Agent == "" || works[l.Agent]:
			stay[l.ID] = true
		case l.timed():
			stay[l.ID] = true
			timed++
		default:
			finished = append(finished, l)
		}
	}
	fmt.Fprintf(out, "before: %d tafs listed, %d of them archived in KIFF; %d stay, %d of those for their timetable\n", len(before), len(finished)+timed, len(stay), timed)
	gone := map[string]bool{}
	for _, l := range finished[:min(most, len(finished))] {
		if err := removeTaf(ctx, sealed, l.ID); err != nil {
			return fmt.Errorf("stopped after %d: %w", len(gone), err)
		}
		gone[l.ID] = true
	}
	after, err := listedTafs(ctx, cloud)
	if err != nil {
		return err
	}
	for _, l := range after {
		delete(stay, l.ID)
		if gone[l.ID] {
			return errors.New("a taf that was removed is still listed")
		}
	}
	if len(stay) > 0 {
		return fmt.Errorf("%d tafs that were to stay are gone", len(stay))
	}
	worksAfter, _, err := testaccount.PhoneAccess(ctx, kiffc)
	if err != nil {
		return err
	}
	for a := range works {
		if !worksAfter[a] {
			return errors.New("a taf that KIFF let work before is archived now")
		}
	}
	fmt.Fprintf(out, "removed: %d\nafter: %d tafs listed, %d still to remove\n", len(gone), len(after), len(finished)-len(gone))
	return nil
}
