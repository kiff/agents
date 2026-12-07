package dynamodb_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kiff/agents/exports"
	"github.com/kiff/agents/store/dynamodb"
)

func export(tenant, id, subject string, expires time.Time) exports.Export {
	return exports.Export{ID: id, Tenant: tenant, Subject: subject, Size: 22,
		SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", Created: expires.Add(-exports.Kept), Expires: expires}
}

// The store keeps an export in its tenant's partition only, with its subject,
// lists it, queues it when due, and deletes it with its queue entry.
func TestExports(t *testing.T) {
	db := local(t)
	st := dynamodb.NewExports(db, table(t, db))
	// The real time, so each record's "ttl" is in the future and DynamoDB
	// Local never deletes one mid-test (see draftT0).
	t0 := time.Now().UTC().Truncate(time.Second)
	a, b, c := export("t1", "exp_a", "sub-1", t0), export("t1", "exp_b", "sub-2", t0.Add(time.Hour)), export("t2", "exp_c", "sub-1", t0)
	for _, e := range []exports.Export{a, b, c} {
		if err := st.Create(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Create(ctx, a); err == nil {
		t.Error("a second Create of the same id went through")
	}
	got, err := st.Get(ctx, "t1", "exp_a")
	if err != nil || got != a {
		t.Fatalf("Get: %+v, %v; want %+v", got, err, a)
	}
	if _, err := st.Get(ctx, "t2", "exp_a"); !errors.Is(err, exports.ErrNotFound) {
		t.Errorf("t2 reads t1's export: %v", err)
	}
	if all, err := st.List(ctx, "t1"); err != nil || len(all) != 2 {
		t.Errorf("t1's list: %+v, %v", all, err)
	}
	due, err := st.Due(ctx, t0, 10)
	if err != nil || len(due) != 2 || due[0].Tenant == due[1].Tenant {
		t.Errorf("due at t0: %+v, %v; want t1's a and t2's c", due, err)
	}
	if err := st.Delete(ctx, "t1", "exp_a"); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, "t1", "exp_a"); err != nil {
		t.Errorf("a second delete: %v", err)
	}
	if due, _ := st.Due(ctx, t0.Add(2*time.Hour), 10); len(due) != 2 {
		t.Errorf("due after deleting a: %+v, want b and c", due)
	}
}
