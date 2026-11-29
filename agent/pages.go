package agent

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kiff/agents/tool"
)

// A run's pages on each site, kept prudent: the pages an ask needs, at a
// person's pace, and never a catalogue walked (the owner's rule for every
// shop, 29 Nov). The run loop holds every taf to it, whatever its own
// instructions say; planque holds each connection to it too.

// MaxOpensPerSite is how many pages a run may open on one site. Past it, a
// call that would open another is refused back unmade, with words to stop
// and say what was found.
const MaxOpensPerSite = 20

// PageGap is the least time between two page opens on the same site in a
// run: a person's pace, never a crawler's (a variable for tests).
var PageGap = 3 * time.Second

// AfterPageBudget is what a call that would open one page too many on a site
// gets back, unmade.
var AfterPageBudget = fmt.Sprintf("Not made: this run has opened %d pages on this site, the most one ask may. ", MaxOpensPerSite) +
	"Stop here, and tell the person what you found and that you stopped at that limit. Don't open more pages on this site in this run."

// pageOf is the site and address a browser call opens, and whether it opens
// a page: a browse_open always does; a browse_read does when its address
// isn't the page its lane read or opened last (a read of the rest of the same
// page opens nothing new). Any other tool opens none.
func pageOf(name string, input json.RawMessage, last string) (site, address string, opens bool) {
	if BrowserLane(name) == "" {
		return "", "", false
	}
	var in struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(input, &in) != nil || in.URL == "" {
		return "", "", false
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.Hostname() == "" {
		return "", "", false
	}
	site = strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	// The same page with or without "www." and in any case of host is one
	// address; a fragment is the same page.
	u.Host = strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	u.Fragment = ""
	address = u.String()
	switch {
	case strings.HasPrefix(name, "browse_open_"):
		return site, address, true
	case strings.HasPrefix(name, "browse_read_"):
		return site, address, address != last
	}
	return site, address, false
}

// pageBudget is a run's page opens: how many on each site, the address each lane
// read last, and when each site last had a page opened.
type pageBudget struct {
	mu     sync.Mutex
	opens  map[string]int
	last   map[string]string
	opened map[string]time.Time
}

func newPageBudget() *pageBudget {
	return &pageBudget{opens: map[string]int{}, last: map[string]string{}, opened: map[string]time.Time{}}
}

// over says a call would open one page past the run's budget on its site.
func (p *pageBudget) over(name string, input json.RawMessage) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	site, _, opens := pageOf(name, input, p.last[BrowserLane(name)])
	return opens && p.opens[site] >= MaxOpensPerSite
}

// pace waits, before a call that opens a page, until PageGap has passed
// since the last page opened on its site in this run.
func (p *pageBudget) pace(name string, input json.RawMessage, now func() time.Time, sleep func(time.Duration)) {
	p.mu.Lock()
	site, _, opens := pageOf(name, input, p.last[BrowserLane(name)])
	var wait time.Duration
	if opens {
		if at, ok := p.opened[site]; ok {
			wait = PageGap - now().Sub(at)
		}
	}
	p.mu.Unlock()
	if wait > 0 {
		sleep(wait)
	}
}

// saw counts a call that was made and sent (not refused back, not a busy
// connection's): a page it opened counts toward its site, and its address is
// its lane's last.
func (p *pageBudget) saw(name string, input json.RawMessage, sent bool, at time.Time) {
	if !sent {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	lane := BrowserLane(name)
	site, address, opens := pageOf(name, input, p.last[lane])
	if address == "" {
		return
	}
	if opens {
		p.opens[site]++
		p.opened[site] = at
	}
	p.last[lane] = address
}

// pageSent says a result's page was opened: sent, and not refused, held or
// turned back by a busy connection.
func pageSent(r tool.Result) bool {
	return r.State != tool.StateRefused && r.State != tool.StateBusy && r.State != tool.StateHeld
}
