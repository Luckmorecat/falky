package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/attachments"
	"github.com/kisshot/falky/server/internal/chat"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/realtime"
	"github.com/kisshot/falky/server/internal/rooms"
	"github.com/kisshot/falky/server/internal/voice"
)

// live serves GET /api/live, which the contract describes but the generated
// server leaves out: it checks the Origin, the visitor cookie and that the
// visitor may connect, then hands the connection to the hub.
type live struct {
	origin    string
	resolve   visitorResolver
	identity  *identity.Service
	rooms     *rooms.Service
	hub       *realtime.Hub
	logger    *slog.Logger
	lifecycle *Lifecycle
}

func (l live) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Origin"), l.origin) {
		writeError(w, http.StatusForbidden, "origin_forbidden", "live updates are only for pages of this server's origin")
		return
	}
	session, ok := l.resolve.session(w, r)
	if !ok {
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		writeError(w, http.StatusBadRequest, "invalid_request", "not a WebSocket upgrade")
		return
	}
	l.lifecycle.Lock()
	locked := true
	defer func() {
		if locked {
			l.lifecycle.Unlock()
		}
	}()
	session, err := l.identity.ValidateSession(r.Context(), session)
	if errors.Is(err, identity.ErrNoVisitor) {
		writeError(w, http.StatusUnauthorized, visitorRequired.Code, visitorRequired.Message)
		return
	}
	if err != nil {
		errorWriter{logger: l.logger}.internal(w, r, err)
		return
	}
	visitor := session.Visitor
	disconnect, effects, err := l.identity.ConnectWithEffects(r.Context(), visitor.ID)
	if errors.Is(err, identity.ErrNameTaken) {
		writeError(w, http.StatusConflict, yourNameTaken.Code, yourNameTaken.Message)
		return
	}
	if err != nil {
		errorWriter{logger: l.logger}.internal(w, r, err)
		return
	}
	opened := false
	defer func() { disconnect(opened) }()
	// A room guest that yielded its name learns the new one as any displaced
	// identity does: this connection, too, closes for a retryable refresh.
	renamed := slices.ContainsFunc(effects.Displaced, func(v identity.Visitor) bool { return v.ID == visitor.ID })
	if len(effects.Displaced) != 0 {
		if err := l.lifecycle.Apply(r.Context(), effects); err != nil {
			errorWriter{logger: l.logger}.internal(w, r, err)
			return
		}
	}
	var initial []realtime.Event
	if session.Kind == identity.Account {
		links, err := l.identity.SignInLinks(r.Context(), sessionToken(r))
		if err != nil {
			errorWriter{logger: l.logger}.internal(w, r, err)
			return
		}
		for _, link := range links {
			for _, request := range link.Requests {
				data, err := signInEventData(api.EventTypeAccountSigninRequested, request)
				if err != nil {
					errorWriter{logger: l.logger}.internal(w, r, err)
					return
				}
				initial = append(initial, realtime.Event{SessionID: session.ID, Data: data})
			}
		}
	}
	opened = l.hub.Serve(w, r, realtime.Subscriber{
		Initial:   initial,
		VisitorID: visitor.ID,
		Session:   session,
		Ticket:    l.hub.Ticket(),
		Registered: func() {
			if renamed {
				l.hub.RefreshIdentity(visitor.ID)
			}
			locked = false
			l.lifecycle.Unlock()
		},
		Authorized: func(ctx context.Context) bool { _, err := l.identity.ValidateSession(ctx, session); return err == nil },
		MayReceive: func(ctx context.Context, roomID string) bool {
			err := l.rooms.Authorize(ctx, visitor, roomID, rooms.ReadMessages)
			if err != nil && !errors.Is(err, rooms.ErrNotFound) && ctx.Err() == nil {
				l.logger.ErrorContext(ctx, "live update not sent", "visitor", visitor.ID, "room", roomID, "error", err)
			}
			return err == nil
		},
		MaySee: func(ctx context.Context, other string) bool {
			ok, err := l.rooms.MaySee(ctx, visitor.ID, other)
			if err != nil && ctx.Err() == nil {
				l.logger.ErrorContext(ctx, "live update not sent", "visitor", visitor.ID, "about", other, "error", err)
			}
			return ok
		},
	})
}

// Events encodes what the modules report as the contract's events and
// publishes them on Hub. Its methods are the modules' publishers.
type Events struct {
	Hub    *realtime.Hub
	Logger *slog.Logger
}

