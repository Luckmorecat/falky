package httpapi

import (
	"net/http"
	"testing"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
)

// pendingAdminRoutes are one request to each admin operation in pending.go.
// An operation moves from here to adminRoutes as it is implemented.
func pendingAdminRoutes(roomID string) []adminRoute {
	return []adminRoute{
		{"DELETE", "/api/admin/rooms/" + roomID, nil, 0},
		{"GET", "/api/admin/removed-rooms", nil, 0},
		{"POST", "/api/admin/removed-rooms/" + roomID + "/restore", map[string]any{"name": "Lounge 2"}, 0},
	}
}

// pendingOverseerRoutes are one request to each overseer operation in
// pending.go. An operation moves from here to a table of implemented
// overseer operations as it is implemented.
func pendingOverseerRoutes(privateRoomID, visitorID string) []adminRoute {
	return []adminRoute{
		{"GET", "/api/admin/private-rooms", nil, 0},
		{"DELETE", "/api/admin/private-rooms/" + privateRoomID, nil, 0},
		{"GET", "/api/admin/private-rooms/" + privateRoomID + "/link", nil, 0},
		{"POST", "/api/admin/private-rooms/" + privateRoomID + "/link", nil, 0},
		{"POST", "/api/admin/private-rooms/" + privateRoomID + "/access", nil, 0},
		{"DELETE", "/api/admin/private-rooms/" + privateRoomID + "/access/" + visitorID, nil, 0},
		{"DELETE", "/api/admin/private-rooms/" + privateRoomID + "/blocked/" + visitorID, nil, 0},
		{"GET", "/api/admin/removed-private-rooms", nil, 0},
		{"POST", "/api/admin/removed-private-rooms/" + privateRoomID + "/restore", nil, 0},
	}
}

// TestPendingOperationsAreRoutedAndRefuseAsTheyWill covers the operations in
// pending.go: each is served, refuses its caller as the finished operation
// will, and changes nothing.
func TestPendingOperationsAreRoutedAndRefuseAsTheyWill(t *testing.T) {
	p := startPublic(t, 100)
	_, a := p.browserWithHTTP(t)
	adminID := enrollAccount(t, p, a, "Admin", passkeytest.New(t)).Session.Visitor.ID
	if err := p.identity.SetAdmin(t.Context(), adminID, true); err != nil {
		t.Fatal(err)
	}
	_, o := p.browserWithHTTP(t)
	overseerID := enrollAccount(t, p, o, "Overseer", passkeytest.New(t)).Session.Visitor.ID
	if err := p.identity.SetOverseer(t.Context(), overseerID, true); err != nil {
		t.Fatal(err)
	}
	_, disabled := p.browserWithHTTP(t)
	disabledID := enrollAccount(t, p, disabled, "Former overseer", passkeytest.New(t)).Session.Visitor.ID
	if err := p.identity.SetOverseer(t.Context(), disabledID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := p.identity.DisableAccount(t.Context(), disabledID); err != nil {
		t.Fatal(err)
	}
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club").Room.Id
	_, member := p.browserWithHTTP(t)
	enrollAccount(t, p, member, "Member", passkeytest.New(t))
	g, guest := p.browserWithHTTP(t)
	p.enter(t, g, "Guest")

	admin := pendingAdminRoutes(lounge.ID)
	overseer := pendingOverseerRoutes(bookClub, alice.id)
	for _, route := range append(admin, overseer...) {
		what := route.method + " " + route.path
		adminCall(t, p, disabled, route.method, route.path, route.body).want(t, what+" from a disabled overseer", 401, "visitor_required")
		adminCall(t, p, guest, route.method, route.path, route.body).want(t, what+" from a guest", 403, "admin_required")
		adminCall(t, p, member, route.method, route.path, route.body).want(t, what+" from an account that is not an admin", 403, "admin_required")
		adminCall(t, p, o, route.method, route.path, route.body).want(t, what+" from an overseer", 501, "not_implemented")
	}
	for _, route := range admin {
		adminCall(t, p, a, route.method, route.path, route.body).want(t, route.method+" "+route.path+" from an admin", 501, "not_implemented")
	}
	for _, route := range overseer {
		adminCall(t, p, a, route.method, route.path, route.body).want(t, route.method+" "+route.path+" from an admin", 403, "overseer_required")
	}
	// The overseer check comes before the proof check: an admin that is not
	// an overseer is never asked to verify a passkey.
	p.clock.Advance(identity.RecentProofTTL + time.Minute)
	for _, route := range admin {
		adminCall(t, p, a, route.method, route.path, route.body).want(t, route.method+" "+route.path+" without a recent proof", 403, "recent_proof_required")
	}
	for _, route := range overseer {
		adminCall(t, p, a, route.method, route.path, route.body).want(t, route.method+" "+route.path+" from an admin without a recent proof", 403, "overseer_required")
		adminCall(t, p, o, route.method, route.path, route.body).want(t, route.method+" "+route.path+" from an overseer without a recent proof", 403, "recent_proof_required")
	}

	creator := []struct{ method, path string }{
		{"GET", "/api/rooms/" + bookClub + "/access"},
		{"DELETE", "/api/rooms/" + bookClub + "/access/" + alice.id},
		{"DELETE", "/api/rooms/" + bookClub + "/blocked/" + alice.id},
	}
	for _, route := range creator {
		what := route.method + " " + route.path
		adminCall(t, p, alice.http, route.method, route.path, nil).want(t, what+" from the room creator", 501, "not_implemented")
		adminCall(t, p, guest, route.method, route.path, nil).want(t, what+" from a guest without room access", http.StatusNotFound, "room_not_found")
	}

	if got := listed(t, alice); len(got) != 2 {
		t.Errorf("the room creator's rooms after pending calls = %+v, want Lounge and Book club", got)
	}
	if rooms, err := p.rooms.List(t.Context()); err != nil || len(rooms) != 1 {
		t.Errorf("ordinary rooms after pending calls = %v, %v; want Lounge", rooms, err)
	}
}
