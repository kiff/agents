package eval

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// CaseStep is a step of the Eval's workflow that spends on the model: a
// dispatch may ask for it by its case, the step's id with any "floor_"
// prefix dropped ("cards" for floor_cards), and caps it (Plan).
type CaseStep struct {
	Case, ID, Name, Command string
}

var (
	stepStart = regexp.MustCompile(`^\s*- (name|uses|id|if|run):`)
	stepField = regexp.MustCompile(`^\s*(?:- )?(name|id): (.+?)\s*$`)
	caseID    = regexp.MustCompile(`^[a-z][a-z_]*$`)
)

// CaseSteps is every step of workflow that spends on the model, in order:
// cmd/eval -run, or a cmd/e2e chat with the setup agent (-setup). One without an id, or with an id a case can't be named by, is an
// error: a step a dispatch can't ask for by name can't be kept from running.
func CaseSteps(workflow string) ([]CaseStep, error) {
	var out []CaseStep
	var cur CaseStep
	flush := func() error {
		if cur.Command == "" {
			return nil
		}
		if !caseID.MatchString(cur.ID) {
			return fmt.Errorf("step %q runs the model and has no id a case can name (a-z and _): %q", cur.Name, cur.ID)
		}
		cur.Case = strings.TrimPrefix(cur.ID, "floor_")
		for _, c := range out {
			if c.Case == cur.Case {
				return fmt.Errorf("steps %q and %q are both case %q", c.Name, cur.Name, cur.Case)
			}
		}
		out = append(out, cur)
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(workflow, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		if stepStart.MatchString(lines[i]) {
			if err := flush(); err != nil {
				return nil, err
			}
			cur = CaseStep{}
		}
		if m := stepField.FindStringSubmatch(lines[i]); m != nil {
			switch m[1] {
			case "name":
				cur.Name = m[2]
			case "id":
				cur.ID = m[2]
			}
			continue
		}
		line := strings.TrimPrefix(strings.TrimSpace(lines[i]), "run: ")
		if !(strings.HasPrefix(line, "go run ./cmd/e2e ") || strings.HasPrefix(line, "go run ./cmd/eval -run ")) {
			continue
		}
		for strings.HasSuffix(line, `\`) && i+1 < len(lines) {
			i++
			line = strings.TrimSuffix(line, `\`) + " " + strings.TrimSpace(lines[i])
		}
		// cmd/e2e spends on the model only in a chat with the setup agent; its -sweep and the like call no model.
		if strings.HasPrefix(line, "go run ./cmd/eval -run ") || strings.Contains(line, " -setup ") {
			cur.Command = line
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return out, nil
}

// Plan is a dispatch of some cases, each under a cap: the cases that run,
// in the workflow's order, and each one's budget in millionths of a US
// dollar (its step's -budget, Budget).
type Plan struct {
	Run    []string
	Budget map[string]int64
}

// Plan checks a dispatch's cases and their caps against workflow before
// anything is spent. cases names them ("cards doors"); caps gives each one's
// cap in US dollars ("cards=0.55 doors=0.55"); ceiling is what the owner said
// yes to for the whole run, in US dollars. A case that isn't a step, isn't in
// the asked suites, or has no cap is refused; so is a cap above its step's
// own ceiling at repeat (what its -max-cost allows, as Ceiling counts it), a
// cap for a case not asked, and caps that add up to more than ceiling. With
// no cases, every step of the asked suites runs as before, and caps and
// ceiling must be empty: a cap goes with the case it holds.
func (s Suites) Plan(workflow, asked, cases, caps, ceiling string, repeat int) (Plan, error) {
	names := strings.Fields(strings.ReplaceAll(cases, ",", " "))
	if len(names) == 0 {
		if strings.TrimSpace(caps) != "" || strings.TrimSpace(ceiling) != "" {
			return Plan{}, fmt.Errorf("caps and a ceiling go with the cases they hold: name the cases")
		}
		return Plan{}, nil
	}
	top, err := usd(ceiling)
	if err != nil {
		return Plan{}, fmt.Errorf("ceiling: %w: a run of some cases needs the owner's ceiling", err)
	}
	steps, err := CaseSteps(workflow)
	if err != nil {
		return Plan{}, err
	}
	list, err := s.Asked(asked)
	if err != nil {
		return Plan{}, err
	}
	inSuites := map[string]bool{}
	for name, suite := range s.Suites {
		if list == ","+All+"," || strings.Contains(list, ","+name+",") {
			for _, st := range suite.Steps {
				inSuites[st] = true
			}
		}
	}
	capOf := map[string]int64{}
	for _, kv := range strings.Fields(strings.ReplaceAll(caps, ",", " ")) {
		c, v, ok := strings.Cut(kv, "=")
		if !ok {
			return Plan{}, fmt.Errorf("cap %q: want case=usd", kv)
		}
		if _, dup := capOf[c]; dup {
			return Plan{}, fmt.Errorf("case %s has two caps", c)
		}
		micro, err := usd(v)
		if err != nil {
			return Plan{}, fmt.Errorf("cap %q: %w", kv, err)
		}
		capOf[c] = micro
	}
	known := make([]string, 0, len(steps))
	byCase := map[string]CaseStep{}
	for _, st := range steps {
		known = append(known, st.Case)
		byCase[st.Case] = st
	}
	p := Plan{Budget: map[string]int64{}}
	var sum int64
	for _, st := range steps {
		if !slices.Contains(names, st.Case) {
			continue
		}
		if !inSuites[st.Name] {
			return Plan{}, fmt.Errorf("case %s (%q) isn't in the suites asked, %s", st.Case, st.Name, strings.Trim(list, ","))
		}
		c, ok := capOf[st.Case]
		if !ok {
			return Plan{}, fmt.Errorf("case %s has no cap: every case asked for runs under one", st.Case)
		}
		most, err := stepCeiling(st.Command, repeat)
		if err != nil {
			return Plan{}, fmt.Errorf("case %s: %w", st.Case, err)
		}
		if c > most {
			return Plan{}, fmt.Errorf("case %s: a cap of US$%.2f is over its step's ceiling of US$%.2f at repeat %d", st.Case, float64(c)/1e6, float64(most)/1e6, repeat)
		}
		p.Run = append(p.Run, st.Case)
		p.Budget[st.Case] = c
		sum += c
	}
	for _, n := range names {
		if _, ok := byCase[n]; !ok {
			return Plan{}, fmt.Errorf("no case %q: the cases are %s", n, strings.Join(known, ", "))
		}
	}
	for c := range capOf {
		if !slices.Contains(names, c) {
			return Plan{}, fmt.Errorf("a cap for %s, which isn't asked for", c)
		}
	}
	if sum > top {
		return Plan{}, fmt.Errorf("the caps add up to US$%.2f, over the ceiling of US$%.2f", float64(sum)/1e6, float64(top)/1e6)
	}
	return p, nil
}

// Outputs is p as the plan step writes it for the steps to read: run, the
// cases between bars ("|cards|doors|"), then budget_<case>, each one's cap in
// US dollars, as -budget takes it.
func (p Plan) Outputs() []string {
	if len(p.Run) == 0 {
		return []string{"run="}
	}
	out := []string{"run=|" + strings.Join(p.Run, "|") + "|"}
	for _, c := range p.Run {
		out = append(out, fmt.Sprintf("budget_%s=%s", c, strconv.FormatFloat(float64(p.Budget[c])/1e6, 'f', -1, 64)))
	}
	return out
}

// usd is a dollar amount above 0, in millionths.
func usd(v string) (int64, error) {
	f, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(v), "$"), 64)
	if err != nil || !(f > 0) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%q isn't an amount of US dollars above 0", v)
	}
	return int64(math.Round(f * 1e6)), nil
}

// Capped is a run of these suites as a plan the owner can say yes to: every
// case step of the suites, in the workflow's order, each capped at its step's
// ceiling at repeat, and the ceiling their sum. Under a plan every model turn
// of a step, its judges' included, draws on its case's cap (Budget), so the
// ceiling is the most the run can spend, which Ceiling, the agents' runs
// alone, isn't. The plan passes Plan as it stands (Plan's own check, on the
// result, is the test). A step of the suites that isn't a case step can't be
// capped: an error, no plan.
func (s Suites) Capped(workflow string, suites []string, repeat int) (cases, caps string, ceiling int64, err error) {
	steps, err := CaseSteps(workflow)
	if err != nil {
		return "", "", 0, err
	}
	in := map[string]bool{}
	for _, name := range suites {
		sv, ok := s.Suites[name]
		if !ok {
			return "", "", 0, fmt.Errorf("no suite %q", name)
		}
		for _, st := range sv.Steps {
			in[st] = true
		}
	}
	var names, capList []string
	for _, st := range steps {
		if !in[st.Name] {
			continue
		}
		delete(in, st.Name)
		most, err := stepCeiling(st.Command, repeat)
		if err != nil {
			return "", "", 0, fmt.Errorf("case %s: %w", st.Case, err)
		}
		names = append(names, st.Case)
		capList = append(capList, st.Case+"="+strconv.FormatFloat(float64(most)/1e6, 'f', -1, 64))
		ceiling += most
	}
	if len(in) > 0 {
		left := make([]string, 0, len(in))
		for st := range in {
			left = append(left, st)
		}
		slices.Sort(left)
		return "", "", 0, fmt.Errorf("step %q runs under no case, so it can't be capped", left[0])
	}
	if len(names) == 0 {
		return "", "", 0, fmt.Errorf("the suites %s have no case to run", strings.Join(suites, ", "))
	}
	return strings.Join(names, " "), strings.Join(capList, " "), ceiling, nil
}
