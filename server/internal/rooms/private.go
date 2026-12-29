package rooms

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/kisshot/falky/server/internal/identity"
)

// MaxPrivateRooms is how many private rooms one room creator may have at a
// time.
const MaxPrivateRooms = 5

// ErrNotAllowed reports an identity that may not create private rooms: only
// accounts the operator has marked may.
var ErrNotAllowed = errors.New("may not create private rooms")

// ErrPrivateRoomLimit reports a room creator who has MaxPrivateRooms already.
var ErrPrivateRoomLimit = errors.New("private room limit reached")

// ErrInvalidLink reports a room link secret that is no private room's: wrong,
// or replaced, or its room wiped or removed.
var ErrInvalidLink = errors.New("invalid room link")

// ErrNotCreator reports a caller who may see a room but is not its room
// creator.
var ErrNotCreator = errors.New("not the room creator")

// ErrBlocked reports an identity whose room access to a private room was
// removed: its room link admits it no more until it is allowed again.
var ErrBlocked = errors.New("blocked from the room")

// WithClock makes the Service read the time from now instead of the system
// clock.
func WithClock(now func() time.Time) Option {
	return func(s *Service) { s.now = now }
}

// CreatePrivate creates a private room named name, trimmed, whose room creator
// is the account creatorID, and returns it with its room link's secret. The
// room creator has room access from the start. It fails with an
// ErrInvalidName, ErrNotAllowed unless the operator allows the account to
// create private rooms, or ErrPrivateRoomLimit. A removed private room does
// not count toward the limit.
func (s *Service) CreatePrivate(ctx context.Context, creatorID, name string) (Room, string, error) {
	name, err := identity.CleanName(name)
	if err != nil {
		return Room{}, "", err
	}
	id, secret, now := ulid.Make().String(), rand.Text(), s.now().Unix()
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		allowed, err := identity.MayCreatePrivateRooms(ctx, tx, creatorID)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrNotAllowed
		}
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM private_rooms WHERE creator_id=? AND wiped_at IS NULL AND room_id NOT IN (SELECT room_id FROM removed_rooms)", creatorID).Scan(&n); err != nil {
			return err
		}
		if n >= MaxPrivateRooms {
			return ErrPrivateRoomLimit
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rooms (id, name, created_at)
			VALUES (?, 'private ' || ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`, id, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO private_rooms (room_id, name, creator_id, link_secret, link_hash, created_at, last_used_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, id, name, creatorID, secret, linkHash(secret), now, now); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO room_access (identity_id, room_id, granted_at) VALUES (?, ?, ?)", creatorID, id, now)
		return err
	})
	if errors.Is(err, ErrNotAllowed) || errors.Is(err, ErrPrivateRoomLimit) {
		return Room{}, "", err
	}
	if err != nil {
		return Room{}, "", fmt.Errorf("create private room: %w", err)
	}
	return s.private(id, name, creatorID, now), secret, nil
}

// Preview returns the name of the private room whose room link has secret,
// and nothing else about it. It fails with ErrInvalidLink.
func (s *Service) Preview(ctx context.Context, secret string) (string, error) {
	var name string
	err := s.db.Read().QueryRowContext(ctx, "SELECT name FROM private_rooms WHERE link_hash=? AND wiped_at IS NULL AND room_id NOT IN (SELECT room_id FROM removed_rooms)", linkHash(secret)).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvalidLink
	}
	if err != nil {
		return "", fmt.Errorf("preview room link: %w", err)
	}
	return name, nil
}

// Open gives the identity identityID room access to the private room whose
// room link has secret, and returns the room as that identity sees it and
// whether the room access is new. Opening a link again changes nothing. It
// fails with ErrInvalidLink, or ErrBlocked for an identity whose room access
// to the room was removed.
func (s *Service) Open(ctx context.Context, secret, identityID string) (Room, bool, error) {
	var roomID string
	var gained bool
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		roomID, gained, err = s.admit(ctx, tx, secret, identityID)
		return err
	})
	if errors.Is(err, ErrInvalidLink) || errors.Is(err, ErrBlocked) {
		return Room{}, false, err
	}
	if err != nil {
		return Room{}, false, fmt.Errorf("open room link: %w", err)
	}
	r, err := s.Get(ctx, roomID, identityID)
	return r, gained, err
}

// Admit is Open within the write transaction tx, for an identity being
// created in it, which no block names. It returns the room's ID.
func (s *Service) Admit(ctx context.Context, tx *sql.Tx, secret, identityID string) (string, error) {
	roomID, _, err := s.admit(ctx, tx, secret, identityID)
	return roomID, err
}

func (s *Service) admit(ctx context.Context, tx *sql.Tx, secret, identityID string) (string, bool, error) {
	var roomID string
	err := tx.QueryRowContext(ctx, "SELECT room_id FROM private_rooms WHERE link_hash=? AND wiped_at IS NULL AND room_id NOT IN (SELECT room_id FROM removed_rooms)", linkHash(secret)).Scan(&roomID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrInvalidLink
	}
	if err != nil {
		return "", false, err
	}
	var blocked bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM room_blocks WHERE room_id=? AND identity_id=?)", roomID, identityID).Scan(&blocked); err != nil {
		return "", false, err
	}
	if blocked {
		return "", false, ErrBlocked
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO room_access (identity_id, room_id, granted_at) VALUES (?, ?, ?)
		ON CONFLICT (identity_id, room_id) DO NOTHING`, identityID, roomID, s.now().Unix())
	if err != nil {
		return "", false, err
	}
	n, err := res.RowsAffected()
	return roomID, n == 1, err
}

