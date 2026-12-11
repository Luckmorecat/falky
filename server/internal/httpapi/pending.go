package httpapi

import (
	"context"
	"errors"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/rooms"
)

// The contract describes these operations before the server implements them.
// Each one refuses its caller as the finished operation will, then answers
// 501, so nothing changes until it is implemented. Handlers move out of this
// file as they are implemented; once it is empty, it goes.

var pending = api.Error{Code: "not_implemented", Message: "this operation is not available yet"}

const pendingStatus = 501

func (s *server) AdminRemoveRoom(ctx context.Context, _ api.AdminRemoveRoomRequestObject) (api.AdminRemoveRoomResponseObject, error) {
	if _, ok := s.admin(ctx); !ok {
		return nil, nil
	}
	return api.AdminRemoveRoomdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) AdminListRemovedRooms(ctx context.Context, _ api.AdminListRemovedRoomsRequestObject) (api.AdminListRemovedRoomsResponseObject, error) {
	if _, ok := s.admin(ctx); !ok {
		return nil, nil
	}
	return api.AdminListRemovedRoomsdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) AdminRestoreRoom(ctx context.Context, _ api.AdminRestoreRoomRequestObject) (api.AdminRestoreRoomResponseObject, error) {
	if _, ok := s.admin(ctx); !ok {
		return nil, nil
	}
	return api.AdminRestoreRoomdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) OverseerListPrivateRooms(ctx context.Context, _ api.OverseerListPrivateRoomsRequestObject) (api.OverseerListPrivateRoomsResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerListPrivateRoomsdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) OverseerRemovePrivateRoom(ctx context.Context, _ api.OverseerRemovePrivateRoomRequestObject) (api.OverseerRemovePrivateRoomResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerRemovePrivateRoomdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) OverseerGetRoomLink(ctx context.Context, _ api.OverseerGetRoomLinkRequestObject) (api.OverseerGetRoomLinkResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerGetRoomLinkdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) OverseerReplaceRoomLink(ctx context.Context, _ api.OverseerReplaceRoomLinkRequestObject) (api.OverseerReplaceRoomLinkResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerReplaceRoomLinkdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) OverseerTakeRoomAccess(ctx context.Context, _ api.OverseerTakeRoomAccessRequestObject) (api.OverseerTakeRoomAccessResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerTakeRoomAccessdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) OverseerRemoveRoomAccess(ctx context.Context, _ api.OverseerRemoveRoomAccessRequestObject) (api.OverseerRemoveRoomAccessResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerRemoveRoomAccessdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) OverseerAllowRoomAccess(ctx context.Context, _ api.OverseerAllowRoomAccessRequestObject) (api.OverseerAllowRoomAccessResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerAllowRoomAccessdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) OverseerListRemovedPrivateRooms(ctx context.Context, _ api.OverseerListRemovedPrivateRoomsRequestObject) (api.OverseerListRemovedPrivateRoomsResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerListRemovedPrivateRoomsdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

func (s *server) OverseerRestorePrivateRoom(ctx context.Context, _ api.OverseerRestorePrivateRoomRequestObject) (api.OverseerRestorePrivateRoomResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerRestorePrivateRoomdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
}

// creatorPending is the answer the room creator operations give for now: the
// refusal the finished operation gives a caller other than the room's room
// creator, or 501 for the room creator.
func (s *server) creatorPending(ctx context.Context, roomID string) (int, api.Error, error) {
	_, err := s.rooms.Link(ctx, roomID, currentVisitor(ctx).ID)
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return 404, api.Error(roomNotFound), nil
	case errors.Is(err, rooms.ErrNotCreator):
		return 403, api.Error(notRoomCreator), nil
	case err != nil:
		return 0, api.Error{}, err
	}
	return pendingStatus, pending, nil
}

func (s *server) ListRoomAccess(ctx context.Context, req api.ListRoomAccessRequestObject) (api.ListRoomAccessResponseObject, error) {
	status, body, err := s.creatorPending(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.ListRoomAccessdefaultJSONResponse{Body: body, StatusCode: status}, nil
}

func (s *server) RemoveRoomAccess(ctx context.Context, req api.RemoveRoomAccessRequestObject) (api.RemoveRoomAccessResponseObject, error) {
	status, body, err := s.creatorPending(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.RemoveRoomAccessdefaultJSONResponse{Body: body, StatusCode: status}, nil
}

func (s *server) AllowRoomAccess(ctx context.Context, req api.AllowRoomAccessRequestObject) (api.AllowRoomAccessResponseObject, error) {
	status, body, err := s.creatorPending(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.AllowRoomAccessdefaultJSONResponse{Body: body, StatusCode: status}, nil
}
