package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/rooms"
)

func (s *server) CreatePrivateRoom(ctx context.Context, req api.CreatePrivateRoomRequestObject) (api.CreatePrivateRoomResponseObject, error) {
	creator := currentVisitor(ctx)
	room, secret, err := s.rooms.CreatePrivate(ctx, creator.ID, req.Body.Name)
	switch {
	case errors.Is(err, rooms.ErrInvalidName):
		return api.CreatePrivateRoom400JSONResponse{InvalidNameJSONResponse: invalidName(err)}, nil
	case errors.Is(err, rooms.ErrNotAllowed):
		return api.CreatePrivateRoom403JSONResponse{Code: "private_rooms_not_allowed", Message: "only accounts the operator allows may create private rooms"}, nil
	case errors.Is(err, rooms.ErrPrivateRoomLimit):
		return api.CreatePrivateRoom409JSONResponse{Code: "private_room_limit", Message: "you have five private rooms already; wipe one first"}, nil
	case err != nil:
		return nil, err
	}
	body := s.roomBody(room, creator.ID)
	s.events.RoomAccessGained(creator.ID, body)
	return api.CreatePrivateRoom201JSONResponse{Room: body, Link: s.roomLink(secret)}, nil
}

func (s *server) GetRoomLink(ctx context.Context, req api.GetRoomLinkRequestObject) (api.GetRoomLinkResponseObject, error) {
	secret, err := s.rooms.Link(ctx, req.Id, asCreator(ctx))
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.GetRoomLink404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case errors.Is(err, rooms.ErrNotCreator):
		return api.GetRoomLink403JSONResponse{NotRoomCreatorJSONResponse: notRoomCreator}, nil
	case err != nil:
		return nil, err
	}
	return api.GetRoomLink200JSONResponse(s.roomLink(secret)), nil
}

func (s *server) ReplaceRoomLink(ctx context.Context, req api.ReplaceRoomLinkRequestObject) (api.ReplaceRoomLinkResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	secret, err := s.replaceRoomLink(ctx, req.Id, asCreator(ctx), s.lockGate)
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.ReplaceRoomLink404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case errors.Is(err, rooms.ErrNotCreator):
		return api.ReplaceRoomLink403JSONResponse{NotRoomCreatorJSONResponse: notRoomCreator}, nil
	case err != nil:
		return nil, err
	}
	return api.ReplaceRoomLink200JSONResponse(s.roomLink(secret)), nil
}

func (s *server) ListRoomAccess(ctx context.Context, req api.ListRoomAccessRequestObject) (api.ListRoomAccessResponseObject, error) {
	access, err := s.rooms.Access(ctx, req.Id, asCreator(ctx))
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.ListRoomAccess404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case errors.Is(err, rooms.ErrNotCreator):
		return api.ListRoomAccess403JSONResponse{NotRoomCreatorJSONResponse: notRoomCreator}, nil
	case err != nil:
		return nil, err
	}
	holders, blocked := accessBody(access)
	return api.ListRoomAccess200JSONResponse{Access: holders, Blocked: blocked}, nil
}

func (s *server) RemoveRoomAccess(ctx context.Context, req api.RemoveRoomAccessRequestObject) (api.RemoveRoomAccessResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	by := currentVisitor(ctx).ID
	err := s.removeRoomAccess(ctx, req.Id, req.VisitorId, rooms.ByCreator(by), func() string { return by }, s.lockGate)
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.RemoveRoomAccess404JSONResponse{RoomAccessNotFoundJSONResponse: api.RoomAccessNotFoundJSONResponse(roomNotFound)}, nil
	case errors.Is(err, rooms.ErrNoAccess):
		return api.RemoveRoomAccess404JSONResponse{RoomAccessNotFoundJSONResponse: roomAccessNotFound}, nil
	case errors.Is(err, rooms.ErrNotCreator):
		return api.RemoveRoomAccess403JSONResponse{NotRoomCreatorJSONResponse: notRoomCreator}, nil
	case errors.Is(err, rooms.ErrIsCreator):
		return api.RemoveRoomAccess409JSONResponse{IdentityIsRoomCreatorJSONResponse: identityIsRoomCreator}, nil
	case err != nil:
		return nil, err
	}
	return api.RemoveRoomAccess204Response{}, nil
}

