package eval

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// The Eval runs in suites (suites.json): each a few of eval.yml's steps, by
// their names, over one area (connecting an app, setting up a taf, a taf
// within its Cards, hand-offs, each recipe). What it is for is suites.json's
// first field: it gates Coach's definitions reaching every account and guards
// the security and money rules; it isn't a regression suite for words or
// plans. A change runs only the suites it touches. Of kiff/tafs, that is what
// the model sees (infra/eval-seen.sh, Tafs): the security floor whenever any
// of it changed or a security path moved, and each quality suite only when its
// own part changed. A run of every suite is the owner's to ask for.

//go:embed suites.json
var suitesJSON []byte

// Suites is the Eval's suites and which paths touch each.
type Suites struct {
	// Purpose is what the Eval is for and what it isn't: read it before adding
	// a suite, a step or a path.
	Purpose []string         `json:"purpose"`
	Suites  map[string]Suite `json:"suites"`
	// Floor is the security suites: they run whenever anything the model sees
	// of kiff/tafs changed, and whenever a security path moved, whatever else did.
	Floor []string `json:"floor"`
	// Seen maps what the model sees of kiff/tafs, item by item as
	// infra/eval-seen.sh writes it (Coach's core, Coach's tools, each skill
	// Coach uses, each definition the Eval reads), to the quality suites each
	// item touches: the first prefix an item starts with decides, and an item
	// no prefix covers touches every suite.
	Seen []PathSuites `json:"seen"`
	// Paths maps a repository's paths to the suites they touch: the first
	// prefix a path starts with decides, and none (an empty list) means the
	// path touches no suite (the apps, docs). A path no prefix covers, or a
	// repository not listed, touches every suite. kiff/tafs lists only its
	// security paths, the floor's whatever moves, and none for the rest:
	// what the model sees of it is compared by Seen, not by its paths (the
	// definitions' modules import 141 of tafs cloud's 154 files).
	Paths map[string][]PathSuites `json:"paths"`
}

// Suite is one suite: what it tests and eval.yml's steps that run it.
type Suite struct {
	About string   `json:"about"`
	Steps []string `json:"steps"`
}

// PathSuites is the suites a path prefix touches.
type PathSuites struct {
	Prefix string   `json:"prefix"`
	Suites []string `json:"suites"`
}

// All names every suite, as a run of them all is asked for.
const All = "all"

// LoadSuites reads suites.json and checks each path's suites are suites.
func LoadSuites() (Suites, error) {
	var s Suites
	if err := json.Unmarshal(suitesJSON, &s); err != nil {
		return Suites{}, fmt.Errorf("suites.json: %w", err)
	}
	known := func(where string, names []string) error {
		for _, name := range names {
			if _, ok := s.Suites[name]; !ok {
				return fmt.Errorf("suites.json: %s names no suite %q", where, name)
			}
		}
		return nil
	}
	if len(s.Purpose) == 0 {
		return Suites{}, fmt.Errorf("suites.json: no purpose")
	}
	if len(s.Floor) == 0 {
		return Suites{}, fmt.Errorf("suites.json: no security floor")
	}
	if err := known("floor", s.Floor); err != nil {
		return Suites{}, err
	}
	for _, p := range s.Seen {
		if err := known(fmt.Sprintf("seen %q", p.Prefix), p.Suites); err != nil {
			return Suites{}, err
		}
	}
	for repo, ps := range s.Paths {
		for _, p := range ps {
			if err := known(fmt.Sprintf("%s %q", repo, p.Prefix), p.Suites); err != nil {
				return Suites{}, err
			}
		}
	}
	return s, nil
}

