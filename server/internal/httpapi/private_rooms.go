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
	secret, err := s.rooms.Link(ctx, req.Id, currentVisitor(ctx).ID)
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

// ReplaceRoomLink holds the admission gate from the change until room guests'
// voice grants in the room are fenced, so no voice admission slips between.
func (s *server) ReplaceRoomLink(ctx context.Context, req api.ReplaceRoomLinkRequestObject) (api.ReplaceRoomLinkResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	secret, ended, err := func() (string, []string, error) {
		s.lifecycle.Lock()
		defer s.lifecycle.Unlock()
		secret, ended, err := s.rooms.ReplaceLink(ctx, req.Id, currentVisitor(ctx).ID)
		if err != nil {
			return "", nil, err
		}
		s.events.RoomAccessEnded(req.Id, api.RoomAccessEndedReasonLinkReplaced, ended...)
		if s.voice != nil && len(ended) != 0 {
			if err := s.voice.ValidateGrants(context.WithoutCancel(ctx)); err != nil {
				s.logger.WarnContext(ctx, "voice grants not fenced after a room link was replaced; maintenance retries", "room", req.Id, "error", err)
			}
		}
		return secret, ended, nil
	}()
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.ReplaceRoomLink404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case errors.Is(err, rooms.ErrNotCreator):
		return api.ReplaceRoomLink403JSONResponse{NotRoomCreatorJSONResponse: notRoomCreator}, nil
	case err != nil:
		return nil, err
	}
	if s.voice != nil && len(ended) != 0 {
		if err := s.voice.CleanupGrants(context.WithoutCancel(ctx)); err != nil {
			s.logger.WarnContext(ctx, "voice participants not removed after a room link was replaced; maintenance retries", "room", req.Id, "error", err)
		}
	}
	return api.ReplaceRoomLink200JSONResponse(s.roomLink(secret)), nil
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
	if errors.Is(err, rooms.ErrInvalidLink) {
		return api.OpenRoomLink403JSONResponse{InvalidRoomLinkJSONResponse: invalidRoomLink}, nil
	}
	if err != nil {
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
	return api.RoomLink{Url: s.publicOrigin + "/#room=" + secret}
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
	notRoomCreator   = api.NotRoomCreatorJSONResponse{Code: "not_room_creator", Message: "only the room creator may do this"}
	invalidRoomLink  = api.InvalidRoomLinkJSONResponse{Code: "invalid_link", Message: "the room link is not valid"}
	entryRateLimited = api.EntryRateLimitedJSONResponse{Code: "rate_limited", Message: "too many attempts to enter; try again later"}
)
