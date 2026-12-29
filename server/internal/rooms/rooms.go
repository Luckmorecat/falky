// Package rooms owns the rooms visitors talk in, private rooms and room
// access, and the one check of what a visitor may do in a room.
package rooms

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/platform"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations returns the schema migrations of the tables rooms owns.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err) // the directory is embedded above
	}
	return sub
}

// Room is a named place where visitors talk by voice and chat.
type Room struct {
	// ID is a ULID; it never changes.
	ID   string
	Name string
	// Private marks a private room, which only identities with room access
	// see. The fields below are set only for a private room.
	Private bool
	// CreatorID is the room creator's identity.
	CreatorID string
	// LastUsed is when the room was last used.
	LastUsed time.Time
	// WipesAt is when the room is wiped if it stays unused; zero when it is
	// never wiped for going unused.
	WipesAt time.Time
}

// ErrNotFound reports a room ID that names no room.
var ErrNotFound = errors.New("no such room")

// ErrNameTaken reports a name another room has.
var ErrNameTaken = errors.New("another room has this name")

// ErrInvalidName reports a room name that breaks the name rules, which are
// those of visitor names; the wrapping error says which rule.
var ErrInvalidName = identity.ErrInvalidName

// Action is something a visitor does in a room.
type Action int

const (
	// ReadMessages is reading a room's chat.
	ReadMessages Action = iota + 1
	// PostMessage is posting a message in a room's chat.
	PostMessage
	// JoinVoice is joining a room's voice.
	JoinVoice
)

// Service manages the rooms.
type Service struct {
	db        *platform.DB
	publish   func(Room)
	nameTaken func(identity.Visitor) bool
	idle      time.Duration
	restore   time.Duration
	now       func() time.Time
	// publishing holds each change from its write until it has published, so
	// changes are published in the order they are committed.
	publishing sync.Mutex
}

// Option changes how New sets up the Service.
type Option func(*Service)

// WithPublisher makes Create and Rename hand the room they changed to publish
// once the change is committed, in the order they are committed. publish
// must not block.
func WithPublisher(publish func(Room)) Option {
	return func(s *Service) { s.publish = publish }
}

// WithNameCheck makes Authorize refuse joining voice, with
// identity.ErrNameTaken, to a visitor for whom nameTaken reports that another
// connected visitor holds their name: voice stays closed to them until they
// rename.
func WithNameCheck(nameTaken func(identity.Visitor) bool) Option {
	return func(s *Service) { s.nameTaken = nameTaken }
}

// WithIdlePeriod sets how long a private room may go unused before it is
// wiped, the operator's setting. Without it, or with zero, private rooms are
// never wiped for going unused and have no wipe date.
func WithIdlePeriod(idle time.Duration) Option {
	return func(s *Service) { s.idle = idle }
}

