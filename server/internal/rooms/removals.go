package rooms

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
)

// ErrPrivateName reports a new name to restore a private room under: a
// private room is restored under its own.
var ErrPrivateName = errors.New("a private room is restored under its own name")

// WithRestorePeriod sets the restore period, the operator's setting: how long
// a removed room can be restored before it is wiped. Without it, or with zero
// or less, a removed room can be restored until the operator wipes it.
func WithRestorePeriod(restore time.Duration) Option {
	return func(s *Service) { s.restore = restore }
}

// RestoreDays is the restore period WithRestorePeriod set, in whole days, as
// the removed room lists give it.
func (s *Service) RestoreDays() int {
	return int(s.restore / (24 * time.Hour))
}

// Remover says who removes and restores rooms, and lists removed ones, which
// decides which rooms they may. Build one with AdminRemover, OverseerRemover
// or OperatorRemover: the zero Remover may remove, restore and list no room.
type Remover struct {
	ordinary, private bool
}

// AdminRemover is an admin, who may remove, restore and list ordinary rooms.
// Callers check that the caller is one first.
func AdminRemover() Remover {
	return Remover{ordinary: true}
}

// OverseerRemover is an overseer, who may remove, restore and list private
// rooms. Callers check that the caller is one first.
func OverseerRemover() Remover {
	return Remover{private: true}
}

// OperatorRemover is the operator, who may remove, restore and list rooms of
// both kinds.
func OperatorRemover() Remover {
	return Remover{ordinary: true, private: true}
}

func (by Remover) may(private bool) bool {
	if private {
		return by.private
	}
	return by.ordinary
}

// Removal is what removing a room did.
type Removal struct {
	// Private reports that the room is a private room.
	Private bool
	// Told are the identities that lost the room: for a private room those
	// with room access to it, its room creator included, and for an ordinary
	// room every identity with server access.
	Told []string
}

// Remove removes the room roomID, if by may, so that it is gone for everyone
// until it is restored or, once the restore period has passed, wiped:
// Authorize answers ErrNotFound, room lists leave it out, and a private
// room's link answers ErrInvalidLink. Everything of it stays: its messages
// and attachments, and a private room's room access, room link, blocks and
// room guests. An ordinary room gives its name up, so another may take it at
// once. A removed private room no longer counts toward its room creator's
// MaxPrivateRooms.
//
// It fails with ErrNotFound for a room that does not exist, is removed
// already, is a private room whose wipe has begun, or is of a kind by may not
// remove.
func (s *Service) Remove(ctx context.Context, roomID string, by Remover) (Removal, error) {
	var r Removal
	now := s.now()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		private, err := checkKind(ctx, tx, roomID)
		if err != nil {
			return err
		}
		if !by.may(private) {
			return ErrNotFound
		}
		r.Private = private
		if private {
			if err := checkManaged(ctx, tx, roomID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO removed_rooms (room_id, removed_at) VALUES (?, ?)", roomID, now.Unix()); err != nil {
				return err
			}
			r.Told, err = accessHolders(ctx, tx, roomID)
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO removed_rooms (room_id, name, removed_at) SELECT id, name, ? FROM rooms WHERE id=?", now.Unix(), roomID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE rooms SET name='removed ' || id WHERE id=?", roomID); err != nil {
			return err
		}
		r.Told, err = identity.WithServerAccess(ctx, tx, now)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return Removal{}, err
	}
	if err != nil {
		return Removal{}, fmt.Errorf("remove room: %w", err)
	}
	return r, nil
}

// Restored is what restoring a room did.
type Restored struct {
	// Room is the room as it now is. A private room is as its room creator
	// sees it.
	Room Room
	// Holders are the identities with room access to a private room, which
	// they have again.
	Holders []string
}

