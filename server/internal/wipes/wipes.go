// Package wipes wipes private rooms and removed rooms: by their room creator,
// by the operator, once a private room has gone unused or once a removed
// room's restore period has passed, and finishes wipes that stopped part-way.
// It joins the modules a wipe touches; each module removes only its own rows.
//
// A wipe happens in two steps, so that it never leaves a half-wiped room
// reachable and running it again finishes it. The first is one transaction
// under the lifecycle gate: the room's room access ends, its room link stops
// admitting anyone and the room guests it leaves with nothing are removed;
// from then on the room is gone for everyone, and the live and voice effects
// follow at once. The second removes the room's files through the attachment
// cleanup, then in one transaction its attachment rows, messages, reactions
// and rows. A failure in the second step leaves the room gone, and a later
// wipe of it, or the next recurring pass, finishes it.
package wipes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/kisshot/falky/server/internal/attachments"
	"github.com/kisshot/falky/server/internal/chat"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/rooms"
	"github.com/kisshot/falky/server/internal/voice"
)

// Gate is the lifecycle gate, which serializes changes of access with live
// and voice admission.
type Gate interface {
	LockContext(ctx context.Context) error
	Unlock()
}

// Deps are what wiping a room touches.
type Deps struct {
	Rooms       *rooms.Service
	Identity    *identity.Service
	Attachments *attachments.Store
	// Voice, when set, keeps idle wipes away from rooms with someone in their
	// voice, and has the wiped room's voice grants fenced and removed.
	Voice *voice.Service
	Gate  Gate
	// Wiped tells the live connections of the identities whose room access
	// the wipe ended, holders, and of the room guests it removed, removed,
	// who need not be among holders.
	Wiped  func(roomID string, holders, removed []string)
	Logger *slog.Logger
}

// Service wipes rooms.
type Service struct {
	rooms       *rooms.Service
	identity    *identity.Service
	attachments *attachments.Store
	voice       *voice.Service
	gate        Gate
	wiped       func(roomID string, holders, removed []string)
	logger      *slog.Logger
}

// New returns the service over d.
func New(d Deps) *Service {
	return &Service{rooms: d.Rooms, identity: d.Identity, attachments: d.Attachments, voice: d.Voice, gate: d.Gate, wiped: d.Wiped, logger: d.Logger}
}

// Wipe wipes the room roomID as by says. It fails as
// rooms.Service.BeginWipe does, or, once the room is gone, with a
// rooms.ErrWipeUnfinished when its content is not all removed yet; the next
// recurring pass finishes it, as does wiping it again.
func (s *Service) Wipe(ctx context.Context, roomID string, by rooms.Wiper) error {
	if err := s.begin(ctx, roomID, by); err != nil {
		return err
	}
	if s.voice != nil {
		if err := s.voice.CleanupGrants(ctx); err != nil {
			s.logger.WarnContext(ctx, "voice participants not removed after a room was wiped; maintenance retries", "room", roomID, "error", err)
		}
	}
	if err := s.removeContent(ctx, roomID); err != nil {
		return fmt.Errorf("%w: %w", rooms.ErrWipeUnfinished, err)
	}
	return nil
}

// begin is the first step of a wipe. Holding the gate keeps voice admission
// out until the room's grants are fenced, and keeps the voice check of an idle
// room true until the room is gone.
func (s *Service) begin(ctx context.Context, roomID string, by rooms.Wiper) error {
	if err := s.gate.LockContext(ctx); err != nil {
		return err
	}
	defer s.gate.Unlock()
	if by.Idle() {
		inVoice, err := s.inVoice(ctx, roomID)
		if err != nil {
			return err
		}
		if inVoice {
			return rooms.ErrNotDue
		}
	}
	wipe, err := s.rooms.BeginWipe(ctx, roomID, by, s.removeGuests(roomID))
	if err != nil {
		return err
	}
	if wipe.Began {
		s.identity.ReleaseNames(wipe.Removed)
		s.wiped(roomID, wipe.Holders, wipe.Removed)
		msg := "removed room wiped"
		if wipe.Private {
			msg = "private room wiped"
		}
		s.logger.InfoContext(ctx, msg, "room", roomID, "byCreator", by.ByCreator(), "idle", by.Idle(), "expired", by.Expired(), "roomGuestsRemoved", len(wipe.Removed))
	}
	if s.voice != nil {
		if err := s.voice.ValidateGrants(context.WithoutCancel(ctx)); err != nil {
			s.logger.WarnContext(ctx, "voice grants not fenced after a room was wiped; maintenance retries", "room", roomID, "error", err)
		}
	}
	return nil
}

