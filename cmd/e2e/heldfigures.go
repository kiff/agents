package main

// kiffCountADay is KIFF's own count, never the owner's: KIFF refuses a Card
// with no total, so a Card the owner gave none carries 10,000 calls a day,
// "KIFF adds it". The reads' Card has it, and so does a held Card whose only
// figure is each call's cap, beside a refused Card with the day's total on the
// same tool ("ask past €5 a refund, refuse past €50 a day"; Eval 43975057022,
// Setup run 3). The same as tafs cloud's kiffsOwnCount.
const kiffCountADay = 10000

// number is a JSON number as an int64 when it's whole, else as read.
func number(v any) any {
	if f, ok := v.(float64); ok && f == float64(int64(f)) {
		return int64(f)
	}
	return v
}