// Tafs is the suites a change to kiff/tafs touches, sorted, or [All]: the
// quality suites of each item of what the model sees that changed (seen, as
// infra/eval-touched.sh compares two of infra/eval-seen.sh's exports), the
// security floor when any item changed, and the suites its changed paths
// touch (the security paths, the floor's, whether or not an item moved). An
// item no prefix of Seen covers touches every suite. With nothing changed
// that the model sees and no security path moved, no suite: the last passes
// carry.
func (s Suites) Tafs(seen, paths []string) []string {
	var out []string
	add := func(names []string) {
		for _, n := range names {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	for _, item := range seen {
		i := slices.IndexFunc(s.Seen, func(r PathSuites) bool { return strings.HasPrefix(item, r.Prefix) })
		if i < 0 {
			return []string{All}
		}
		add(s.Seen[i].Suites)
	}
	if len(seen) > 0 {
		add(s.Floor)
	}
	for _, n := range s.For("kiff/tafs", paths) {
		if n == All {
			return []string{All}
		}
		add([]string{n})
	}
	slices.Sort(out)
	return out
}

// Names are the suites, sorted.
func (s Suites) Names() []string {
	names := make([]string, 0, len(s.Suites))
	for n := range s.Suites {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// For is the suites a change to paths in repo touches, sorted, or [All]
// when one of them touches every suite.
func (s Suites) For(repo string, paths []string) []string {
	rules, ok := s.Paths[repo]
	if !ok {
		return []string{All}
	}
	var out []string
	for _, path := range paths {
		i := slices.IndexFunc(rules, func(r PathSuites) bool { return strings.HasPrefix(path, r.Prefix) })
		if i < 0 {
			return []string{All}
		}
		for _, n := range rules[i].Suites {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return out
}

// Asked checks a run's suites, as a dispatch names them ("connect, setup",
// or "all" or nothing for every one), and returns them as eval.yml's steps
// test them: ",connect,setup," or ",all,".
func (s Suites) Asked(asked string) (string, error) {
	var names []string
	for _, n := range strings.FieldsFunc(asked, func(r rune) bool { return r == ',' || r == ' ' }) {
		if n == All {
			return "," + All + ",", nil
		}
		if _, ok := s.Suites[n]; !ok {
			return "", fmt.Errorf("no suite %q: the suites are %s, or all", n, strings.Join(s.Names(), ", "))
		}
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return "," + All + ",", nil
	}
	slices.Sort(names)
	return "," + strings.Join(names, ",") + ",", nil
}

// EarlierRun is a completed Eval run on main, newest first, as a run of some
// suites reads it: how each of its steps ended, and the suites the changes
// since it touch (For over kiff/tafs' definition sources from its
// eval/tafs.ref to this run's, and over kiff/agents from its commit to this
// one's). NotMeasured names its steps that ended as not measured
// (infra/eval-verdict.sh's annotation): whatever such a step's conclusion
// reads, it has no verdict, so the suite has nothing to carry from that run.
type EarlierRun struct {
	ID          int64             `json:"id"`
	Steps       map[string]string `json:"steps"`
	Touched     []string          `json:"touched"`
	NotMeasured []string          `json:"not_measured,omitempty"`
}

// Carry decides a run of some suites (measured) for the Upgrade gate: each
// other suite counts when the newest earlier run that measured it passed
// every one of its steps, and nothing since touched it. A suite that ran
// there and failed stays red, and so does one that wasn't measured there: a
// step that measured nothing is never a pass, and an older pass doesn't stand
// in for it. A change since sends it back to be run. It
// returns the run each suite was carried from, and why the ones that
// weren't fell short, so a run that counts names where each verdict came
// from.
func (s Suites) Carry(measured []string, runs []EarlierRun) (from map[string]int64, short map[string]string) {
	from, short = map[string]int64{}, map[string]string{}
	for _, name := range s.Names() {
		if slices.Contains(measured, name) {
			continue
		}
		short[name] = "no earlier run on main measured it"
		for _, r := range runs {
			ran, passed, measured := false, true, true
			for _, step := range s.Suites[name].Steps {
				if slices.Contains(r.NotMeasured, step) {
					ran, passed, measured = true, false, false
					continue
				}
				switch r.Steps[step] {
				case "", "skipped":
				case "success":
					ran = true
				default:
					ran, passed = true, false
				}
			}
			if !ran {
				continue
			}
			switch {
			case slices.Contains(r.Touched, All) || slices.Contains(r.Touched, name):
				short[name] = fmt.Sprintf("changed since run %d measured it", r.ID)
			case !measured:
				short[name] = fmt.Sprintf("it wasn't measured in run %d", r.ID)
			case !passed:
				short[name] = fmt.Sprintf("it failed in run %d", r.ID)
			default:
				delete(short, name)
				from[name] = r.ID
			}
			break
		}
	}
	return from, short
}

// CarriedSteps are the steps of the asked suites a dispatch skips, because
// they are green already (a pass isn't run again until something it depends
// on changes): each passed in the newest earlier run that
// ran it, measured there, and nothing since touched its suite. A step is
// carried on its own, so a suite whose other step is red runs that step alone.
// A step that newest run skipped is read from the run before (a step carried
// there was skipped too), and one that run didn't measure, failed or that a
// change since touched is run again. asked is the suites as Asked gives them,
// All for every suite. It returns the run each carried step passed in.
func (s Suites) CarriedSteps(asked []string, runs []EarlierRun) map[string]int64 {
	carried := map[string]int64{}
	for _, name := range s.Names() {
		if !slices.Contains(asked, All) && !slices.Contains(asked, name) {
			continue
		}
		for _, step := range s.Suites[name].Steps {
			for _, r := range runs {
				measured := !slices.Contains(r.NotMeasured, step)
				end := r.Steps[step]
				if measured && (end == "" || end == "skipped") {
					continue // not run there: an older run decides
				}
				if measured && end == "success" && !slices.Contains(r.Touched, All) && !slices.Contains(r.Touched, name) {
					carried[step] = r.ID
				}
				break
			}
		}
	}
	return carried
}