// inVoice reports whether someone is in the voice of the room roomID, as the
// view has it, or holds a voice grant for it, which the view may not show yet.
func (s *Service) inVoice(ctx context.Context, roomID string) (bool, error) {
	if s.voice == nil {
		return false, nil
	}
	if slices.Contains(s.voice.OccupiedRooms(), roomID) {
		return true, nil
	}
	granted, err := s.voice.GrantedRooms(ctx)
	return slices.Contains(granted, roomID), err
}

// removeGuests removes the room guests that wiping the room roomID leaves
// with nothing: among those it ends the room access of, and among those whose
// messages or attachments in it are all they have, such as a room guest who
// lost the room by a replaced link. Only content in rooms that are not being
// wiped keeps them: the content of this room, and of any other whose wipe has
// begun but not finished, is going. Room access cannot keep them through such
// a room either, since beginning its wipe ended it.
func (s *Service) removeGuests(roomID string) rooms.GuestRemover {
	return func(ctx context.Context, tx *sql.Tx, holders []string) ([]string, error) {
		authors, err := chat.AuthorsIn(ctx, tx, roomID)
		if err != nil {
			return nil, err
		}
		owners, err := attachments.OwnersIn(ctx, tx, roomID)
		if err != nil {
			return nil, err
		}
		going, err := rooms.Wiping(ctx, tx)
		if err != nil {
			return nil, err
		}
		candidates := slices.Concat(holders, authors, owners)
		slices.Sort(candidates)
		return s.identity.RemoveRoomGuests(ctx, tx, slices.Compact(candidates), func(ctx context.Context, identityID string) (bool, error) {
			if authored, err := chat.AuthoredOutside(ctx, tx, identityID, going); err != nil || authored {
				return authored, err
			}
			return attachments.OwnsOutside(ctx, tx, identityID, going)
		})
	}
}

// removeContent is the second step of the wipe of the room roomID.
func (s *Service) removeContent(ctx context.Context, roomID string) error {
	return s.attachments.WipeRoom(ctx, roomID,
		func(ctx context.Context, tx *sql.Tx) error { return rooms.CheckWiping(ctx, tx, roomID) },
		func(ctx context.Context, tx *sql.Tx) error {
			if err := chat.DeleteRoom(ctx, tx, roomID); err != nil {
				return err
			}
			return rooms.FinishWipe(ctx, tx, roomID)
		})
}

// Sweep is the recurring pass. It records that the rooms with someone in
// their voice are used, finishes the wipes that stopped part-way, wipes each
// removed room whose restore period has passed, and wipes each private room
// unused for the idle period whose voice has no one in it.
func (s *Service) Sweep(ctx context.Context) error {
	if s.voice != nil {
		if err := s.rooms.MarkUsed(ctx, s.voice.OccupiedRooms()); err != nil {
			return err
		}
	}
	idle, expired, unfinished, err := s.rooms.Due(ctx)
	if err != nil {
		return err
	}
	for _, id := range unfinished {
		if e := s.Wipe(ctx, id, rooms.WipeByOperator()); !errors.Is(e, rooms.ErrNotFound) {
			err = errors.Join(err, e)
		}
	}
	for _, id := range expired {
		if e := s.Wipe(ctx, id, rooms.WipeExpired()); !errors.Is(e, rooms.ErrNotFound) && !errors.Is(e, rooms.ErrNotDue) {
			err = errors.Join(err, e)
		}
	}
	for _, id := range idle {
		if e := s.Wipe(ctx, id, rooms.WipeIdle()); !errors.Is(e, rooms.ErrNotFound) && !errors.Is(e, rooms.ErrNotDue) {
			err = errors.Join(err, e)
		}
	}
	return err
}
