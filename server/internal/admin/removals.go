package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/rooms"
)

// RemovedRooms are the removed rooms of both kinds that can still be
// restored, as the operator lists them.
type RemovedRooms struct {
	// RestoreDays is the restore period in whole days.
	RestoreDays int                 `json:"restoreDays"`
	Rooms       []rooms.RemovedRoom `json:"rooms"`
}

// The operator removes and restores rooms of both kinds, as an admin does
// ordinary rooms and an overseer private rooms.
func removalRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("DELETE /rooms/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var private bool
		err := endRoomAccess(r.Context(), deps, id, api.RoomAccessEndedReasonRoomRemoved, func() ([]string, error) {
			removal, err := deps.Rooms.Remove(r.Context(), id, rooms.OperatorRemover())
			private = removal.Private
			return removal.Told, err
		})
		switch {
		case errors.Is(err, rooms.ErrNotFound):
			writeJSON(w, http.StatusNotFound, errorBody{Error: fmt.Sprintf("no room that is not removed has the ID %q", id)})
		case errors.Is(err, errNoLifecycle):
			writeJSON(w, http.StatusServiceUnavailable, errorBody{Error: "lifecycle enforcement unavailable"})
		case err != nil:
			deps.Logger.Error("admin: remove room", "room", id, "error", err)
			writeJSON(w, http.StatusInternalServerError, errorBody{Error: "cannot remove the room"})
		default:
			deps.Logger.Info("operator removed room", "room", id, "private", private, "by", "operator")
			writeJSON(w, http.StatusOK, struct{}{})
		}
	})
	mux.HandleFunc("GET /rooms/removed", func(w http.ResponseWriter, r *http.Request) {
		list, err := deps.Rooms.ListRemoved(r.Context(), rooms.OperatorRemover())
		if err != nil {
			deps.Logger.Error("admin: list removed rooms", "error", err)
			writeJSON(w, http.StatusInternalServerError, errorBody{Error: "cannot list removed rooms"})
			return
		}
		writeJSON(w, http.StatusOK, RemovedRooms{RestoreDays: deps.Rooms.RestoreDays(), Rooms: list})
	})
	mux.HandleFunc("POST /rooms/{id}/restore", func(w http.ResponseWriter, r *http.Request) {
		var body roomNameBody
		if !decode(w, r, &body) {
			return
		}
		// Under the gate a removal holds until it has told those who lost the
		// room, so they are told of a restore only after it.
		if deps.Lifecycle == nil {
			writeJSON(w, http.StatusServiceUnavailable, errorBody{Error: "lifecycle enforcement unavailable"})
			return
		}
		deps.Lifecycle.Lock()
		defer deps.Lifecycle.Unlock()
		id := r.PathValue("id")
		restored, err := deps.Rooms.Restore(r.Context(), id, body.Name, rooms.OperatorRemover())
		switch {
		case errors.Is(err, rooms.ErrNotFound):
			writeJSON(w, http.StatusNotFound, errorBody{Error: fmt.Sprintf("no removed room that can still be restored has the ID %q", id)})
		case errors.Is(err, rooms.ErrInvalidName), errors.Is(err, rooms.ErrPrivateName):
			writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
		case errors.Is(err, rooms.ErrNameTaken):
			writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
		case err != nil:
			deps.Logger.Error("admin: restore room", "room", id, "error", err)
			writeJSON(w, http.StatusInternalServerError, errorBody{Error: "cannot restore the room"})
		default:
			room := restored.Room
			deps.Logger.Info("operator restored room", "room", id, "private", room.Private, "by", "operator")
			if deps.Events != nil {
				deps.Events.RoomRestored(room, restored.Holders)
			}
			writeJSON(w, http.StatusOK, roomBody{ID: room.ID, Name: room.Name})
		}
	})
}

// RemoveRoom removes the room id, of either kind.
func (c *Client) RemoveRoom(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodDelete, "/rooms/"+url.PathEscape(id), nil, &out)
}

// RemovedRooms lists the removed rooms of both kinds that can still be
// restored.
func (c *Client) RemovedRooms(ctx context.Context) (RemovedRooms, error) {
	var out RemovedRooms
	err := c.do(ctx, http.MethodGet, "/rooms/removed", nil, &out)
	return out, err
}

// RestoreRoom restores the removed room id and returns its name. An ordinary
// room takes name, or its own when name is empty; a private room keeps its
// own and refuses a name.
func (c *Client) RestoreRoom(ctx context.Context, id, name string) (string, error) {
	var out roomBody
	err := c.do(ctx, http.MethodPost, "/rooms/"+url.PathEscape(id)+"/restore", roomNameBody{Name: name}, &out)
	return out.Name, err
}
