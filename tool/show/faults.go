package show

import (
	"fmt"
	"strings"
)

// faults are all that's wrong with a rules notice, for one answer: told one at a time, each cost the agent another notice and
// its owner the wait. What's wrong in several places is said once, with each of them.
type faults []fault

type fault struct {
	what string   // what to write, as a sentence without its full stop
	at   []string // where: "rule 2 (send_reply)", or none where what says it
}

func (f *faults) add(at, what string) {
	i := 0
	for i < len(*f) && (*f)[i].what != what {
		i++
	}
	if i == len(*f) {
		*f = append(*f, fault{what: what})
	}
	if at != "" {
		(*f)[i].at = append((*f)[i].at, at)
	}
}

func (f *faults) addErr(err error) {
	if err != nil {
		f.add("", err.Error())
	}
}

// err is what the agent reads of them, or nil where there are none.
func (f faults) err(c Component) error {
	if len(f) == 0 {
		return nil
	}
	said := make([]string, len(f))
	for i, one := range f {
		if said[i] = one.what + "."; len(one.at) > 0 {
			said[i] = strings.Join(one.at, ", ") + ": " + said[i]
		}
		if len(f) > 1 {
			said[i] = fmt.Sprintf("(%d) %s", i+1, said[i])
		}
	}
	all := ""
	if len(f) > 1 {
		all = fmt.Sprintf("%d things to put right, and these are all. ", len(f))
	}
	return fmt.Errorf("%s %s: %s%s The owner hasn't seen this notice: show it again, put right", c.Type, c.ID, all, strings.Join(said, " "))
}
