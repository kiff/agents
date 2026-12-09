// Command evalsuites says which of the Eval's suites a change touches, or
// checks the suites a dispatch asks for (eval/suites.json).
//
//	git -C tafs diff --name-only <base> <head> | go run ./cmd/evalsuites -repo kiff/tafs
//
// prints the suites to dispatch the Eval with, comma-separated: "all" when a
// path touches every suite, nothing when none. With -asked, it checks a
// dispatch's suites and prints them as eval.yml's steps read them
// (",connect,setup," or ",all,"). With -carry, it decides a run of some
// suites for the Upgrade gate from the earlier runs on stdin (a JSON list of
// eval.EarlierRun, newest first, from infra/eval-carry.sh): it prints where
// each other suite's pass came from, or why it has none, and exits 1 when
// one has none.
//
// With -carried, it says which steps of the -asked suites (all included) a
// dispatch skips because they're green already, from the same earlier runs on
// stdin (eval.Suites.CarriedSteps): one line on stdout, the steps between
// bars ("|Chargebacks, two seeded runs|…|", "||" for none), as eval.yml's
// steps read it, and on stderr, where each one's pass came from.
//
// With -tafs, it says which suites a change to kiff/tafs touches from what
// changed on stdin, a line each (infra/eval-touched.sh): "seen <item>" for an
// item of what the model sees that differs between infra/eval-seen.sh's two
// exports, "path <path>" for a path the change touches (eval.Suites.Tafs). Any
// other line is an error, and the script counts every suite as touched.
//
// With -ceiling, it prints what a run of the -asked suites may spend on its
// agents' runs at -repeat, from -workflow's steps (eval.Suites.Ceiling), as
// "US$12.00"; a step it can't price is an error.
//
// With -capped, it prints a run of the -asked suites at -repeat as a plan
// the owner can say yes to (eval.Suites.Capped), one a line: cases (every
// case step of the suites), caps (each at its step's ceiling) and ceiling
// (their sum, "12.5"), as eval.yml's cases, caps and ceiling inputs take
// them. Under such a plan every model turn, the judges' included, draws on
// its case's cap, so the ceiling is the most the run can spend.
//
// With -plan, it checks a run of some -cases, each under its cap in -caps,
// within the owner's -plan-ceiling, against -workflow at -repeat
// (eval.Suites.Plan), and prints the plan step's outputs, one a line: run
// (the cases between bars, "|cards|doors|") and budget_<case>. A plan it
// refuses prints nothing on stdout and exits 2, before anything is spent.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/kiff/agents/eval"
)