func (s *server) AllowRoomAccess(ctx context.Context, req api.AllowRoomAccessRequestObject) (api.AllowRoomAccessResponseObject, error) {
	by := currentVisitor(ctx).ID
	allowed, err := s.rooms.Allow(ctx, req.Id, req.VisitorId, rooms.ByCreator(by))
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.AllowRoomAccess404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case errors.Is(err, rooms.ErrNotCreator):
		return api.AllowRoomAccess403JSONResponse{NotRoomCreatorJSONResponse: notRoomCreator}, nil
	case err != nil:
		return nil, err
	}
	if allowed {
		s.logger.InfoContext(ctx, "room access allowed again", "room", req.Id, "identity", req.VisitorId, "by", by)
	}
	return api.AllowRoomAccess204Response{}, nil
}

// asCreator is the caller managing a private room through the room creator
// operations.
func asCreator(ctx context.Context) rooms.Manager {
	return rooms.ByCreator(currentVisitor(ctx).ID)
}

// replaceRoomLink replaces the room link of the private room roomID as by.
// lock takes the lifecycle gate, or answers the request itself and reports
// false; the gate is held from the change until room guests' voice grants in
// the room are fenced, so no voice admission slips between. It returns
// errNotLocked when lock reported false.
func (s *server) replaceRoomLink(ctx context.Context, roomID string, by rooms.Manager, lock func() bool) (string, error) {
	var secret string
	err := s.endRoomAccess(ctx, roomID, api.RoomAccessEndedReasonLinkReplaced, lock, func() ([]string, error) {
		var ended []string
		var err error
		secret, ended, err = s.rooms.ReplaceLink(ctx, roomID, by)
		return ended, err
	})
	return secret, err
}

// removeRoomAccess removes the room access of the identity identityID to the
// private room roomID as by, and blocks it, under the lifecycle gate that lock
// takes as replaceRoomLink describes. actor is the acting account once lock
// took the gate, for the log, which only a removal that ended room access
// writes.
func (s *server) removeRoomAccess(ctx context.Context, roomID, identityID string, by rooms.Manager, actor func() string, lock func() bool) error {
	var ended bool
	err := s.endRoomAccess(ctx, roomID, api.RoomAccessEndedReasonAccessRemoved, lock, func() ([]string, error) {
		var err error
		ended, err = s.rooms.RemoveAccess(ctx, roomID, identityID, by)
		if err != nil || !ended {
			return nil, err
		}
		return []string{identityID}, nil
	})
	if err == nil && ended {
		s.logger.InfoContext(ctx, "room access removed", "room", roomID, "identity", identityID, "by", actor())
	}
	return err
}

// lockGate takes the lifecycle gate for a change any caller may attempt.
func (s *server) lockGate() bool {
	s.lifecycle.Lock()
	return true
}

// errNotLocked reports a change whose lock answered the request itself.
var errNotLocked = errors.New("the lifecycle gate was not taken")

// endRoomAccess runs change, which ends the room access to the private room
// roomID of the identities it returns, under the lifecycle gate that lock
// takes. Before releasing the gate it tells them, with reason, and fences
// their voice grants; once released, it removes them from the room's voice.
func (s *server) endRoomAccess(ctx context.Context, roomID string, reason api.RoomAccessEndedReason, lock func() bool, change func() ([]string, error)) error {
	ended, err := func() ([]string, error) {
		if !lock() {
			return nil, errNotLocked
		}
		defer s.lifecycle.Unlock()
		ended, err := change()
		if err != nil {
			return nil, err
		}
		s.events.RoomAccessEnded(roomID, reason, ended...)
		if s.voice != nil && len(ended) != 0 {
			if err := s.voice.ValidateGrants(context.WithoutCancel(ctx)); err != nil {
				s.logger.WarnContext(ctx, "voice grants not fenced after room access ended; maintenance retries", "room", roomID, "reason", reason, "error", err)
			}
		}
		return ended, nil
	}()
	if err != nil {
		return err
	}
	if s.voice != nil && len(ended) != 0 {
		if err := s.voice.CleanupGrants(context.WithoutCancel(ctx)); err != nil {
			s.logger.WarnContext(ctx, "voice participants not removed after room access ended; maintenance retries", "room", roomID, "reason", reason, "error", err)
		}
	}
	return nil
}

