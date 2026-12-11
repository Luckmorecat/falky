package httpapi

import (
	"context"

	"github.com/kisshot/falky/server/internal/api"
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

func (s *server) OverseerRemovePrivateRoom(ctx context.Context, _ api.OverseerRemovePrivateRoomRequestObject) (api.OverseerRemovePrivateRoomResponseObject, error) {
	if _, ok := s.overseer(ctx); !ok {
		return nil, nil
	}
	return api.OverseerRemovePrivateRoomdefaultJSONResponse{Body: pending, StatusCode: pendingStatus}, nil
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