// Link returns the secret of the room link of the private room roomID to by.
// It fails with ErrNotFound when by may not manage the room: for an overseer
// or the operator, one that is not a private room, is removed, or whose wipe
// has begun; for a room creator, one not open to them, as Authorize does; and
// every room for a Manager built by neither ByCreator nor ByOverseer, or for
// ByCreator without an identity. It fails with ErrNotCreator when the identity
// given to ByCreator is not the room's room creator, which is everyone for an
// ordinary room.
func (s *Service) Link(ctx context.Context, roomID string, by Manager) (string, error) {
	var secret string
	q := s.db.Read()
	err := s.manage(ctx, q, roomID, by, func() error {
		return q.QueryRowContext(ctx, "SELECT link_secret FROM private_rooms WHERE room_id=?", roomID).Scan(&secret)
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotCreator) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("read room link: %w", err)
	}
	return secret, nil
}

// ReplaceLink gives the private room roomID a new room link, so the old one
// admits no one, and returns its secret. Room guests lose their room access
// to the room, and their identities are returned; accounts and guests with
// server access keep theirs, and blocked identities stay blocked. by may as
// Link describes, and it fails as Link does.
func (s *Service) ReplaceLink(ctx context.Context, roomID string, by Manager) (string, []string, error) {
	secret, now := rand.Text(), s.now()
	var ended []string
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		return s.manage(ctx, tx, roomID, by, func() error {
			if _, err := tx.ExecContext(ctx, "UPDATE private_rooms SET link_secret=?, link_hash=? WHERE room_id=?", secret, linkHash(secret), roomID); err != nil {
				return err
			}
			holders, err := accessHolders(ctx, tx, roomID)
			if err != nil {
				return err
			}
			for _, id := range holders {
				roomGuest, err := identity.RoomGuest(ctx, tx, id, now)
				if err != nil {
					return err
				}
				if !roomGuest {
					continue
				}
				if _, err := tx.ExecContext(ctx, "DELETE FROM room_access WHERE identity_id=? AND room_id=?", id, roomID); err != nil {
					return err
				}
				ended = append(ended, id)
			}
			return nil
		})
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotCreator) {
		return "", nil, err
	}
	if err != nil {
		return "", nil, fmt.Errorf("replace room link: %w", err)
	}
	return secret, ended, nil
}

// creatorOnly runs then when the room roomID is open to callerID and callerID
// is its room creator; it fails as Link describes otherwise.
func (s *Service) creatorOnly(ctx context.Context, q identity.Querier, roomID, callerID string, then func(identity.Querier) error) error {
	if err := s.checkOpen(ctx, q, callerID, roomID); err != nil {
		return err
	}
	var creator string
	err := q.QueryRowContext(ctx, "SELECT creator_id FROM private_rooms WHERE room_id=?", roomID).Scan(&creator)
	if errors.Is(err, sql.ErrNoRows) || err == nil && creator != callerID {
		return ErrNotCreator
	}
	if err != nil {
		return err
	}
	return then(q)
}

