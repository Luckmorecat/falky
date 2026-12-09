package httpapi

import (
	"context"
	"errors"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/rooms"
)

func (s *server) WipeRoom(ctx context.Context, req api.WipeRoomRequestObject) (api.WipeRoomResponseObject, error) {
	if s.wipes == nil {
		return nil, errors.New("wiping rooms is not configured")
	}
	err := s.wipes.Wipe(ctx, req.Id, rooms.Wiper{CreatorID: currentVisitor(ctx).ID})
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		return api.WipeRoom404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case errors.Is(err, rooms.ErrNotCreator):
		return api.WipeRoom403JSONResponse{NotRoomCreatorJSONResponse: notRoomCreator}, nil
	case errors.Is(err, rooms.ErrWipeUnfinished):
		// The room is gone for everyone; what is left goes on the next pass.
		s.logger.WarnContext(ctx, "a wiped room's content is not all removed yet; the next pass retries", "room", req.Id, "error", err)
	case err != nil:
		return nil, err
	}
	return api.WipeRoom204Response{}, nil
}
