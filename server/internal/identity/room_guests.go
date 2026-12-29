package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"
)

// Querier is what the package's lookups for other modules read through: the
// read pool or a write transaction.
type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// RoomAccessCheck reports whether the identity identityID has room access to
// any private room, read through q.
type RoomAccessCheck func(ctx context.Context, q Querier, identityID string) (bool, error)

// WithRoomAccess makes replacing the access link keep the guests that hasAccess
// reports as having room access, as room guests. Without it, replacing the
// access link ends every guest's session.
func WithRoomAccess(hasAccess RoomAccessCheck) Option {
	return func(s *Service) { s.roomAccess = hasAccess }
}

// ServerAccess reports whether the identity identityID has server access at
// now: it is an account that is not disabled, whatever its sessions, or a
// guest with a session that has not expired and is bound to the current
// access link. A guest without it is a room guest, who sees only the private
// rooms it has room access to.
func ServerAccess(ctx context.Context, q Querier, identityID string, now time.Time) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM accounts WHERE identity_id=? AND disabled=0)
		OR EXISTS(SELECT 1 `+serverGuestSessions+` AND t.identity_id=?)`,
		identityID, now.Unix(), identityID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check server access: %w", err)
	}
	return ok, nil
}

// RowsQuerier is a Querier that also runs queries returning rows: the read
// pool or a write transaction.
type RowsQuerier interface {
	Querier
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// WithServerAccess returns, read through q, every identity with server access
// at now, as ServerAccess describes, in ID order.
func WithServerAccess(ctx context.Context, q RowsQuerier, now time.Time) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT identity_id FROM accounts WHERE disabled=0
		UNION SELECT t.identity_id `+serverGuestSessions+` ORDER BY 1`, now.Unix())
	if err != nil {
		return nil, fmt.Errorf("list identities with server access: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("list identities with server access: %w", err)
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("list identities with server access: %w", err)
	}
	return ids, nil
}

// serverGuestSessions selects the guest sessions that give server access: not
// expired at the first argument, in Unix seconds, bound to the current access
// link, and of identities that are not accounts.
const serverGuestSessions = `FROM sessions t JOIN access g ON g.id=1
	WHERE t.account_id IS NULL AND t.access_generation=g.generation AND t.expires_at>?
		AND NOT EXISTS(SELECT 1 FROM accounts x WHERE x.identity_id=t.identity_id)`

// RoomGuest reports whether the identity identityID is a room guest at now:
// not an account, and without server access.
func RoomGuest(ctx context.Context, q Querier, identityID string, now time.Time) (bool, error) {
	var account bool
	if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM accounts WHERE identity_id=?)", identityID).Scan(&account); err != nil {
		return false, fmt.Errorf("check room guest: %w", err)
	}
	if account {
		return false, nil
	}
	server, err := ServerAccess(ctx, q, identityID, now)
	return !server, err
}

// MayCreatePrivateRooms reports whether the identity identityID is an
// enabled account with CreatePrivateRooms.
func MayCreatePrivateRooms(ctx context.Context, q Querier, identityID string) (bool, error) {
	return Permitted(ctx, q, identityID, CreatePrivateRooms)
}

// Markers are what an identity may do beyond its own rooms, as clients show it.
type Markers struct {
	// RoomGuest is set for a room guest: not an account, and without server
	// access.
	RoomGuest bool
	// MayCreatePrivateRooms is set for an account the operator allows to.
	MayCreatePrivateRooms bool
}

// Markers reads the markers of the identity identityID.
func (s *Service) Markers(ctx context.Context, identityID string) (Markers, error) {
	roomGuest, err := RoomGuest(ctx, s.db.Read(), identityID, s.now())
	if err != nil {
		return Markers{}, err
	}
	create, err := MayCreatePrivateRooms(ctx, s.db.Read(), identityID)
	if err != nil {
		return Markers{}, err
	}
	return Markers{RoomGuest: roomGuest, MayCreatePrivateRooms: create}, nil
}

