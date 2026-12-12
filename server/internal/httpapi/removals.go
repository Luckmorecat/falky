package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/rooms"
)

// Admins remove and restore ordinary rooms, and overseers private rooms, as
// the operator's `falky room remove` and `falky room restore` do. Each removal
// and restore logs one line naming the room and the acting account; listing
// changes nothing and logs nothing. A restore holds the lifecycle gate, as a
// removal does until it has told those who lost the room, so no one is told
// of a removal after the restore that undid it.

var removedRoomNotFound = api.RemovedRoomNotFoundJSONResponse{Code: "room_not_found", Message: "no removed room that can still be restored has this ID"}

func (s *server) AdminRemoveRoom(ctx context.Context, req api.AdminRemoveRoomRequestObject) (api.AdminRemoveRoomResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var by identity.Session
	err := s.removeRoom(ctx, req.Id, rooms.AdminRemover(), s.lockInto(ctx, s.admin, &by))
	switch {
	case errors.Is(err, errNotLocked):
		return nil, nil
	case errors.Is(err, rooms.ErrNotFound):
		return api.AdminRemoveRoom404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case err != nil:
		return nil, err
	}
	s.logger.InfoContext(ctx, "admin removed room", "room", req.Id, "by", by.Visitor.ID)
	return api.AdminRemoveRoom204Response{}, nil
}

func (s *server) AdminListRemovedRooms(ctx context.Context, _ api.AdminListRemovedRoomsRequestObject) (api.AdminListRemovedRoomsResponseObject, error) {
	if _, ok := s.admin(ctx); !ok {
		return nil, nil
	}
	list, err := s.rooms.ListRemoved(ctx, rooms.AdminRemover())
	if err != nil {
		return nil, err
	}
	body := api.AdminListRemovedRooms200JSONResponse{RestoreDays: s.rooms.RestoreDays(), Rooms: make([]api.AdminRemovedRoom, 0, len(list))}
	for _, r := range list {
		body.Rooms = append(body.Rooms, api.AdminRemovedRoom{Id: r.ID, Name: r.Name, RemovedAt: r.RemovedAt, WipesAt: r.WipesAt})
	}
	return body, nil
}

func (s *server) AdminRestoreRoom(ctx context.Context, req api.AdminRestoreRoomRequestObject) (api.AdminRestoreRoomResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	by, ok := s.lockAs(ctx, s.admin)
	if !ok {
		return nil, nil
	}
	defer s.lifecycle.Unlock()
	// A name given, even an empty one, must be a valid name; none keeps the
	// room's own.
	var name string
	if req.Body != nil && req.Body.Name != nil {
		var err error
		if name, err = identity.CleanName(*req.Body.Name); err != nil {
			return api.AdminRestoreRoom400JSONResponse{InvalidNameJSONResponse: invalidName(err)}, nil
		}
	}
	restored, err := s.rooms.Restore(ctx, req.Id, name, rooms.AdminRemover())
	switch {
	case errors.Is(err, rooms.ErrInvalidName):
		return api.AdminRestoreRoom400JSONResponse{InvalidNameJSONResponse: invalidName(err)}, nil
	case errors.Is(err, rooms.ErrNotFound):
		return api.AdminRestoreRoom404JSONResponse{RemovedRoomNotFoundJSONResponse: removedRoomNotFound}, nil
	case errors.Is(err, rooms.ErrNameTaken):
		return api.AdminRestoreRoom409JSONResponse(roomNameTaken), nil
	case err != nil:
		return nil, err
	}
	room := restored.Room
	s.logger.InfoContext(ctx, "admin restored room", "room", room.ID, "name", room.Name, "by", by.Visitor.ID)
	s.events.RoomRestored(room, restored.Holders)
	return api.AdminRestoreRoom200JSONResponse{Id: room.ID, Name: room.Name}, nil
}

func (s *server) OverseerRemovePrivateRoom(ctx context.Context, req api.OverseerRemovePrivateRoomRequestObject) (api.OverseerRemovePrivateRoomResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var by identity.Session
	err := s.removeRoom(ctx, req.Id, rooms.OverseerRemover(), s.lockInto(ctx, s.overseer, &by))
	switch {
	case errors.Is(err, errNotLocked):
		return nil, nil
	case errors.Is(err, rooms.ErrNotFound):
		return api.OverseerRemovePrivateRoom404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case err != nil:
		return nil, err
	}
	s.logger.InfoContext(ctx, "overseer removed private room", "room", req.Id, "by", by.Visitor.ID)
	return api.OverseerRemovePrivateRoom204Response{}, nil
}

func (s *server) OverseerListRemovedPrivateRooms(ctx context.Context, _ api.OverseerListRemovedPrivateRoomsRequestObject) (api.OverseerListRemovedPrivateRoomsResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	list, err := s.rooms.ListRemoved(ctx, rooms.OverseerRemover())
	if err != nil {
		return nil, err
	}
	body := api.OverseerListRemovedPrivateRooms200JSONResponse{RestoreDays: s.rooms.RestoreDays(), Rooms: make([]api.AdminRemovedPrivateRoom, 0, len(list))}
	for _, r := range list {
		body.Rooms = append(body.Rooms, api.AdminRemovedPrivateRoom{
			Id:        r.ID,
			Name:      r.Name,
			Creator:   api.RoomCreator{VisitorId: r.CreatorID, Name: r.CreatorName},
			RemovedAt: r.RemovedAt,
			WipesAt:   r.WipesAt,
		})
	}
	return body, nil
}

func (s *server) OverseerRestorePrivateRoom(ctx context.Context, req api.OverseerRestorePrivateRoomRequestObject) (api.OverseerRestorePrivateRoomResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	by, ok := s.lockAs(ctx, s.overseer)
	if !ok {
		return nil, nil
	}
	defer s.lifecycle.Unlock()
	restored, err := s.rooms.Restore(ctx, req.Id, "", rooms.OverseerRemover())
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.OverseerRestorePrivateRoom404JSONResponse{RemovedRoomNotFoundJSONResponse: removedRoomNotFound}, nil
	case err != nil:
		return nil, err
	}
	s.logger.InfoContext(ctx, "overseer restored private room", "room", req.Id, "by", by.Visitor.ID)
	s.events.RoomRestored(restored.Room, restored.Holders)
	return api.OverseerRestorePrivateRoom204Response{}, nil
}

// removeRoom removes the room roomID as by, under the lifecycle gate that lock
// takes as replaceRoomLink describes: those who lose the room are told, with
// reason room_removed, and their voice grants in it are fenced before the gate
// is released.
func (s *server) removeRoom(ctx context.Context, roomID string, by rooms.Remover, lock func() bool) error {
	return s.endRoomAccess(ctx, roomID, api.RoomAccessEndedReasonRoomRemoved, lock, func() ([]string, error) {
		removal, err := s.rooms.Remove(ctx, roomID, by)
		return removal.Told, err
	})
}
