package show

import "errors"

// The two answers of a Start card. The person's Start is a tap with their own session, which tafs cloud takes to KIFF: an
// answer of Start reaches the run only once the taf was started, and nothing the agent says or shows starts one.
const (
	Start = "start"
	Later = "later"
)

// StartSpec is the show tool's line on a Start card, for the model.
const StartSpec = "confirm {text, starts}: a Start card, for a taf that waits for its person's Start and does no real work until then. starts is its tafs id, text one line in the owner's language, and the card takes no options: " +
	"tafs draws its name, its version and the Start button. The owner taps it, and only that starts the taf, never their words in the chat or yours: when they say to start it, show the card. " +
	"\"start\" comes back once it has started, \"later\" when they chose not now; "

// startOptions gives a Start card its two options, which are never the agent's to write. A recorded card, parsed again
// for its answer, has them already.
func (c *Component) startOptions() error {
	if c.Starts == "" {
		return nil
	}
	if !refPattern.MatchString(c.Starts) {
		return errors.New("starts is the tafs id of the taf the owner starts")
	}
	if c.Agrees != "" {
		return errors.New("a confirm that starts a taf agrees to no rules: show the two on cards of their own")
	}
	own := []Option{{Value: Start, Label: "Start"}, {Value: Later, Label: "Not now"}}
	if len(c.Options) != 0 && (len(c.Options) != 2 || c.Options[0] != own[0] || c.Options[1] != own[1]) {
		return errors.New("a confirm that starts a taf takes no options: Start and Not now are tafs' own")
	}
	c.Options = own
	return nil
}