// New returns the service over db.
func New(db *platform.DB, opts ...Option) *Service {
	s := &Service{db: db, publish: func(Room) {}, nameTaken: func(identity.Visitor) bool { return false }, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// List returns every ordinary room that is not removed, in the order they
// were created.
func (s *Service) List(ctx context.Context) ([]Room, error) {
	rows, err := s.db.Read().QueryContext(ctx, "SELECT id, name FROM rooms WHERE id NOT IN (SELECT room_id FROM private_rooms) AND id NOT IN (SELECT room_id FROM removed_rooms) ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list rooms: %w", err)
	}
	rooms, err := scanRooms(rows)
	if err != nil {
		return nil, fmt.Errorf("list rooms: %w", err)
	}
	return rooms, nil
}

// Create creates an ordinary room named name, trimmed. It fails with an
// ErrInvalidName, or ErrNameTaken when another ordinary room has the name,
// compared as visitor names are.
func (s *Service) Create(ctx context.Context, name string) (Room, error) {
	name, err := identity.CleanName(name)
	if err != nil {
		return Room{}, err
	}
	r := Room{ID: ulid.Make().String(), Name: name}
	s.publishing.Lock()
	defer s.publishing.Unlock()
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		if err := checkNameFree(ctx, tx, name, ""); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO rooms (id, name, created_at)
			VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`, r.ID, r.Name)
		return err
	})
	if errors.Is(err, ErrNameTaken) {
		return Room{}, err
	}
	if err != nil {
		return Room{}, fmt.Errorf("create room: %w", err)
	}
	s.publish(r)
	return r, nil
}

// Rename changes the name of the ordinary room id to name, trimmed. It fails
// with an ErrInvalidName, ErrNotFound for an unknown room, a removed one or a
// private one, or ErrNameTaken when another ordinary room has the name. A room
// may change the case of its own name.
func (s *Service) Rename(ctx context.Context, id, name string) (Room, error) {
	name, err := identity.CleanName(name)
	if err != nil {
		return Room{}, err
	}
	s.publishing.Lock()
	defer s.publishing.Unlock()
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		if private, err := checkKind(ctx, tx, id); err != nil {
			return err
		} else if private {
			return ErrNotFound
		}
		if err := checkNameFree(ctx, tx, name, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE rooms SET name = ? WHERE id = ?", name, id)
		return err
	})
	if errors.Is(err, ErrNameTaken) || errors.Is(err, ErrNotFound) {
		return Room{}, err
	}
	if err != nil {
		return Room{}, fmt.Errorf("rename room: %w", err)
	}
	r := Room{ID: id, Name: name}
	s.publish(r)
	return r, nil
}

// checkNameFree fails with ErrNameTaken when an ordinary room other than
// exceptID has a name with the same key as name; private room names need not
// be unique, and a removed room has given its name up. The rooms are few, so
// it compares them all; the write transaction keeps another writer from
// adding one meanwhile.
func checkNameFree(ctx context.Context, tx *sql.Tx, name, exceptID string) error {
	rows, err := tx.QueryContext(ctx, "SELECT id, name FROM rooms WHERE id <> ? AND id NOT IN (SELECT room_id FROM private_rooms) AND id NOT IN (SELECT room_id FROM removed_rooms)", exceptID)
	if err != nil {
		return err
	}
	rooms, err := scanRooms(rows)
	if err != nil {
		return err
	}
	key := identity.NameKey(name)
	for _, r := range rooms {
		if identity.NameKey(r.Name) == key {
			return ErrNameTaken
		}
	}
	return nil
}

func scanRooms(rows *sql.Rows) (rooms []Room, err error) {
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var r Room
		if err := rows.Scan(&r.ID, &r.Name); err != nil {
			return nil, err
		}
		rooms = append(rooms, r)
	}
	return rooms, rows.Err()
}

// Authorize is the one check of whether visitor may do action in the room
// roomID; every handler of a room-scoped request calls it first. A private
// room is open to the identities with room access to it, and an ordinary room
// to those with server access; a removed room is open to no one. It fails with
// ErrNotFound for a room that does not exist or is not open to the visitor,
// which a caller cannot tell apart, and with identity.ErrNameTaken when the
// visitor would join voice under a name another connected visitor holds.
// Otherwise the visitor may do everything in the room.
func (s *Service) Authorize(ctx context.Context, visitor identity.Visitor, roomID string, action Action) error {
	err := s.checkOpen(ctx, s.db.Read(), visitor.ID, roomID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("authorize room access: %w", err)
	}
	if err == nil && action == JoinVoice && s.nameTaken(visitor) {
		return identity.ErrNameTaken
	}
	return err
}

// checkOpen fails with ErrNotFound unless the room roomID exists and is open
// to the identity identityID, as Authorize describes.
func (s *Service) checkOpen(ctx context.Context, q identity.Querier, identityID, roomID string) error {
	var exists, private, access bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM rooms WHERE id=?1) AND NOT EXISTS(SELECT 1 FROM removed_rooms WHERE room_id=?1),
		EXISTS(SELECT 1 FROM private_rooms WHERE room_id=?1),
		EXISTS(SELECT 1 FROM room_access WHERE identity_id=?2 AND room_id=?1)`,
		roomID, identityID).Scan(&exists, &private, &access)
	switch {
	case err != nil:
		return err
	case !exists:
		return ErrNotFound
	case private:
		if !access {
			return ErrNotFound
		}
		return nil
	}
	server, err := identity.ServerAccess(ctx, q, identityID, s.now())
	if err != nil {
		return err
	}
	if !server {
		return ErrNotFound
	}
	return nil
}

// checkKind fails with ErrNotFound when no room has the ID id or the room is
// removed, and otherwise reports whether it is private.
func checkKind(ctx context.Context, q identity.Querier, id string) (private bool, err error) {
	var exists bool
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM rooms WHERE id=?1) AND NOT EXISTS(SELECT 1 FROM removed_rooms WHERE room_id=?1),
		EXISTS(SELECT 1 FROM private_rooms WHERE room_id=?1)`, id).Scan(&exists, &private)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, ErrNotFound
	}
	return private, nil
}
