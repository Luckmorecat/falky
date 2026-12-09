package identity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/oklog/ulid/v2"
)

// Visitor is the stable identity shared by guests and accounts.
type Visitor struct {
	// ID is a ULID; it never changes.
	ID     string
	Name   string
	Colour Colour
}

// ErrWrongSecret reports a secret that is not the current access link's.
var ErrWrongSecret = errors.New("wrong access link secret")

// ErrNoVisitor reports a token, or a visitor ID, that gives no access: unknown,
// or issued under a link that has since been replaced.
var ErrNoVisitor = errors.New("no such visitor")

// Enter admits a new visitor named name when secret is the current access
// link's, and reserves the name for them. It returns the visitor and the
// token their cookie holds; only the token's hash is stored.
//
// It fails with ErrWrongSecret, an ErrInvalidName, or ErrNameTaken. The secret
// is checked first, so a caller without it learns nothing about names.
func (s *Service) Enter(ctx context.Context, secret, name string) (Visitor, string, error) {
	v, token, _, err := s.EnterWithEffects(ctx, secret, name)
	return v, token, err
}

// EnterWithEffects is Enter, also reporting the room guests who held the name
// and received another one.
func (s *Service) EnterWithEffects(ctx context.Context, secret, name string) (Visitor, string, Effects, error) {
	name, nameErr := CleanName(name)
	key := NameKey(name)
	v := Visitor{ID: ulid.Make().String(), Name: name}
	var token string
	var effects Effects

	s.reservations.mu.Lock()
	defer s.reservations.mu.Unlock()
	now := s.now()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if err := checkAccessSecret(ctx, tx, secret); err != nil {
			return err
		}
		if nameErr != nil {
			return nameErr
		}
		if err := s.reservedName(ctx, tx, key, v.ID); err != nil {
			return err
		}
		if err := s.takeFromRoomGuest(ctx, tx, key, v.ID, now, false, &effects); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO identities (id, name, created_at)
			VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`, v.ID, v.Name); err != nil {
			return err
		}
		var err error
		v.Colour, err = s.allocateColour(ctx, tx, v.ID)
		if err != nil {
			return err
		}
		_, token, err = s.issueSession(ctx, tx, v.ID, Guest, nil)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrWrongSecret) || errors.Is(err, ErrInvalidName) || errors.Is(err, ErrNameTaken) {
			return Visitor{}, "", Effects{}, err
		}
		return Visitor{}, "", Effects{}, fmt.Errorf("enter: %w", err)
	}
	s.applyNameEffects(effects)
	s.reservations.reserve(key, v.ID, now)
	return v, token, effects, nil
}

// takeFromRoomGuest checks that key is free for identityID, which has server
// access: a room guest holding it receives another name, and anyone else
// holding it keeps it, failing with ErrNameTaken. With connectedOnly, only a
// connected holder counts. The caller holds s.reservations.mu.
func (s *Service) takeFromRoomGuest(ctx context.Context, tx *sql.Tx, key, identityID string, now time.Time, connectedOnly bool, effects *Effects) error {
	holder, held := s.reservations.holder(key, identityID, now, connectedOnly)
	if !held {
		return nil
	}
	yields, err := s.yields(ctx, tx, holder, now)
	if err != nil {
		return err
	}
	if !yields {
		return ErrNameTaken
	}
	return s.displace(ctx, tx, holder, now, effects)
}

// Resolve returns the current identity for a valid guest or account cookie.
func (s *Service) Resolve(ctx context.Context, token string) (Visitor, error) {
	session, err := s.ResolveSession(ctx, token)
	return session.Visitor, err
}

// Visitor looks up an identity with current access. Admission for a specific
// live or voice connection must use ValidateSession instead.
func (s *Service) Visitor(ctx context.Context, visitorID string) (Visitor, error) {
	var sessionID string
	err := s.db.Read().QueryRowContext(ctx, "SELECT t.id "+currentSessions+" AND t.identity_id=? LIMIT 1", s.now().Unix(), visitorID).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return Visitor{}, ErrNoVisitor
	}
	if err != nil {
		return Visitor{}, fmt.Errorf("look up identity: %w", err)
	}
	session, err := s.sessionByID(ctx, s.db.Read(), sessionID)
	return session.Visitor, err
}

// Rename changes the name of the visitor visitorID to name, and moves the
// name the visitor holds, if any, to it. It fails with an ErrInvalidName,
// ErrNameTaken, or ErrNoVisitor for an unknown visitor. The visitor's own
// name is free to them unless another visitor holds it.
func (s *Service) Rename(ctx context.Context, visitorID, name string) (Visitor, error) {
	v, _, err := s.RenameWithEffects(ctx, visitorID, name)
	return v, err
}

// RenameWithEffects includes guests displaced by an account's durable claim.
func (s *Service) RenameWithEffects(ctx context.Context, visitorID, name string) (Visitor, Effects, error) {
	name, err := CleanName(name)
	if err != nil {
		return Visitor{}, Effects{}, err
	}
	key := NameKey(name)

	s.reservations.mu.Lock()
	defer s.reservations.mu.Unlock()
	now := s.now()
	var effects Effects
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		if err := s.reservedName(ctx, tx, key, visitorID); err != nil {
			return err
		}
		var isAccount bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM accounts WHERE identity_id=?)", visitorID).Scan(&isAccount); err != nil {
			return err
		}
		if isAccount {
			if err := s.claimName(ctx, tx, visitorID, name, &effects); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE accounts SET name_key=? WHERE identity_id=?", key, visitorID)
			return err
		}
		roomGuest, err := s.yields(ctx, tx, visitorID, now)
		if err != nil {
			return err
		}
		if roomGuest {
			if s.reservations.takenBy(key, visitorID, now) {
				return ErrNameTaken
			}
		} else if err := s.takeFromRoomGuest(ctx, tx, key, visitorID, now, false, &effects); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "UPDATE identities SET name = ? WHERE id = ?", name, visitorID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return ErrNoVisitor
		}
		return err
	})
	if errors.Is(err, ErrNoVisitor) {
		return Visitor{}, Effects{}, err
	}
	if err != nil {
		return Visitor{}, Effects{}, fmt.Errorf("rename visitor: %w", err)
	}
	s.applyNameEffects(effects)
	s.reservations.move(key, visitorID)
	var colour Colour
	err = s.db.Read().QueryRowContext(ctx, "SELECT palette, revision FROM profiles WHERE identity_id = ?", visitorID).Scan(&colour.Palette, &colour.Revision)
	if err != nil {
		return Visitor{}, Effects{}, fmt.Errorf("renamed visitor colour: %w", err)
	}
	colour.VisitorID = visitorID
	return Visitor{ID: visitorID, Name: name, Colour: colour}, effects, nil
}

// Connect counts a live-update connection of the visitor visitorID, who is
// connected while they have one: a connected visitor holds their name, and a
// connection that opens takes over the reservation from entering. The caller
// calls disconnect once the connection has ended, saying whether it opened:
// one whose upgrade failed leaves the visitor's own reservation as it was.
//
// It fails with ErrNameTaken when another connected visitor holds the
// visitor's name, or ErrNoVisitor for an unknown visitor. Another visitor's
// reservation from entering does not keep the visitor out: connecting ends
// it, and that visitor is then the one whose name is taken. Checking the name
// and holding it are one step, so two visitors with the same name cannot both
// connect.
func (s *Service) Connect(ctx context.Context, visitorID string) (disconnect func(opened bool), err error) {
	disconnect, _, err = s.ConnectWithEffects(ctx, visitorID)
	return disconnect, err
}

// ConnectWithEffects is Connect, where room guests yield names. A room guest
// whose name another identity holds, connected or by a reservation from
// entering, or an account reserves, is not refused: it receives another name
// and is listed among the displaced, itself included, so that its clients
// learn the name. An identity with server access whose name a connected room
// guest holds connects, and the room guest receives another name.
func (s *Service) ConnectWithEffects(ctx context.Context, identityID string) (disconnect func(opened bool), effects Effects, err error) {
	s.reservations.mu.Lock()
	defer s.reservations.mu.Unlock()
	now := s.now()
	// Rename writes names while holding the lock, so this one is current.
	var name string
	err = s.db.Read().QueryRowContext(ctx, "SELECT name FROM identities WHERE id = ?", identityID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, Effects{}, ErrNoVisitor
	}
	if err != nil {
		return nil, Effects{}, fmt.Errorf("connect visitor: %w", err)
	}
	roomGuest, err := s.yields(ctx, s.db.Read(), identityID, now)
	if err != nil {
		return nil, Effects{}, fmt.Errorf("connect visitor: %w", err)
	}
	key := NameKey(name)
	if roomGuest {
		free, err := s.nameFree(ctx, s.db.Read(), name, identityID, now)
		if err != nil {
			return nil, Effects{}, fmt.Errorf("connect visitor: %w", err)
		}
		if !free {
			err = s.db.Write(ctx, func(tx *sql.Tx) error {
				v, err := s.visitorRecord(ctx, tx, identityID)
				if err != nil {
					return err
				}
				return s.displaceSelf(ctx, tx, v, now, &effects)
			})
			if err != nil {
				return nil, Effects{}, fmt.Errorf("connect visitor: %w", err)
			}
			key = NameKey(effects.Displaced[len(effects.Displaced)-1].Name)
		}
	} else {
		if err := s.reservedName(ctx, s.db.Read(), key, identityID); err != nil {
			return nil, Effects{}, err
		}
		if _, held := s.reservations.holder(key, identityID, now, true); held {
			err = s.db.Write(ctx, func(tx *sql.Tx) error {
				return s.takeFromRoomGuest(ctx, tx, key, identityID, now, true, &effects)
			})
			if errors.Is(err, ErrNameTaken) {
				return nil, Effects{}, err
			}
			if err != nil {
				return nil, Effects{}, fmt.Errorf("connect visitor: %w", err)
			}
		}
	}
	s.applyNameEffects(effects)
	s.reservations.connect(key, identityID)
	return func(opened bool) {
		s.reservations.mu.Lock()
		defer s.reservations.mu.Unlock()
		s.reservations.disconnect(identityID, opened, s.now())
	}, effects, nil
}

// NameTaken reports whether another connected visitor holds v's name, as
// happens to a visitor who returns after another took their name while they
// were away. A reservation from entering does not count. Connect refuses such
// a visitor until they rename, unless it is a room guest, which receives
// another name instead.
func (s *Service) NameTaken(v Visitor) bool {
	s.reservations.mu.Lock()
	defer s.reservations.mu.Unlock()
	return s.reservations.takenByConnected(NameKey(v.Name), v.ID)
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