func main() {
	repo := flag.String("repo", "", "the repository the paths are in, as owner/name (kiff/tafs)")
	asked := flag.String("asked", "", "check a dispatch's suites instead: \"connect, setup\", \"all\" or empty")
	checkAsked := flag.Bool("check", false, "with -asked: check and print the suites")
	carry := flag.Bool("carry", false, "with -asked: decide a run of those suites from the earlier runs on stdin")
	carried := flag.Bool("carried", false, "with -asked: the steps of those suites that carry a pass, from the earlier runs on stdin")
	tafs := flag.Bool("tafs", false, "the suites a kiff/tafs change touches, from \"seen <item>\" and \"path <path>\" lines on stdin")
	ceiling := flag.Bool("ceiling", false, "with -asked: what a run of those suites may spend on its agents' runs")
	repeat := flag.Int("repeat", 1, "with -ceiling: how many times each suite runs (the bar: once)")
	workflow := flag.String("workflow", ".github/workflows/eval.yml", "with -ceiling or -plan: the Eval's workflow")
	plan := flag.Bool("plan", false, "with -asked: check a run of some cases and print the plan step's outputs (eval.Suites.Plan)")
	cases := flag.String("cases", "", "with -plan: the cases asked for, \"cards doors\"; empty: every step of the suites")
	caps := flag.String("caps", "", "with -plan: each case's cap in US dollars, \"cards=0.55 doors=0.55\"")
	planCeiling := flag.String("plan-ceiling", "", "with -plan: what the owner said yes to for the run, in US dollars")
	capped := flag.Bool("capped", false, "with -asked: the run of those suites as a plan, each case at its step's ceiling (eval.Suites.Capped)")
	flag.Parse()
	s, err := eval.LoadSuites()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *plan {
		b, err := os.ReadFile(*workflow)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		p, err := s.Plan(string(b), *asked, *cases, *caps, *planCeiling, *repeat)
		if err != nil {
			fmt.Fprintln(os.Stderr, "::error::Not started: "+err.Error()+". Nothing was spent.")
			os.Exit(2)
		}
		fmt.Println(strings.Join(p.Outputs(), "\n"))
		return
	}
	if *capped {
		list, err := s.Asked(*asked)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		names := strings.Split(strings.Trim(list, ","), ",")
		if list == ","+eval.All+"," {
			names = s.Names()
		}
		b, err := os.ReadFile(*workflow)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		cs, cp, micro, err := s.Capped(string(b), names, *repeat)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Printf("cases=%s\ncaps=%s\nceiling=%s\n", cs, cp, strconv.FormatFloat(float64(micro)/1e6, 'f', -1, 64))
		return
	}
	if *ceiling {
		list, err := s.Asked(*asked)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		names := strings.Split(strings.Trim(list, ","), ",")
		if list == ","+eval.All+"," {
			names = s.Names()
		}
		b, err := os.ReadFile(*workflow)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		micro, err := s.Ceiling(string(b), names, *repeat)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Printf("US$%.2f\n", float64(micro)/1e6)
		return
	}
	if *tafs {
		var seen, paths []string
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			switch kind, v, _ := strings.Cut(line, " "); {
			case line == "":
			case kind == "seen" && v != "":
				seen = append(seen, v)
			case kind == "path" && v != "":
				paths = append(paths, v)
			default:
				fmt.Fprintf(os.Stderr, "not a \"seen <item>\" or \"path <path>\" line: %q\n", line)
				os.Exit(2)
			}
		}
		if err := sc.Err(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println(strings.Join(s.Tafs(seen, paths), ","))
		return
	}
	if *checkAsked {
		list, err := s.Asked(*asked)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println(list)
		return
	}
	if *carried {
		list, err := s.Asked(*asked)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		var runs []eval.EarlierRun
		if err := json.NewDecoder(os.Stdin).Decode(&runs); err != nil {
			fmt.Fprintln(os.Stderr, "earlier runs:", err)
			os.Exit(2)
		}
		fmt.Println(carriedLine(s, strings.Split(strings.Trim(list, ","), ","), runs, os.Stderr))
		return
	}
	if *carry {
		list, err := s.Asked(*asked)
		if err != nil || list == ","+eval.All+"," {
			fmt.Fprintln(os.Stderr, "-carry is for a run of some suites: -asked names them")
			os.Exit(2)
		}
		var runs []eval.EarlierRun
		if err := json.NewDecoder(os.Stdin).Decode(&runs); err != nil {
			fmt.Fprintln(os.Stderr, "earlier runs:", err)
			os.Exit(2)
		}
		from, short := s.Carry(strings.Split(strings.Trim(list, ","), ","), runs)
		for _, name := range s.Names() {
			if id, ok := from[name]; ok {
				fmt.Printf("%s: passed in run %d, unchanged since\n", name, id)
			} else if why, ok := short[name]; ok {
				fmt.Printf("%s: no pass to carry, %s\n", name, why)
			}
		}
		if len(short) > 0 {
			os.Exit(1)
		}
		return
	}
	if *repo == "" {
		fmt.Fprintln(os.Stderr, "-repo is the repository the paths are in, such as kiff/tafs")
		os.Exit(2)
	}
	var paths []string
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		if p := strings.TrimSpace(sc.Text()); p != "" {
			paths = append(paths, p)
		}
	}
	if err := sc.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(strings.Join(s.For(*repo, paths), ","))
}

// carriedLine is -carried's stdout: the carried steps between bars, in the
// suites' order, each also said on why with the run it passed in. A step's
// name never holds a bar (eval/suites_test.go), so the workflow reads each
// as contains(…, '|<step>|').
func carriedLine(s eval.Suites, asked []string, runs []eval.EarlierRun, why io.Writer) string {
	from := s.CarriedSteps(asked, runs)
	line := "|"
	for _, name := range s.Names() {
		for _, step := range s.Suites[name].Steps {
			if id, ok := from[step]; ok {
				line += step + "|"
				fmt.Fprintf(why, "%s: carried, passed in run %d and unchanged since\n", step, id)
			}
		}
	}
	if line == "|" {
		return "||"
	}
	return line
}
