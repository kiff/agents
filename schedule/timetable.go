package schedule

import (
	"strings"
	"time"
)

// Timetable is what an agent is told of its own hours at each run: its schedules that are on, as they are now, and when
// each fires next. "" for an agent that never had one. The follow-ups it set itself aren't its hours. A taf's hour stands
// here alone, and never in the words of its job: said in both, it stayed in one of them when it was moved.
func Timetable(all []Schedule, agent string, now time.Time) string {
	var on []string
	had := false
	for _, s := range all {
		if s.Agent != agent || s.FollowUp {
			continue
		}
		had = true
		next := s.Next(now)
		if next.IsZero() {
			continue
		}
		loc, err := s.Location()
		if err != nil {
			continue
		}
		at := next.In(loc).Format("Monday 2 January 2006, 15:04") + " (" + loc.String() + ")"
		if len(s.Checks) > 0 {
			at += ", where your work is looked for first and you start only for what's new"
		}
		switch s.KindOf() {
		case KindOnce:
			on = append(on, "once, on "+at)
		case KindMonthlyLastDay:
			on = append(on, "on each month's last day, next on "+at)
		default:
			on = append(on, s.Cron+" (five POSIX cron fields), next on "+at)
		}
	}
	const own = "Your own timetable, as it is now: "
	switch {
	case !had:
		return ""
	case len(on) == 0:
		return own + "none of your hours is on, so you start only when you're asked."
	}
	return own + "you start by yourself " + strings.Join(on, "; and ") +
		". An hour of yours that you read anywhere else, in this chat too, is an older one. Asked when you work, say this one, in their words and never as cron fields."
}