// EnterRoomGuest admits a new room guest named name: an identity with a guest
// session that has no server access. admit runs first in the same
// transaction with the new identity's ID; it checks the room link and gives
// room access, and its error is returned wrapped, before any name is checked,
// so a caller without a valid link learns nothing about names. A name that is invalid fails with an
// ErrInvalidName; one that a connected identity holds or an account reserves
// is not refused, and the room guest receives another name instead.
func (s *Service) EnterRoomGuest(ctx context.Context, name string, admit func(ctx context.Context, tx *sql.Tx, identityID string) error) (Visitor, string, error) {
	v := Visitor{ID: ulid.Make().String()}
	var token string
	s.reservations.mu.Lock()
	defer s.reservations.mu.Unlock()
	now := s.now()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if err := admit(ctx, tx, v.ID); err != nil {
			return err
		}
		clean, err := CleanName(name)
		if err != nil {
			return err
		}
		v.Name, err = s.yieldingName(ctx, tx, clean, v.ID, now)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO identities (id, name, created_at)
			VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`, v.ID, v.Name); err != nil {
			return err
		}
		v.Colour, err = s.allocateColour(ctx, tx, v.ID)
		if err != nil {
			return err
		}
		_, token, err = s.issueScopedSession(ctx, tx, v.ID, Guest, sessionAuthentication{method: "guest_link", authenticatedAt: now.Unix()}, false)
		return err
	})
	if errors.Is(err, ErrInvalidName) {
		return Visitor{}, "", err
	}
	if err != nil {
		return Visitor{}, "", fmt.Errorf("enter room guest: %w", err)
	}
	s.reservations.reserve(NameKey(v.Name), v.ID, now)
	return v, token, nil
}

// OpenAccessLink gives the room guest whose session is session server access
// when secret is the current access link's, keeping its identity, name,
// messages and room access. An identity that has server access already is
// left as it is. When the room guest's name is reserved by an account or held
// by an identity with server access, the room guest receives another name; a
// room guest holding it yields it instead. It fails with ErrWrongSecret or
// ErrNoVisitor.
func (s *Service) OpenAccessLink(ctx context.Context, session Session, secret string) (Visitor, Effects, error) {
	var effects Effects
	s.reservations.mu.Lock()
	defer s.reservations.mu.Unlock()
	now := s.now()
	identityID := session.Visitor.ID
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if err := checkAccessSecret(ctx, tx, secret); err != nil {
			return err
		}
		current, err := s.sessionByID(ctx, tx, session.ID)
		if err != nil {
			return err
		}
		if current.Visitor.ID != identityID {
			return ErrNoVisitor
		}
		if !current.RoomGuest {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET access_generation=(SELECT generation FROM access WHERE id=1)
			WHERE id=? AND account_id IS NULL AND access_generation IS NULL`, session.ID); err != nil {
			return err
		}
		effects.Refresh = append(effects.Refresh, identityID)
		return s.claimAsServer(ctx, tx, current.Visitor, now, &effects)
	})
	if errors.Is(err, ErrWrongSecret) || errors.Is(err, ErrNoVisitor) {
		return Visitor{}, Effects{}, err
	}
	if err != nil {
		return Visitor{}, Effects{}, fmt.Errorf("open access link: %w", err)
	}
	s.applyNameEffects(effects)
	v, err := s.visitorRecord(ctx, s.db.Read(), identityID)
	if err != nil {
		return Visitor{}, Effects{}, fmt.Errorf("open access link: %w", err)
	}
	return v, effects, nil
}

// checkAccessSecret fails with ErrWrongSecret unless secret is the current
// access link's, comparing in the same time whatever the secrets are.
func checkAccessSecret(ctx context.Context, q Querier, secret string) error {
	var current string
	if err := q.QueryRowContext(ctx, "SELECT link_secret FROM access WHERE id = 1").Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoLink
		}
		return err
	}
	want, got := sha256.Sum256([]byte(current)), sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
		return ErrWrongSecret
	}
	return nil
}

// claimAsServer settles the name of v, who has just gained server access: a
// room guest holding it yields it, and v receives another name when an
// account reserves it or an identity with server access holds it. The caller
// holds s.reservations.mu.
func (s *Service) claimAsServer(ctx context.Context, tx *sql.Tx, v Visitor, now time.Time, effects *Effects) error {
	key := NameKey(v.Name)
	if err := s.reservedName(ctx, tx, key, v.ID); errors.Is(err, ErrNameTaken) {
		return s.displaceSelf(ctx, tx, v, now, effects)
	} else if err != nil {
		return err
	}
	err := s.takeFromRoomGuest(ctx, tx, key, v.ID, now, false, effects)
	if errors.Is(err, ErrNameTaken) {
		return s.displaceSelf(ctx, tx, v, now, effects)
	}
	return err
}

// yields reports whether the identity holderID yields its name at now to an
// identity with server access: whether it is a room guest.
func (s *Service) yields(ctx context.Context, q Querier, holderID string, now time.Time) (bool, error) {
	return RoomGuest(ctx, q, holderID, now)
}

// displace gives the room guest holderID another name. The caller holds
// s.reservations.mu and applies effects after commit, which moves the room
// guest's hold to its new name.
func (s *Service) displace(ctx context.Context, tx *sql.Tx, holderID string, now time.Time, effects *Effects) error {
	v, err := s.visitorRecord(ctx, tx, holderID)
	if err != nil {
		return err
	}
	return s.displaceSelf(ctx, tx, v, now, effects)
}