// accessBody is a's lists as the contract has them.
func accessBody(a rooms.Access) ([]api.RoomAccessHolder, []api.BlockedIdentity) {
	holders := make([]api.RoomAccessHolder, 0, len(a.Holders))
	for _, h := range a.Holders {
		holders = append(holders, api.RoomAccessHolder{VisitorId: h.ID, Name: h.Name, Kind: api.IdentityKind(h.Kind), GrantedAt: h.GrantedAt, RoomCreator: h.RoomCreator})
	}
	blocked := make([]api.BlockedIdentity, 0, len(a.Blocked))
	for _, b := range a.Blocked {
		blocked = append(blocked, api.BlockedIdentity{VisitorId: b.ID, Name: b.Name, Kind: api.IdentityKind(b.Kind), BlockedAt: b.BlockedAt})
	}
	return holders, blocked
}

func (s *server) PreviewRoomLink(ctx context.Context, req api.PreviewRoomLinkRequestObject) (api.PreviewRoomLinkResponseObject, error) {
	if !s.allowEntry(ctx) {
		return api.PreviewRoomLink429JSONResponse{EntryRateLimitedJSONResponse: entryRateLimited}, nil
	}
	name, err := s.rooms.Preview(ctx, req.Body.Secret)
	if errors.Is(err, rooms.ErrInvalidLink) {
		return api.PreviewRoomLink403JSONResponse{InvalidRoomLinkJSONResponse: invalidRoomLink}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.PreviewRoomLink200JSONResponse{Name: name}, nil
}

func (s *server) EnterByRoomLink(ctx context.Context, req api.EnterByRoomLinkRequestObject) (api.EnterByRoomLinkResponseObject, error) {
	if !s.allowEntry(ctx) {
		return api.EnterByRoomLink429JSONResponse{EntryRateLimitedJSONResponse: entryRateLimited}, nil
	}
	var roomID string
	v, token, err := s.identity.EnterRoomGuest(ctx, req.Body.Name, func(ctx context.Context, tx *sql.Tx, identityID string) error {
		var err error
		roomID, err = s.rooms.Admit(ctx, tx, req.Body.Secret, identityID)
		return err
	})
	switch {
	case errors.Is(err, rooms.ErrInvalidLink):
		return api.EnterByRoomLink403JSONResponse{InvalidRoomLinkJSONResponse: invalidRoomLink}, nil
	case errors.Is(err, identity.ErrInvalidName):
		return api.EnterByRoomLink400JSONResponse{InvalidNameJSONResponse: invalidName(err)}, nil
	case err != nil:
		return nil, err
	}
	room, err := s.rooms.Get(ctx, roomID, v.ID)
	if err != nil {
		return nil, err
	}
	visitor, err := s.visitorBody(ctx, v)
	if err != nil {
		return nil, err
	}
	return api.EnterByRoomLink201JSONResponse{
		Body:    api.RoomEntry{Visitor: visitor, Room: s.roomBody(room, v.ID)},
		Headers: api.EnterByRoomLink201ResponseHeaders{SetCookie: visitorCookie(token).String()},
	}, nil
}

func (s *server) OpenRoomLink(ctx context.Context, req api.OpenRoomLinkRequestObject) (api.OpenRoomLinkResponseObject, error) {
	if !s.allowEntry(ctx) {
		return api.OpenRoomLink429JSONResponse{EntryRateLimitedJSONResponse: entryRateLimited}, nil
	}
	visitor := currentVisitor(ctx)
	room, gained, err := s.rooms.Open(ctx, req.Body.Secret, visitor.ID)
	switch {
	case errors.Is(err, rooms.ErrInvalidLink):
		return api.OpenRoomLink403JSONResponse(invalidRoomLink), nil
	case errors.Is(err, rooms.ErrBlocked):
		return api.OpenRoomLink403JSONResponse{Code: "room_access_blocked", Message: "your room access to this room was removed; you no longer have access to it"}, nil
	case err != nil:
		return nil, err
	}
	body := s.roomBody(room, visitor.ID)
	if gained {
		s.events.RoomAccessGained(visitor.ID, body)
	}
	return api.OpenRoomLink200JSONResponse(body), nil
}

func (s *server) OpenAccessLink(ctx context.Context, req api.OpenAccessLinkRequestObject) (api.OpenAccessLinkResponseObject, error) {
	if !s.allowEntry(ctx) {
		return api.OpenAccessLink429JSONResponse{EntryRateLimitedJSONResponse: entryRateLimited}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	session, err := s.identity.ValidateSession(ctx, currentSession(ctx))
	if errors.Is(err, identity.ErrNoVisitor) {
		return api.OpenAccessLink401JSONResponse{VisitorRequiredJSONResponse: visitorRequired}, nil
	}
	if err != nil {
		return nil, err
	}
	v, effects, err := s.identity.OpenAccessLink(ctx, session, req.Body.Secret)
	switch {
	case errors.Is(err, identity.ErrWrongSecret), errors.Is(err, identity.ErrNoLink):
		return api.OpenAccessLink403JSONResponse{Code: "invalid_link", Message: "the access link is not valid"}, nil
	case errors.Is(err, identity.ErrNoVisitor):
		return api.OpenAccessLink401JSONResponse{VisitorRequiredJSONResponse: visitorRequired}, nil
	case err != nil:
		return nil, err
	}
	if err := s.lifecycle.Apply(ctx, effects); err != nil {
		return nil, err
	}
	body, err := s.visitorBody(ctx, v)
	if err != nil {
		return nil, err
	}
	return api.OpenAccessLink200JSONResponse(body), nil
}

// allowEntry takes one of the client IP's entry attempts, which the access
// link and room link operations share.
func (s *server) allowEntry(ctx context.Context) bool {
	ip, _ := ctx.Value(clientIPKey{}).(string)
	return s.enterLimit.Allow(ip)
}

// roomBody is r as the identity viewerID sees it in the contract.
func (s *server) roomBody(r rooms.Room, viewerID string) api.Room {
	var occupancy []api.Participant
	if s.voice != nil {
		occupancy = participants(s.voice.Occupancy(r.ID))
	} else {
		occupancy = participants(nil)
	}
	return viewRoom(r, viewerID, occupancy)
}

// viewRoom is the room r as the identity viewerID sees it, with occupancy in
// its voice.
func viewRoom(r rooms.Room, viewerID string, occupancy []api.Participant) api.Room {
	body := api.Room{Id: r.ID, Name: r.Name, Occupancy: occupancy}
	if r.Private {
		body.Private, body.IsCreator = true, r.CreatorID == viewerID
		if wipesAt := r.WipesAt; !wipesAt.IsZero() {
			body.WipesAt = &wipesAt
		}
	}
	return body
}

// roomLink is the room link that carries secret.
func (s *server) roomLink(secret string) api.RoomLink {
	return api.RoomLink{Url: rooms.LinkURL(s.publicOrigin, secret)}
}

// visitorCookie is the visitor cookie that holds token.
func visitorCookie(token string) *http.Cookie {
	return &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/api",
		MaxAge:   cookieMaxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	}
}

var (
	notRoomCreator        = api.NotRoomCreatorJSONResponse{Code: "not_room_creator", Message: "only the room creator may do this"}
	roomAccessNotFound    = api.RoomAccessNotFoundJSONResponse{Code: "room_access_not_found", Message: "the identity has no room access to the room and is not blocked in it"}
	identityIsRoomCreator = api.IdentityIsRoomCreatorJSONResponse{Code: "identity_is_room_creator", Message: "the room creator's room access cannot be removed"}
	invalidRoomLink       = api.InvalidRoomLinkJSONResponse{Code: "invalid_link", Message: "the room link is not valid"}
	entryRateLimited      = api.EntryRateLimitedJSONResponse{Code: "rate_limited", Message: "too many attempts to enter; try again later"}
)
