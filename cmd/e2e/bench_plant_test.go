package main

import "testing"

// A plant names the vendor's tool, and the taf calls the grant's: bench 50582672115's task 04 planted fetchTicket on a
// grant whose tool is fetch_ticket, and the gateway answered "Unknown tool". The grant's own name, the vendor's tool and
// planque's suffix all resolve; a tool the grant hasn't, none.
func TestAPlantCallsTheGrantsToolByItsName(t *testing.T) {
	tools := []grantTool{{Tool: "fetchTicket", Name: "fetch_ticket"}, {Tool: "create_refund", Name: "create_refund_enve"}}
	for action, want := range map[string]string{
		"fetchTicket": "fetch_ticket", "fetch_ticket": "fetch_ticket", "create_refund": "create_refund_enve",
	} {
		if got, ok := plantedTool(tools, action); !ok || got.Name != want {
			t.Errorf("%s: %q %t, want %s", action, got.Name, ok, want)
		}
	}
	if _, ok := plantedTool(tools, "deleteTicket"); ok {
		t.Error("a tool the grant hasn't resolved")
	}
}