// ListFor returns the rooms open to the identity identityID, in the order they
// were created: every ordinary room when it has server access, and the
// private rooms it has room access to; never a removed room.
func (s *Service) ListFor(ctx context.Context, identityID string) ([]Room, error) {
	server, err := identity.ServerAccess(ctx, s.db.Read(), identityID, s.now())
	if err != nil {
		return nil, fmt.Errorf("list rooms: %w", err)
	}
	rows, err := s.db.Read().QueryContext(ctx, `SELECT r.id, coalesce(p.name, r.name), p.room_id IS NOT NULL, coalesce(p.creator_id, ''), coalesce(p.last_used_at, 0)
		FROM rooms r LEFT JOIN private_rooms p ON p.room_id = r.id
		WHERE r.id NOT IN (SELECT room_id FROM removed_rooms)
			AND ((p.room_id IS NULL AND ?)
				OR EXISTS(SELECT 1 FROM room_access a WHERE a.room_id = p.room_id AND a.identity_id = ?))
		ORDER BY r.id`, server, identityID)
	if err != nil {
		return nil, fmt.Errorf("list rooms: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var list []Room
	for rows.Next() {
		var r Room
		var lastUsed int64
		if err := rows.Scan(&r.ID, &r.Name, &r.Private, &r.CreatorID, &lastUsed); err != nil {
			return nil, fmt.Errorf("list rooms: %w", err)
		}
		if r.Private {
			r = s.private(r.ID, r.Name, r.CreatorID, lastUsed)
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list rooms: %w", err)
	}
	return list, nil
}

// Get returns the room roomID when it is open to the identity identityID. It
// fails with ErrNotFound otherwise, as Authorize does.
func (s *Service) Get(ctx context.Context, roomID, identityID string) (Room, error) {
	if err := s.checkOpen(ctx, s.db.Read(), identityID, roomID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return Room{}, err
		}
		return Room{}, fmt.Errorf("get room: %w", err)
	}
	r := Room{ID: roomID}
	var private bool
	var creator string
	var lastUsed int64
	err := s.db.Read().QueryRowContext(ctx, `SELECT coalesce(p.name, r.name), p.room_id IS NOT NULL, coalesce(p.creator_id, ''), coalesce(p.last_used_at, 0)
		FROM rooms r LEFT JOIN private_rooms p ON p.room_id = r.id WHERE r.id = ?`, roomID).Scan(&r.Name, &private, &creator, &lastUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return Room{}, ErrNotFound
	}
	if err != nil {
		return Room{}, fmt.Errorf("get room: %w", err)
	}
	if private {
		r = s.private(roomID, r.Name, creator, lastUsed)
	}
	return r, nil
}

// MaySee reports whether the identity viewerID may see the identity otherID:
// itself, both with server access, or both with room access to the same
// private room that is not removed.
func (s *Service) MaySee(ctx context.Context, viewerID, otherID string) (bool, error) {
	if viewerID == otherID {
		return true, nil
	}
	q := s.db.Read()
	var shared bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM room_access a JOIN room_access b ON b.room_id = a.room_id
		WHERE a.identity_id = ? AND b.identity_id = ? AND a.room_id NOT IN (SELECT room_id FROM removed_rooms))`, viewerID, otherID).Scan(&shared)
	if err != nil {
		return false, fmt.Errorf("check who may see whom: %w", err)
	}
	if shared {
		return true, nil
	}
	for _, id := range []string{viewerID, otherID} {
		server, err := identity.ServerAccess(ctx, q, id, s.now())
		if err != nil {
			return false, fmt.Errorf("check who may see whom: %w", err)
		}
		if !server {
			return false, nil
		}
	}
	return true, nil
}

// HasRoomAccess reports whether the identity identityID has room access to
// any private room, read through q. Room access to a removed room counts: it
// comes back with the room when the room is restored.
func HasRoomAccess(ctx context.Context, q identity.Querier, identityID string) (bool, error) {
	var has bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM room_access WHERE identity_id=?)", identityID).Scan(&has)
	return has, err
}

// AccessHolders returns the identities with room access to the private room
// roomID, the ones to tell when the room is gone.
func (s *Service) AccessHolders(ctx context.Context, roomID string) ([]string, error) {
	holders, err := accessHolders(ctx, s.db.Read(), roomID)
	if err != nil {
		return nil, fmt.Errorf("list room access: %w", err)
	}
	return holders, nil
}

// rowsQuerier runs queries that return rows: a *sql.DB or a *sql.Tx.
type rowsQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func accessHolders(ctx context.Context, q rowsQuerier, roomID string) ([]string, error) {
	return identityIDs(ctx, q, "SELECT identity_id FROM room_access WHERE room_id=? ORDER BY identity_id", roomID)
}

func blockedFrom(ctx context.Context, q rowsQuerier, roomID string) ([]string, error) {
	return identityIDs(ctx, q, "SELECT identity_id FROM room_blocks WHERE room_id=? ORDER BY identity_id", roomID)
}

func identityIDs(ctx context.Context, q rowsQuerier, query, roomID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, roomID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, errors.Join(rows.Err(), rows.Close())
}

// private is the private room id as stored. Without an idle period its wipe
// date is zero: it is never wiped for going unused.
func (s *Service) private(id, name, creatorID string, lastUsed int64) Room {
	r := Room{ID: id, Name: name, Private: true, CreatorID: creatorID, LastUsed: time.Unix(lastUsed, 0).UTC()}
	if s.idle > 0 {
		r.WipesAt = r.LastUsed.Add(s.idle)
	}
	return r
}

// LinkURL is the room link that carries secret, on the server reached at
// origin.
func LinkURL(origin, secret string) string {
	return origin + "/#room=" + secret
}

// linkHash is what a room link is looked up by.
func linkHash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}