// displaceSelf gives v another name and lists v among the displaced, whose
// clients refresh to learn it. The caller holds s.reservations.mu.
func (s *Service) displaceSelf(ctx context.Context, tx *sql.Tx, v Visitor, now time.Time, effects *Effects) error {
	name, err := s.otherName(ctx, tx, v.Name, v.ID, now)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE identities SET name=? WHERE id=?", name, v.ID); err != nil {
		return err
	}
	v.Name = name
	effects.Displaced = append(effects.Displaced, v)
	return nil
}

// yieldingName is name when it is free for the room guest identityID, and
// otherwise another name: a room guest's name never keeps anyone from theirs.
// The caller holds s.reservations.mu.
func (s *Service) yieldingName(ctx context.Context, q queryer, name, identityID string, now time.Time) (string, error) {
	free, err := s.nameFree(ctx, q, name, identityID, now)
	if err != nil || free {
		return name, err
	}
	return s.otherName(ctx, q, name, identityID, now)
}

// nameFree reports whether name is free for identityID: no account reserves it
// and no other identity holds it. The caller holds s.reservations.mu.
func (s *Service) nameFree(ctx context.Context, q queryer, name, identityID string, now time.Time) (bool, error) {
	key := NameKey(name)
	if err := s.reservedName(ctx, q, key, identityID); errors.Is(err, ErrNameTaken) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return !s.reservations.takenBy(key, identityID, now), nil
}

// otherName derives a free name from name for identityID: name with a number
// after it, shortened to fit, or failing that a random guest name. It is
// never name itself. The caller holds s.reservations.mu.
func (s *Service) otherName(ctx context.Context, q queryer, name, identityID string, now time.Time) (string, error) {
	for n := 2; n <= 99; n++ {
		suffix := " " + strconv.Itoa(n)
		candidate := strings.TrimSpace(truncate(name, maxNameLength-len(suffix))) + suffix
		if NameKey(candidate) == NameKey(name) {
			continue
		}
		free, err := s.nameFree(ctx, q, candidate, identityID, now)
		if err != nil {
			return "", err
		}
		if free {
			return candidate, nil
		}
	}
	for {
		candidate := "Guest " + rand.Text()[:12]
		free, err := s.nameFree(ctx, q, candidate, identityID, now)
		if err != nil {
			return "", err
		}
		if free {
			return candidate, nil
		}
	}
}

// truncate is s cut to at most n characters.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// RemoveRoomGuests removes, within tx, each of the identities ids that is a
// room guest without room access and that keeps does not report as keeping:
// the identity with its sessions, profile, preferences and unfinished
// ceremonies. Messages, reactions, attachments and voice grants do not refer
// to identities, so the caller decides through keeps what of theirs stops a
// removal; voice grants are cleaned up apart. Without a room access check
// nobody is removed. It returns the identities removed; pass them to
// ReleaseNames once tx commits.
func (s *Service) RemoveRoomGuests(ctx context.Context, tx *sql.Tx, ids []string, keeps func(ctx context.Context, identityID string) (bool, error)) ([]string, error) {
	if s.roomAccess == nil {
		return nil, nil
	}
	now := s.now()
	var removed []string
	for _, id := range ids {
		remove, err := s.removable(ctx, tx, id, now, keeps)
		if err != nil {
			return nil, err
		}
		if !remove {
			continue
		}
		for _, query := range []string{
			"DELETE FROM sessions WHERE identity_id=?",
			"DELETE FROM account_ceremonies WHERE identity_id=?",
			"DELETE FROM profiles WHERE identity_id=?",
			"DELETE FROM preferences WHERE identity_id=?",
			"DELETE FROM identities WHERE id=?",
		} {
			if _, err := tx.ExecContext(ctx, query, id); err != nil {
				return nil, err
			}
		}
		removed = append(removed, id)
	}
	return removed, nil
}

// removable reports whether RemoveRoomGuests removes the identity id.
func (s *Service) removable(ctx context.Context, tx *sql.Tx, id string, now time.Time, keeps func(context.Context, string) (bool, error)) (bool, error) {
	if guest, err := RoomGuest(ctx, tx, id, now); err != nil || !guest {
		return false, err
	}
	if has, err := s.roomAccess(ctx, tx, id); err != nil || has {
		return false, err
	}
	keep, err := keeps(ctx, id)
	return err == nil && !keep, err
}

// ReleaseNames drops the names that the identities ids, which
// RemoveRoomGuests removed, still hold.
func (s *Service) ReleaseNames(ids []string) {
	if len(ids) == 0 {
		return
	}
	s.reservations.mu.Lock()
	defer s.reservations.mu.Unlock()
	for key, h := range s.reservations.held {
		if slices.Contains(ids, h.visitorID) {
			delete(s.reservations.held, key)
		}
	}
}
