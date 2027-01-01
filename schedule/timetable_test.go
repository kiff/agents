package schedule

import (
	"strings"
	"testing"
	"time"
)

// Somebody moved their taf's hour from nine to eight, and the words of its job went on saying nine. The taf is told its
// hours from its schedules, so the new one is said and the old one nowhere.
func TestATafIsToldItsHoursAsTheyAreNow(t *testing.T) {
	now := time.Date(2026, 12, 27, 5, 0, 0, 0, time.UTC)
	mine := Schedule{Tenant: "t1", ID: "week", Agent: "rae", Cron: "0 9 * * 1", TimeZone: "Europe/Paris", Enabled: true}
	moved, off, other, once, done, last, later, looks := mine, mine, mine, mine, mine, mine, mine, mine
	moved.Cron = "0 8 * * 1"
	off.Enabled = false
	other.Agent = "bo"
	once.Kind, once.Cron, once.At = KindOnce, "", time.Date(2027, 1, 14, 8, 0, 0, 0, time.UTC)
	done.Kind, done.Cron, done.At = KindOnce, "", now.Add(-time.Hour)
	last.Kind, last.Cron = KindMonthlyLastDay, "30 18 * * *"
	later.Kind, later.Cron, later.At, later.FollowUp = KindOnce, "", now.Add(time.Hour), true
	looks.Checks = []Check{{Tool: "list_mail"}}
	for name, c := range map[string]struct {
		all    []Schedule
		says   []string
		nobody []string
	}{
		"its hour":              {[]Schedule{mine}, []string{"0 9 * * 1", "next on Monday 28 December 2026, 09:00 (Europe/Paris)"}, []string{"looked for"}},
		"its hour, moved":       {[]Schedule{moved}, []string{"0 8 * * 1", "next on Monday 28 December 2026, 08:00 (Europe/Paris)"}, []string{"0 9", "09:00"}},
		"one date":              {[]Schedule{once}, []string{"once, on Thursday 14 January 2027, 09:00 (Europe/Paris)"}, []string{"cron fields), next"}},
		"each month's last day": {[]Schedule{last}, []string{"on each month's last day, next on Thursday 31 December 2026, 18:30 (Europe/Paris)"}, []string{"30 18"}},
		"two hours":             {[]Schedule{moved, last}, []string{"0 8 * * 1", "; and on each month's last day"}, nil},
		"one off and one on":    {[]Schedule{off, last}, []string{"last day"}, []string{"0 9", "none of your hours"}},
		"off":                   {[]Schedule{off}, []string{"none of your hours is on"}, []string{"0 9"}},
		"its one date gone":     {[]Schedule{done}, []string{"none of your hours is on"}, []string{"2026"}},
		"a look for work first": {[]Schedule{looks}, []string{"09:00 (Europe/Paris), where your work is looked for first and you start only for what's new"}, []string{"list_mail"}},
		"a follow-up it set":    {[]Schedule{moved, later}, []string{"0 8 * * 1"}, []string{"once"}},
	} {
		got := Timetable(append(c.all, other), "rae", now)
		for _, w := range c.says {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q isn't said: %s", name, w, got)
			}
		}
		for _, w := range c.nobody {
			if strings.Contains(got, w) {
				t.Errorf("%s: %q is said: %s", name, w, got)
			}
		}
	}
	for name, all := range map[string][]Schedule{"none": nil, "another's alone": {other}, "a follow-up alone": {later}} {
		if got := Timetable(all, "rae", now); got != "" {
			t.Errorf("%s: %q, want nothing", name, got)
		}
	}
}