// MessageCreated publishes message.created for m, to the visitors allowed
// into m's room.
func (e Events) MessageCreated(m chat.Message) {
	e.publish(api.EventTypeMessageCreated, m.RoomID, func(p *api.Event_Payload) error {
		return p.FromMessage(messageBody(m))
	})
}

// Knocked sends knock to the connections of the identity visitorID alone,
// and only those allowed into the room roomID: from, in its voice, calls them
// to join.
func (e Events) Knocked(visitorID, roomID string, from identity.Visitor) {
	data, err := encodeEvent(api.EventTypeKnock, roomID, func(p *api.Event_Payload) error {
		k := api.Knock{RoomId: roomID}
		k.From.VisitorId = from.ID
		k.From.Name = from.Name
		return p.FromKnock(k)
	})
	if err != nil {
		e.Logger.Error("knock not encoded", "error", err)
		return
	}
	e.Hub.Publish(realtime.Event{VisitorID: visitorID, RoomID: roomID, Data: data})
}

// MessageUpdated publishes message.updated for m, as it now reads, to the
// visitors allowed into m's room.
func (e Events) MessageUpdated(m chat.Message) {
	e.publish(api.EventTypeMessageUpdated, m.RoomID, func(p *api.Event_Payload) error {
		return p.FromMessage(messageBody(m))
	})
}

// RoomChanged publishes room.changed for r, to the visitors r is open to.
func (e Events) RoomChanged(r rooms.Room) {
	change := api.RoomChange{Id: r.ID, Name: r.Name}
	if r.Private {
		change.Private = true
		if !r.WipesAt.IsZero() {
			change.WipesAt = &r.WipesAt
		}
	}
	e.publishTo(realtime.Event{RoomID: r.ID}, api.EventTypeRoomChanged, "", func(p *api.Event_Payload) error {
		return p.FromRoomChange(change)
	})
}

// OccupancyChanged publishes occupancy.changed for the room roomID, whose
// voice now has occupancy, to the visitors the room is open to.
func (e Events) OccupancyChanged(roomID string, occupancy []voice.Occupant) {
	e.publishTo(realtime.Event{RoomID: roomID}, api.EventTypeOccupancyChanged, "", func(p *api.Event_Payload) error {
		return p.FromOccupancyChange(api.OccupancyChange{RoomId: roomID, Occupancy: participants(occupancy)})
	})
}

// RoomAccessGained sends room.access.gained for room, as the identity
// identityID sees it, to that identity's connections, while it still has room
// access.
func (e Events) RoomAccessGained(identityID string, room api.Room) {
	e.publishTo(realtime.Event{VisitorID: identityID, RoomID: room.Id}, api.EventTypeRoomAccessGained, "", func(p *api.Event_Payload) error {
		return p.FromRoom(room)
	})
}

// RoomAccessEnded sends room.access.ended for the private room roomID, for
// reason, to the connections of each of the identities identityIDs, whose
// room access to it has ended.
func (e Events) RoomAccessEnded(roomID string, reason api.RoomAccessEndedReason, identityIDs ...string) {
	for _, id := range identityIDs {
		e.publishTo(realtime.Event{VisitorID: id}, api.EventTypeRoomAccessEnded, "", func(p *api.Event_Payload) error {
			return p.FromRoomAccessEnded(api.RoomAccessEnded{RoomId: roomID, Reason: reason})
		})
	}
}

// RoomRestored sends room.access.gained for the restored room r to those it
// is open to again: for a private room, the connections of each of the
// identities holders, with the room as each sees it; for an ordinary room,
// every connection the room is open to. No one is in a restored room's voice.
func (e Events) RoomRestored(r rooms.Room, holders []string) {
	if !r.Private {
		body := viewRoom(r, "", participants(nil))
		e.publishTo(realtime.Event{RoomID: r.ID}, api.EventTypeRoomAccessGained, "", func(p *api.Event_Payload) error {
			return p.FromRoom(body)
		})
		return
	}
	for _, id := range holders {
		e.RoomAccessGained(id, viewRoom(r, id, participants(nil)))
	}
}

