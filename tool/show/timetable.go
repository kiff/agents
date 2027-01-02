package show

import (
	"regexp"
	"strconv"
	"strings"
)

// cronWords is a new taf's timetable in words, as tafs cloud's card says it in English (cronWords in runtime/src/cloud/knob.ts),
// for the forms a card can say: every few minutes, every few minutes between two hours, every hour, every day at one hour
// or a few, weekdays, some days of the week, one day of each month, the nth or the last of a weekday in it, or its last day,
// at an hour. "" for any other: no words fit it, and a card never shows the five fields.
// The two read the same cases (testdata/cron-words.json, kept byte for byte with tafs cloud's), so what Coach says of a
// timetable is what its owner reads on the card.
func cronWords(cron string) string {
	f := strings.Fields(cron)
	if len(f) != 5 {
		return ""
	}
	min, hour, dom, mon, dow := f[0], f[1], f[2], f[3], f[4]
	at := func(h, m string) string { return pad2(h) + ":" + pad2(m) }
	if every := everyMinutes.FindStringSubmatch(min); every != nil {
		n, _ := strconv.Atoi(every[1])
		if hour == "*" && dom == "*" && mon == "*" && dow == "*" {
			return "Every " + every[1] + " minutes"
		}
		if between := hourRange.FindStringSubmatch(hour); between != nil && dom == "*" && mon == "*" && (dow == "1-5" || dow == "*") {
			to, _ := strconv.Atoi(between[2])
			s := "Every " + strconv.Itoa(n) + " minutes from " + at(between[1], "0") + " to " + at(strconv.Itoa(to+1), "0")
			if dow == "1-5" {
				s += " on weekdays"
			}
			return s
		}
	}
	if plainField.MatchString(min) && hour == "*" && dom == "*" && mon == "*" && dow == "*" {
		if n, _ := strconv.Atoi(min); n == 0 {
			return "Every hour"
		}
		return "Every hour at :" + pad2(min)
	}
	if plainField.MatchString(min) && hourList.MatchString(hour) && dom == "*" && mon == "*" && dow == "*" {
		var times []string
		for _, h := range strings.Split(hour, ",") {
			times = append(times, at(h, min))
		}
		return "Every day at " + strings.Join(times, ", ")
	}
	if !plainField.MatchString(min) || !plainField.MatchString(hour) || mon != "*" {
		return ""
	}
	t := at(hour, min)
	switch {
	case dom == "*" && dow == "*":
		return "Every day at " + t
	case dom == "*" && dow == "1-5":
		return "Weekdays at " + t
	case dom == "*" && weekDays.MatchString(dow):
		var names []string
		for _, d := range strings.Split(dow, ",") {
			n, _ := strconv.Atoi(d)
			names = append(names, dayNames[n])
		}
		if len(names) == 1 {
			return names[0] + " at " + t
		}
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1] + " at " + t
	case plainField.MatchString(dom) && dow == "*":
		n, _ := strconv.Atoi(dom)
		return "On day " + strconv.Itoa(n) + " of each month at " + t
	case dom == "L" && dow == "*":
		return "On the last day of each month at " + t
	case dom == "*" && nthWeekday.MatchString(dow):
		m := nthWeekday.FindStringSubmatch(dow)
		d, _ := strconv.Atoi(m[1])
		which, month := "last", "each month"
		if m[2] != "" {
			n, _ := strconv.Atoi(m[2])
			which = ordinals[n]
			if n == 5 { // not every month has a fifth
				month = "each month that has one"
			}
		}
		return "On the " + which + " " + strings.TrimSuffix(dayNames[d%7], "s") + " of " + month + " at " + t
	}
	return ""
}

var (
	everyMinutes = regexp.MustCompile(`^\*/(\d+)$`)
	hourRange    = regexp.MustCompile(`^(\d{1,2})-(\d{1,2})$`)
	plainField   = regexp.MustCompile(`^\d{1,2}$`)
	hourList     = regexp.MustCompile(`^\d{1,2}(,\d{1,2})+$`)
	weekDays     = regexp.MustCompile(`^[0-6](,[0-6])*$`)
	nthWeekday   = regexp.MustCompile(`^([0-7])(?:#([1-5])|L)$`)
	ordinals     = []string{"", "first", "second", "third", "fourth", "fifth"}
	dayNames     = []string{"Sundays", "Mondays", "Tuesdays", "Wednesdays", "Thursdays", "Fridays", "Saturdays"}
)

func pad2(s string) string {
	if len(s) < 2 {
		return "0" + s
	}
	return s
}

// readsBack is what Coach tells the owner a new taf will do, read from what it drafted and never from what it meant:
// when it works, in the words its card uses, and what each run gets, from its check or its being timed, and from its
// approval's first run (at_setup), which is what makes tafs cloud's check take what's there already. "" for a component that
// names no new taf's time. A timetable no words fit is said to be one, so Coach never puts its own words to it.
func readsBack(c Component) string {
	if c.Type != "approval" && c.Type != "result" {
		return ""
	}
	t := c.Taf
	if t == nil {
		t = &Taf{}
		if c.Type != "approval" {
			return ""
		}
	}
	var when string
	cron, once := cmpStr(t.Cron, c.Cron), cmpStr(t.Once, c.Once)
	switch {
	case t.Unscheduled:
		return " It reads back, and you tell the owner this and nothing else of when it works: it has no timetable, and works when they write to it, or at their yes where its approval says so."
	case once != "":
		when = "once, on " + once + ", in the owner's own time"
	case cron == "":
		return ""
	case cronWords(cron) == "":
		when = "on a timetable the card can't say in words (" + cron + "): tell the owner so, and draft one of the forms it can say if they'd read it"
	default:
		w := cronWords(cron)
		when = strings.ToLower(w[:1]) + w[1:] + ", in the owner's own time"
	}
	gets := ""
	switch {
	case once != "":
	case t.checked() && c.Type == "result":
		gets = "; its first run is as its approval said, and each run after gets only what's new since the last"
	case t.checked() && c.AtSetup != nil && c.AtSetup.Runs:
		gets = "; its first run, as soon as it's set up, gets everything its read lists then, and each run after only what's new since the last"
	case t.checked():
		gets = "; each run gets only what's new since the owner's yes, and nothing older"
	case t.timed():
		gets = "; each run reads everything that's there and is told nothing of what's new, so it can't keep to only what's new: that takes a check"
	}
	return " It reads back, and you tell the owner this and nothing else of when it works and what it takes: it works " + when + gets + "."
}

// withReadBack is what a component's call answers: its line, and where it shows a new taf, what Coach tells the owner of it.
func withReadBack(line string, c Component) string {
	if r := readsBack(c); r != "" {
		return line + "." + r
	}
	return line
}

func cmpStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
