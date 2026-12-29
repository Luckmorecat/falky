package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/rooms"
)

// The overseer API gives overseer accounts every private room's metadata and
// its room creator's powers in it, never its content: reading messages and
// attachments, voice and live events need room access, which an overseer
// takes like any other through TakeRoomAccess. Each change logs one line
// naming the acting account and never the room link.

func (s *server) OverseerListPrivateRooms(ctx context.Context, _ api.OverseerListPrivateRoomsRequestObject) (api.OverseerListPrivateRoomsResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	list, err := s.rooms.Overseen(ctx)
	if err != nil {
		return nil, err
	}
	body := api.OverseerListPrivateRooms200JSONResponse{Rooms: make([]api.AdminPrivateRoom, 0, len(list))}
	for _, r := range list {
		holders, blocked := accessBody(r.Access)
		body.Rooms = append(body.Rooms, api.AdminPrivateRoom{
			Id:         r.ID,
			Name:       r.Name,
			Creator:    api.RoomCreator{VisitorId: r.CreatorID, Name: r.CreatorName},
			LastUsedAt: r.LastUsed,
			WipesAt:    r.WipesAt,
			Access:     holders,
			Blocked:    blocked,
		})
	}
	return body, nil
}

func (s *server) OverseerGetRoomLink(ctx context.Context, req api.OverseerGetRoomLinkRequestObject) (api.OverseerGetRoomLinkResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	secret, err := s.rooms.Link(ctx, req.Id, rooms.ByOverseer())
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.OverseerGetRoomLink404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case err != nil:
		return nil, err
	}
	return api.OverseerGetRoomLink200JSONResponse(s.roomLink(secret)), nil
}

func (s *server) OverseerReplaceRoomLink(ctx context.Context, req api.OverseerReplaceRoomLinkRequestObject) (api.OverseerReplaceRoomLinkResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var by identity.Session
	secret, err := s.replaceRoomLink(ctx, req.Id, rooms.ByOverseer(), s.lockInto(ctx, s.overseer, &by))
	switch {
	case errors.Is(err, errNotLocked):
		return nil, nil
	case errors.Is(err, rooms.ErrNotFound):
		return api.OverseerReplaceRoomLink404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case err != nil:
		return nil, err
	}
	s.logger.InfoContext(ctx, "overseer replaced room link", "room", req.Id, "by", by.Visitor.ID)
	return api.OverseerReplaceRoomLink200JSONResponse(s.roomLink(secret)), nil
}

func (s *server) OverseerTakeRoomAccess(ctx context.Context, req api.OverseerTakeRoomAccessRequestObject) (api.OverseerTakeRoomAccessResponseObject, error) {
	by, ok := s.overseer(ctx)
	if !ok {
		return nil, nil
	}
	room, gained, err := s.rooms.TakeAccess(ctx, req.Id, by.Visitor.ID)
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.OverseerTakeRoomAccess404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case err != nil:
		return nil, err
	}
	body := s.roomBody(room, by.Visitor.ID)
	if gained {
		s.logger.InfoContext(ctx, "overseer took room access", "room", req.Id, "by", by.Visitor.ID)
		s.events.RoomAccessGained(by.Visitor.ID, body)
	}
	return api.OverseerTakeRoomAccess200JSONResponse(body), nil
}

func (s *server) OverseerRemoveRoomAccess(ctx context.Context, req api.OverseerRemoveRoomAccessRequestObject) (api.OverseerRemoveRoomAccessResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var by identity.Session
	lock := s.lockInto(ctx, s.overseer, &by)
	err := s.removeRoomAccess(ctx, req.Id, req.VisitorId, rooms.ByOverseer(), func() string { return by.Visitor.ID }, lock)
	switch {
	case errors.Is(err, errNotLocked):
		return nil, nil
	case errors.Is(err, rooms.ErrNotFound):
		return api.OverseerRemoveRoomAccess404JSONResponse{RoomAccessNotFoundJSONResponse: api.RoomAccessNotFoundJSONResponse(roomNotFound)}, nil
	case errors.Is(err, rooms.ErrNoAccess):
		return api.OverseerRemoveRoomAccess404JSONResponse{RoomAccessNotFoundJSONResponse: roomAccessNotFound}, nil
	case errors.Is(err, rooms.ErrIsCreator):
		return api.OverseerRemoveRoomAccess409JSONResponse{IdentityIsRoomCreatorJSONResponse: identityIsRoomCreator}, nil
	case err != nil:
		return nil, err
	}
	return api.OverseerRemoveRoomAccess204Response{}, nil
}

func (s *server) OverseerAllowRoomAccess(ctx context.Context, req api.OverseerAllowRoomAccessRequestObject) (api.OverseerAllowRoomAccessResponseObject, error) {
	by, ok := s.overseer(ctx)
	if !ok {
		return nil, nil
	}
	allowed, err := s.rooms.Allow(ctx, req.Id, req.VisitorId, rooms.ByOverseer())
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.OverseerAllowRoomAccess404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case err != nil:
		return nil, err
	}
	if allowed {
		s.logger.InfoContext(ctx, "room access allowed again", "room", req.Id, "identity", req.VisitorId, "by", by.Visitor.ID)
	}
	return api.OverseerAllowRoomAccess204Response{}, nil
}

// lockInto is the lock of an admin's or an overseer's change that ends room
// access: lockAs with guard, which records the caller in by.
func (s *server) lockInto(ctx context.Context, guard func(context.Context) (identity.Session, bool), by *identity.Session) func() bool {
	return func() bool {
		var ok bool
		*by, ok = s.lockAs(ctx, guard)
		return ok
	}
}