// RoomWiped tells the live connections of the identities that wiping the
// private room roomID affected. holders are those whose room access to it the
// wipe ended, and are sent room.access.ended. removed are the room guests the
// wipe removed, holders or not; their connections close with
// realtime.StatusRevoked, and for holders room.access.ended is the last event.
// A removed identity that held no room access is sent nothing about a room it
// could not see.
func (e Events) RoomWiped(roomID string, holders, removed []string) {
	var kept, removedHolders, removedOthers []string
	for _, id := range holders {
		if slices.Contains(removed, id) {
			removedHolders = append(removedHolders, id)
		} else {
			kept = append(kept, id)
		}
	}
	for _, id := range removed {
		if !slices.Contains(holders, id) {
			removedOthers = append(removedOthers, id)
		}
	}
	e.RoomAccessEnded(roomID, api.RoomAccessEndedReasonWiped, kept...)
	if e.Hub == nil {
		return
	}
	if len(removedHolders) > 0 {
		notice, err := encodeEvent(api.EventTypeRoomAccessEnded, "", func(p *api.Event_Payload) error {
			return p.FromRoomAccessEnded(api.RoomAccessEnded{RoomId: roomID, Reason: api.RoomAccessEndedReasonWiped})
		})
		if err != nil {
			// Without the notice, the close code still tells clients.
			e.Logger.Error("room.access.ended not encoded", "error", err)
		}
		e.Hub.RevokeSessions(func(s identity.Session) bool { return slices.Contains(removedHolders, s.Visitor.ID) }, notice)
	}
	if len(removedOthers) > 0 {
		e.Hub.RevokeSessions(func(s identity.Session) bool { return slices.Contains(removedOthers, s.Visitor.ID) }, nil)
	}
}

// AccessRevoked sends access.revoked to every live-update connection open so
// far and closes it, once the access link has been replaced.
func (e Events) AccessRevoked() {
	data, err := encodeEvent(api.EventTypeAccessRevoked, "", func(p *api.Event_Payload) error {
		return p.FromAccessRevoked(api.AccessRevoked{Reason: api.AccessRevokedReasonLinkReplaced})
	})
	if err != nil {
		// Without the notice, the close code still tells clients.
		e.Logger.Error("access.revoked not encoded", "error", err)
	}
	e.Hub.Revoke(data)
}

// publish publishes an event of type typ whose payload setPayload fills in;
// roomID is the room the event is about, if it is about what happens inside
// one.
func (e Events) publish(typ api.EventType, roomID string, setPayload func(*api.Event_Payload) error) {
	e.publishTo(realtime.Event{RoomID: roomID}, typ, roomID, setPayload)
}

// publishTo publishes an event as publish does, to the connections scope
// selects. An event about a room as a whole, not what happens inside it, is
// scoped to the room but names no room in its envelope.
func (e Events) publishTo(scope realtime.Event, typ api.EventType, roomID string, setPayload func(*api.Event_Payload) error) {
	data, err := encodeEvent(typ, roomID, setPayload)
	if err != nil {
		e.Logger.Error("live update not published", "type", typ, "error", err)
		return
	}
	scope.Data = data
	e.Hub.Publish(scope)
}

// encodeEvent encodes an event of type typ as publish describes.
func encodeEvent(typ api.EventType, roomID string, setPayload func(*api.Event_Payload) error) ([]byte, error) {
	event := api.Event{
		V:         api.EventVN1,
		Type:      typ,
		EventId:   ulid.Make().String(),
		RoomId:    roomID,
		Timestamp: time.Now().UTC().Truncate(time.Millisecond),
	}
	if err := setPayload(&event.Payload); err != nil {
		return nil, err
	}
	return json.Marshal(event)
}

// VisitorColourChanged publishes an explicit saved colour to every identity
// that can see its author, including every tab of its author. It reveals no
// one's connections.
func (e Events) VisitorColourChanged(c identity.Colour) {
	e.publishTo(realtime.Event{AboutIdentityID: c.VisitorID}, api.EventTypeVisitorColourChanged, "", func(p *api.Event_Payload) error {
		return p.FromVisitorColour(colourBody(c))
	})
}

// AttachmentsExpired publishes committed posted tombstones in their room.
func (e Events) AttachmentsExpired(expiry attachments.Expiry) {
	e.publish(api.EventTypeAttachmentsExpired, expiry.RoomID, func(p *api.Event_Payload) error {
		return p.FromAttachmentsExpired(api.AttachmentsExpired{AttachmentIds: expiry.IDs})
	})
}