// Restore restores the removed room roomID, if by may, with everything it had
// and under the same ID. An ordinary room takes name, trimmed, or its own when
// name is empty. Restoring a private room counts as using it, and may take its
// room creator past MaxPrivateRooms.
//
// It fails with an ErrInvalidName; ErrNotFound for a room that is not
// removed, whose restore period has passed, whose wipe has begun, or of a
// kind by may not restore; ErrNameTaken when another ordinary room has the
// name; or ErrPrivateName for a private room given a name.
func (s *Service) Restore(ctx context.Context, roomID, name string, by Remover) (Restored, error) {
	if name != "" {
		var err error
		if name, err = identity.CleanName(name); err != nil {
			return Restored{}, err
		}
	}
	var r Restored
	now := s.now()
	s.publishing.Lock()
	defer s.publishing.Unlock()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		removed, err := s.restorable(ctx, tx, roomID)
		if err != nil {
			return err
		}
		if !by.may(removed.Private) {
			return ErrNotFound
		}
		if removed.Private {
			if name != "" {
				return ErrPrivateName
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM removed_rooms WHERE room_id=?", roomID); err != nil {
				return err
			}
			if err := markUsed(ctx, tx, roomID, now); err != nil {
				return err
			}
			var lastUsed int64
			if err := tx.QueryRowContext(ctx, "SELECT last_used_at FROM private_rooms WHERE room_id=?", roomID).Scan(&lastUsed); err != nil {
				return err
			}
			r.Room = s.private(roomID, removed.Name, removed.CreatorID, lastUsed)
			r.Holders, err = accessHolders(ctx, tx, roomID)
			return err
		}
		if name == "" {
			name = removed.Name
		}
		if err := checkNameFree(ctx, tx, name, roomID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM removed_rooms WHERE room_id=?", roomID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE rooms SET name=? WHERE id=?", name, roomID); err != nil {
			return err
		}
		r.Room = Room{ID: roomID, Name: name}
		return nil
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNameTaken) || errors.Is(err, ErrPrivateName) {
		return Restored{}, err
	}
	if err != nil {
		return Restored{}, fmt.Errorf("restore room: %w", err)
	}
	return r, nil
}

// RemovedRoom is a removed room that can still be restored.
type RemovedRoom struct {
	ID string
	// Name is the name the room had when removed; another ordinary room may
	// have taken it since.
	Name    string
	Private bool
	// CreatorID and CreatorName are a private room's room creator's.
	CreatorID, CreatorName string
	RemovedAt              time.Time
	// WipesAt is when the room is wiped unless restored first; zero without a
	// restore period.
	WipesAt time.Time
}

// ListRemoved returns the removed rooms of the kinds by may list that can
// still be restored, most recently removed first.
func (s *Service) ListRemoved(ctx context.Context, by Remover) ([]RemovedRoom, error) {
	list := []RemovedRoom{}
	now := s.now()
	err := s.readOnly(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, removedRooms+" WHERE d.wiped_at IS NULL AND p.wiped_at IS NULL ORDER BY d.removed_at DESC, d.room_id DESC")
		if err != nil {
			return err
		}
		for rows.Next() {
			r, err := s.scanRemoved(rows)
			if err != nil {
				_ = rows.Close()
				return err
			}
			if by.may(r.Private) && !s.expired(r.RemovedAt.Unix(), now) {
				list = append(list, r)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for i, r := range list {
			if !r.Private {
				continue
			}
			creator, err := identity.Profiles(ctx, tx, []string{r.CreatorID}, now)
			if err != nil {
				return err
			}
			list[i].CreatorName = creator[r.CreatorID].Name
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list removed rooms: %w", err)
	}
	return list, nil
}

// removedRooms selects a removed room's record, as scanRemoved reads it, from
// d, its removed room row, and p, its private room row if it has one.
const removedRooms = `SELECT d.room_id, coalesce(p.name, d.name, ''), p.room_id IS NOT NULL, coalesce(p.creator_id, ''), d.removed_at
	FROM removed_rooms d LEFT JOIN private_rooms p ON p.room_id = d.room_id`

func (s *Service) scanRemoved(row interface{ Scan(...any) error }) (RemovedRoom, error) {
	var r RemovedRoom
	var removedAt int64
	if err := row.Scan(&r.ID, &r.Name, &r.Private, &r.CreatorID, &removedAt); err != nil {
		return RemovedRoom{}, err
	}
	r.RemovedAt = time.Unix(removedAt, 0).UTC()
	if s.restore > 0 {
		r.WipesAt = r.RemovedAt.Add(s.restore)
	}
	return r, nil
}

// restorable reads, within tx, the room roomID if it can be restored: it is
// removed, its restore period has not passed and its wipe has not begun. It
// fails with ErrNotFound otherwise.
func (s *Service) restorable(ctx context.Context, tx *sql.Tx, roomID string) (RemovedRoom, error) {
	r, err := s.scanRemoved(tx.QueryRowContext(ctx, removedRooms+" WHERE d.room_id = ? AND d.wiped_at IS NULL AND p.wiped_at IS NULL", roomID))
	if errors.Is(err, sql.ErrNoRows) {
		return RemovedRoom{}, ErrNotFound
	}
	if err != nil {
		return RemovedRoom{}, err
	}
	if s.expired(r.RemovedAt.Unix(), s.now()) {
		return RemovedRoom{}, ErrNotFound
	}
	return r, nil
}

// expired reports whether a room removed at removedAt, in Unix seconds, is
// past its restore period at now. Without a restore period no room is.
func (s *Service) expired(removedAt int64, now time.Time) bool {
	return s.restore > 0 && !time.Unix(removedAt, 0).Add(s.restore).After(now)
}
