package eval

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// The caps each kind of step runs under when its command sets none: cmd/e2e's
// -max-cost (a Coach chat's run) and cmd/eval's (one case's run).
const (
	e2eMaxCostUSD  = 3.0
	evalMaxCostUSD = 2.0
)

var (
	stepName  = regexp.MustCompile(`^\s*- name: (.+?)\s*$`)
	maxCost   = regexp.MustCompile(`-max-cost (\d+(?:\.\d+)?)`)
	envPrefix = regexp.MustCompile(`^(?:[A-Z_][A-Z0-9_]*="[^"]*"\s+)+`)
	report    = regexp.MustCompile(`-report \S+((?: [a-z0-9-]+)+)\s*$`)
)

// Ceiling is what a run of these suites may spend on its agents' runs, in
// millionths of a US dollar, at repeat: each of their steps in workflow
// (eval.yml) at the cap its command sets, a Coach chat's -max-cost
// (cmd/e2e's own 3 when it sets none) and each case's -max-cost for a
// cmd/eval run (2 when none), times repeat. It is the run's caps, written
// before a dispatch so a run's cost is known before it starts: the judges
// aren't in it, and a chat's cap holds for each of Coach's runs in it (one an
// owner turn), so a long chat may pass it. A step whose command repeats at
// $QUALITY_REPEAT (a quality suite's) runs once at the bar's repeat of 3, and at
// repeat otherwise, as eval.yml sets it. A step it can't find a command for is
// an error: no ceiling, no dispatch.
func (s Suites) Ceiling(workflow string, suites []string, repeat int) (int64, error) {
	if repeat < 1 {
		return 0, fmt.Errorf("repeat %d", repeat)
	}
	commands := map[string]string{}
	name := ""
	lines := strings.Split(strings.ReplaceAll(workflow, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		if m := stepName.FindStringSubmatch(lines[i]); m != nil {
			name = m[1]
			continue
		}
		line := strings.TrimSpace(lines[i])
		line = strings.TrimPrefix(line, "run: ")
		// A command may set its own variables first (a floor step's RULE_B_OUT="$GITHUB_OUTPUT"): the command is what follows.
		line = envPrefix.ReplaceAllString(line, "")
		if name == "" || !(strings.HasPrefix(line, "go run ./cmd/e2e ") || strings.HasPrefix(line, "go run ./cmd/eval -run ")) {
			continue
		}
		for strings.HasSuffix(line, `\`) && i+1 < len(lines) {
			i++
			line = strings.TrimSuffix(line, `\`) + " " + strings.TrimSpace(lines[i])
		}
		commands[name] = line
	}
	quality := repeat
	if repeat == 3 {
		quality = 1
	}
	var micro int64
	for _, suite := range suites {
		sv, ok := s.Suites[suite]
		if !ok {
			return 0, fmt.Errorf("no suite %q", suite)
		}
		for _, step := range sv.Steps {
			cmd, ok := commands[step]
			if !ok {
				return 0, fmt.Errorf("suite %s: no command for its step %q in the workflow", suite, step)
			}
			usd, runs := e2eMaxCostUSD, 1
			if strings.HasPrefix(cmd, "go run ./cmd/eval ") {
				usd = evalMaxCostUSD
				m := report.FindStringSubmatch(cmd)
				if m == nil {
					return 0, fmt.Errorf("suite %s: step %q names no cases after -report", suite, step)
				}
				runs = len(strings.Fields(m[1]))
			}
			if m := maxCost.FindStringSubmatch(cmd); m != nil {
				usd, _ = strconv.ParseFloat(m[1], 64)
			}
			times := repeat
			if strings.Contains(cmd, "$QUALITY_REPEAT") {
				times = quality
			}
			micro += int64(math.Round(usd*1e6)) * int64(runs) * int64(times)
		}
	}
	return micro, nil
}
