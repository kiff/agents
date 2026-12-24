package testaccount

import (
	"context"
	"fmt"
	"net/http"
)

// OwnerPhone is the test owner's phone, set up on its KIFF session as the e2e
// and the Eval's desk cases both use it: its account, KIFF's API signed by the
// right key on each route, and planque's API as the phone, holding the approval
// key that signs the owner's picks.
type OwnerPhone struct {
	Tenant string
	// Me is KIFF's GET /v1/me for the session.
	Me Answer
	// KIFF is the session's client (KIFFPhone): the approval key on ApprovalRules,
	// the device key on every other signed route.
	KIFF  *Client
	Phone *Phone
	// Gateway is KIFF's gateway as the phone calls it (GatewayPhone).
	Gateway *Client
	// Said is what to log of the approval key: registered now, or already.
	Said string
}

// SetUpOwnerPhone sets the phone up before a run spends anything: the session
// read (GET /v1/me), the approval key readied on it (ApprovalKeyReady: read,
// checked against the session's standing and registered once, signed by the
// device key, before any other signed call), and the phone toward planque with
// its device in KIFF and its approval key. phoneB64 and approvalB64 are
// E2E_PHONE_KEY and E2E_APPROVAL_KEY.
func SetUpOwnerPhone(ctx context.Context, kiffAPI, planqueURL, session, phoneB64, approvalB64 string, hc *http.Client) (*OwnerPhone, error) {
	key, err := ParsePhone(phoneB64)
	if err != nil {
		return nil, err
	}
	me, err := KIFFSession(kiffAPI, session, "", key, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return nil, fmt.Errorf("KIFF didn't take the phone's session (it lasts 90 days; renew it with -signin): %v %v", err, me.Err())
	}
	o := &OwnerPhone{Me: me}
	o.Tenant, _ = me.Body["tenant_id"].(string)
	approval, err := ParseApprovalKey(approvalB64, key)
	if err != nil {
		return nil, err
	}
	o.KIFF = KIFFPhone(kiffAPI, session, o.Tenant, key, approval, hc)
	if _, o.Said, err = ApprovalKeyReady(ctx, me, o.KIFF, approvalB64, key); err != nil {
		return nil, err
	}
	o.Phone = NewPhone(key, planqueURL, o.Tenant, hc)
	o.Phone.ApprovalKey, o.Phone.Session = approval, session
	// planque asks KIFF whether this device signed (d=), as for the app.
	if o.Phone.Device, err = ThisDevice(ctx, o.KIFF); err != nil {
		return nil, fmt.Errorf("the phone's device in KIFF: %w", err)
	}
	// Its planque calls are signed by the approval key, which planque takes on
	// any route (kiff/planque keyFits), never the device key alone: a routine
	// call signed by the device key with no approval window is refused
	// window_required once planque requires the window (PLANQUE_WINDOW_REQUIRED),
	// and is logged as one until then (b-qk-window-required).
	o.Phone.SignPlanqueWith(approval)
	o.Gateway = GatewayPhone(session, o.Tenant, approval, hc)
	return o, nil
}
