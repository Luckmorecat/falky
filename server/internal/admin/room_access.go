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

// Events tells live connections that room access ended, or that a room was
// restored.
type Events interface {
	RoomAccessEnded(roomID string, reason api.RoomAccessEndedReason, identityIDs ...string)
	RoomRestored(room rooms.Room, holders []string)
}

// The operator manages a private room's room link and room access as an
// overseer does, as rooms.ByOverseer may.
func roomAccessRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /rooms/{id}/access", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		access, err := deps.Rooms.Access(r.Context(), id, rooms.ByOverseer())
		if roomAccessError(w, deps, "list room access", id, err) {
			return
		}
		writeJSON(w, http.StatusOK, access)
	})
	mux.HandleFunc("DELETE /rooms/{id}/access/{identity}", func(w http.ResponseWriter, r *http.Request) {
		id, identityID := r.PathValue("id"), r.PathValue("identity")
		var ended bool
		err := endRoomAccess(r.Context(), deps, id, api.RoomAccessEndedReasonAccessRemoved, func() ([]string, error) {
			var err error
			ended, err = deps.Rooms.RemoveAccess(r.Context(), id, identityID, rooms.ByOverseer())
			if err != nil || !ended {
				return nil, err
			}
			return []string{identityID}, nil
		})
		switch {
		case errors.Is(err, rooms.ErrIsCreator):
			writeJSON(w, http.StatusConflict, errorBody{Error: "the room creator's room access cannot be removed"})
		case errors.Is(err, rooms.ErrNoAccess):
			writeJSON(w, http.StatusNotFound, errorBody{Error: fmt.Sprintf("the identity %q has no room access to the room and is not blocked in it", identityID)})
		case roomAccessError(w, deps, "remove room access", id, err):
		default:
			if ended {
				deps.Logger.Info("room access removed", "room", id, "identity", identityID, "by", "operator")
			}
			writeJSON(w, http.StatusOK, struct{}{})
		}
	})
	mux.HandleFunc("DELETE /rooms/{id}/blocked/{identity}", func(w http.ResponseWriter, r *http.Request) {
		id, identityID := r.PathValue("id"), r.PathValue("identity")
		allowed, err := deps.Rooms.Allow(r.Context(), id, identityID, rooms.ByOverseer())
		if roomAccessError(w, deps, "allow room access", id, err) {
			return
		}
		if allowed {
			deps.Logger.Info("room access allowed again", "room", id, "identity", identityID, "by", "operator")
		}
		writeJSON(w, http.StatusOK, struct{}{})
	})
	mux.HandleFunc("GET /rooms/{id}/link", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		secret, err := deps.Rooms.Link(r.Context(), id, rooms.ByOverseer())
		if roomAccessError(w, deps, "read room link", id, err) {
			return
		}
		writeJSON(w, http.StatusOK, linkBody{Link: rooms.LinkURL(deps.PublicOrigin, secret)})
	})
	mux.HandleFunc("POST /rooms/{id}/link", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var secret string
		err := endRoomAccess(r.Context(), deps, id, api.RoomAccessEndedReasonLinkReplaced, func() ([]string, error) {
			var ended []string
			var err error
			secret, ended, err = deps.Rooms.ReplaceLink(r.Context(), id, rooms.ByOverseer())
			return ended, err
		})
		if roomAccessError(w, deps, "replace room link", id, err) {
			return
		}
		deps.Logger.Info("room link replaced", "room", id, "by", "operator")
		writeJSON(w, http.StatusOK, linkBody{Link: rooms.LinkURL(deps.PublicOrigin, secret)})
	})
}

// roomAccessError answers what err says went wrong doing what in the private
// room roomID and reports whether there was an error.
func roomAccessError(w http.ResponseWriter, deps Deps, what, roomID string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, rooms.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorBody{Error: fmt.Sprintf("no private room has the ID %q", roomID)})
	case errors.Is(err, errNoLifecycle):
		writeJSON(w, http.StatusServiceUnavailable, errorBody{Error: "lifecycle enforcement unavailable"})
	default:
		deps.Logger.Error("admin: "+what, "room", roomID, "error", err)
		writeJSON(w, http.StatusInternalServerError, errorBody{Error: "cannot " + what})
	}
	return true
}

var errNoLifecycle = errors.New("lifecycle enforcement unavailable")

// endRoomAccess runs change, which ends the room access to the private room
// roomID of the identities it returns, under the lifecycle gate. Before
// releasing the gate it tells them, with reason, and fences their voice
// grants, so no voice admission slips between; once released, it removes
// them from the room's voice.
func endRoomAccess(ctx context.Context, deps Deps, roomID string, reason api.RoomAccessEndedReason, change func() ([]string, error)) error {
	if deps.Lifecycle == nil {
		return errNoLifecycle
	}
	ended, err := func() ([]string, error) {
		deps.Lifecycle.Lock()
		defer deps.Lifecycle.Unlock()
		ended, err := change()
		if err != nil || len(ended) == 0 {
			return nil, err
		}
		if deps.Events != nil {
			deps.Events.RoomAccessEnded(roomID, reason, ended...)
		}
		if deps.Voice != nil {
			if err := deps.Voice.ValidateGrants(context.WithoutCancel(ctx)); err != nil {
				deps.Logger.Warn("voice grants not fenced after room access ended; maintenance retries", "room", roomID, "reason", reason, "error", err)
			}
		}
		return ended, nil
	}()
	if err != nil || len(ended) == 0 || deps.Voice == nil {
		return err
	}
	if err := deps.Voice.CleanupGrants(context.WithoutCancel(ctx)); err != nil {
		deps.Logger.Warn("voice participants not removed after room access ended; maintenance retries", "room", roomID, "reason", reason, "error", err)
	}
	return nil
}

// RoomAccess returns who has room access to the private room id and who is
// blocked in it.
func (c *Client) RoomAccess(ctx context.Context, id string) (rooms.Access, error) {
	var out rooms.Access
	err := c.do(ctx, http.MethodGet, "/rooms/"+url.PathEscape(id)+"/access", nil, &out)
	return out, err
}

// RemoveRoomAccess ends the room access of the identity identityID to the
// private room id and blocks it there.
func (c *Client) RemoveRoomAccess(ctx context.Context, id, identityID string) error {
	var out struct{}
	return c.do(ctx, http.MethodDelete, "/rooms/"+url.PathEscape(id)+"/access/"+url.PathEscape(identityID), nil, &out)
}

// AllowRoomAccess ends the block of the identity identityID in the private
// room id.
func (c *Client) AllowRoomAccess(ctx context.Context, id, identityID string) error {
	var out struct{}
	return c.do(ctx, http.MethodDelete, "/rooms/"+url.PathEscape(id)+"/blocked/"+url.PathEscape(identityID), nil, &out)
}

// RoomLink returns the room link of the private room id.
func (c *Client) RoomLink(ctx context.Context, id string) (string, error) {
	var body linkBody
	err := c.do(ctx, http.MethodGet, "/rooms/"+url.PathEscape(id)+"/link", nil, &body)
	return body.Link, err
}

// ReplaceRoomLink gives the private room id a new room link and returns it.
// Room guests lose their room access to the room.
func (c *Client) ReplaceRoomLink(ctx context.Context, id string) (string, error) {
	var body linkBody
	err := c.do(ctx, http.MethodPost, "/rooms/"+url.PathEscape(id)+"/link", nil, &body)
	return body.Link, err
}
