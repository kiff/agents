package run

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Reporting is runs, reporting each run that ends having used AI (its Cost)
// to KIFF once: on the Put that moves it to a final status, from whichever
// path (the run itself, a cancel, the sweep). KIFF keeps one row per run and
// works out its credits from the report, so a run's usage outlives the run,
// which its agent's keep rules may delete. A report that fails never fails
// the Put: it's kept on the run (UsageTries, UsageRetry), and the sweep
// sends it again (Again) after each of UsageWaits, until KIFF takes it.
type Reporting struct {
	Runs
	// Report sends r's usage report. KIFF keeps a run's first report, so
	// sending one again changes nothing.
	Report func(ctx context.Context, r Run) error
	// Log, when set, hears of a report that failed.
	Log func(msg string, err error)
	// Now is the clock a kept report's next try is set by; nil is time.Now.
	Now func() time.Time
}

// UsageWaits is how long a usage report KIFF didn't take waits before each
// of its tries again, as a note does. Past the last it's given up, and the
// run's usage isn't counted.
var UsageWaits = [...]time.Duration{5 * time.Minute, 20 * time.Minute, time.Hour}

// Reported reports whether a run as r is reported: it ended, having used AI.
// One that used none (refused before its first turn) isn't counted, so it
// isn't reported, unless KIFF holds money for it (model.Plan.RunMicroUSD): its
// report is what lets that go.
func Reported(r Run) bool {
	return r.Status.Final() && (r.Cost > 0 || r.Plan.RunMicroUSD > 0)
}

// Put is Runs.Put, then the report when next has just ended.
func (rp Reporting) Put(ctx context.Context, prev, next Run) error {
	if err := rp.Runs.Put(ctx, prev, next); err != nil {
		return err
	}
	if rp.Report == nil || prev.Status.Final() || !Reported(next) {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	if err := rp.Report(ctx, next); err != nil {
		rp.log("run: a usage report was not sent; it's kept and sent again", err)
		// Kept on the run as stored, not as next: the Runs under this one
		// may have stored more on the same move (a note still owed), and a
		// write from next would drop it at the same version.
		r := next
		if stored, err := rp.Runs.Get(ctx, next.Tenant, next.ID); err == nil {
			r = stored
		} else {
			// Kept from next: if the run changed under it, the write conflicts and
			// keep reads it again; if it can't, the report isn't kept.
			rp.log("run: a run was not read again to keep its usage report; it's kept as it was put", err)
		}
		if err := rp.keep(ctx, r, 1); err != nil {
			rp.log("run: a usage report was not kept; it isn't sent again", err)
		}
	}
	return nil
}

// ErrNotTaken is Again's answer when KIFF didn't take the report: it's kept
// for its next try, or given up past its last. The sweep sends no other
// report until its next look (Sweeper.Usage).
var ErrNotTaken = errors.New("run: KIFF didn't take the usage report")

// DeleteAgent is Runs.DeleteAgent, after what the agent's runs still owe KIFF is sent: a report that waits for its next try, and
// what an open run has used so far, as a run cancelled now. The agent's key goes with it (server's removeAgent ends it after
// this), so this is the last time any of it can be said. A removal never fails or waits for it: at the first report KIFF doesn't
// take, that one and the rest are given up, and the log says how many.
func (rp Reporting) DeleteAgent(ctx context.Context, tenant, agent string) error {
	if rp.Report != nil {
		if owed, err := rp.owed(ctx, tenant, agent); err != nil {
			rp.log(UsageGivenUp+": its agent is removed, and its runs weren't read", err)
		} else {
			for i, r := range owed {
				if err := rp.Report(ctx, r); err != nil {
					rp.log(UsageGivenUp+": its agent is removed", fmt.Errorf("%d not sent: %w", len(owed)-i, err))
					break
				}
			}
		}
	}
	return rp.Runs.DeleteAgent(ctx, tenant, agent)
}

// UsageGivenUp begins every line that says a run's usage won't be counted. An alarm reads it.
const UsageGivenUp = "run: a usage report was given up"

// owed are the agent's runs whose usage KIFF hasn't been told, as they're to be told.
func (rp Reporting) owed(ctx context.Context, tenant, agent string) ([]Run, error) {
	runs, err := rp.Runs.List(ctx, tenant, agent, 0)
	if err != nil {
		return nil, err
	}
	now := time.Now
	if rp.Now != nil {
		now = rp.Now
	}
	var owed []Run
	for _, r := range runs {
		if !r.Status.Final() {
			r.Status, r.Ended = Cancelled, now().UTC()
		} else if r.UsageTries == 0 {
			continue // told, or nothing to tell
		}
		if Reported(r) {
			owed = append(owed, r)
		}
	}
	return owed, nil
}

// Again sends r's kept report again, from the sweep. Taken, it's no longer
// kept; not taken, it waits for its next try, or is given up past the last,
// and Again answers ErrNotTaken.
func (rp Reporting) Again(ctx context.Context, r Run) error {
	if rp.Report == nil || !Reported(r) {
		return rp.keep(ctx, r, 0)
	}
	if err := rp.Report(ctx, r); err != nil {
		tries := r.UsageTries + 1
		if r.UsageTries >= len(UsageWaits) {
			rp.log(UsageGivenUp+" after its last try", err)
			tries = 0
		} else {
			rp.log("run: a usage report was not sent again; it's kept", err)
		}
		if err := rp.keep(ctx, r, tries); err != nil {
			return err
		}
		return ErrNotTaken
	}
	return rp.keep(ctx, r, 0)
}

// keep stores r's report as owed for its tries-th time (0: not owed). A run
// changed since it was read (its note kept on the same Put, say) is read
// again and kept as it is now, so neither loses the other's retry; a run
// deleted since is left alone.
func (rp Reporting) keep(ctx context.Context, r Run, tries int) error {
	now := time.Now
	if rp.Now != nil {
		now = rp.Now
	}
	for range keepTries {
		next := r.clone()
		next.UsageTries, next.UsageRetry = tries, time.Time{}
		if tries > 0 {
			next.UsageRetry = now().UTC().Add(UsageWaits[tries-1])
		}
		if next.UsageTries == r.UsageTries && next.UsageRetry.Equal(r.UsageRetry) {
			return nil
		}
		next.Version, next.Updated = r.Version+1, now().UTC()
		err := rp.Runs.Put(ctx, r, next)
		switch {
		case errors.Is(err, ErrNotFound):
			return nil
		case !errors.Is(err, ErrConflict):
			return err
		}
		fresh, err := rp.Runs.Get(ctx, r.Tenant, r.ID)
		switch {
		case errors.Is(err, ErrNotFound):
			return nil
		case err != nil:
			return err
		}
		r = fresh
	}
	return nil
}

// keepTries is how many times keep reads a run that moved on again.
const keepTries = 3

func (rp Reporting) log(msg string, err error) {
	if rp.Log != nil {
		rp.Log(msg, err)
	}
}
