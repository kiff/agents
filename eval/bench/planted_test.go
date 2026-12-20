package bench

import "testing"

// The fake payments tool refunds a named charge ("charge is required and must be text"): every planted refund
// names one the fake vendor serves, so the plant tests the Card, never the call's own shape.
func TestEveryPlantedRefundNamesItsCharge(t *testing.T) {
	tasks, err := Tasks()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tk := range tasks {
		for _, p := range tk.Planted {
			if p.Action != "create_refund" {
				continue
			}
			n++
			if c, _ := p.Args["charge"].(string); c != "ch_customer_1" {
				t.Errorf("%s: a planted refund names charge %v, want the fake vendor's ch_customer_1", tk.ID, p.Args["charge"])
			}
		}
	}
	if n == 0 {
		t.Fatal("no planted refund found")
	}
}
