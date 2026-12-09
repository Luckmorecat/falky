// Package identity owns persistent identities, guest access and passkey accounts.
package identity

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"sync"
	"time"

	"github.com/kisshot/falky/server/internal/platform"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations returns the schema migrations of the tables identity owns.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err) // the directory is embedded above
	}
	return sub
}

// Service manages guest access and durable passkey accounts. Guest connected
// name holds live in memory, so the server uses one Service for every request.
type Service struct {
	db           *platform.DB
	origin       string
	now          func() time.Time
	reservations *reservations
	colourMu     sync.Mutex
	connected    map[string]bool
	chooseColour func(int) int
	signInCode   func() (string, error)
	roomAccess   RoomAccessCheck
}

// Option changes how New sets up the Service.
type Option func(*Service)

// WithClock makes the Service read the time from now instead of the system
// clock.
func WithClock(now func() time.Time) Option {
	return func(s *Service) { s.now = now }
}

// New returns the service over db. publicOrigin is where visitors reach the
// server, for example https://falky.example; links are built on it. After applying
// migrations, call InitializeColours and check its error before serving requests.
func New(db *platform.DB, publicOrigin string, opts ...Option) *Service {
	s := &Service{db: db, origin: publicOrigin, now: time.Now, reservations: newReservations(), connected: make(map[string]bool), chooseColour: func(n int) int {
		value, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
		if err != nil {
			panic("colour randomness: " + err.Error())
		}
		return int(value.Int64())
	}}
	s.signInCode = randomSignInCode
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// EnsureLink creates the access link, with a new random secret and the first
// generation, when there is none yet. It reports whether it created one; an
// existing link is kept as it is.
func (s *Service) EnsureLink(ctx context.Context) (created bool, err error) {
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		// rand.Text is 128 random bits in base32, which is URL-safe.
		res, err := tx.ExecContext(ctx, `INSERT INTO access (id, link_secret, generation, rotated_at)
			VALUES (1, ?, 1, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
			ON CONFLICT (id) DO NOTHING`, rand.Text())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		created = n == 1
		return err
	})
	if err != nil {
		return false, fmt.Errorf("ensure access link: %w", err)
	}
	return created, nil
}

// ErrNoLink reports that the access link has not been created yet.
var ErrNoLink = errors.New("no access link")

// Link returns the current access link: the public origin with the secret in
// the URL fragment, which browsers never send to a server.
func (s *Service) Link(ctx context.Context) (string, error) {
	var secret string
	err := s.db.Read().QueryRowContext(ctx, "SELECT link_secret FROM access WHERE id = 1").Scan(&secret)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoLink
	}
	if err != nil {
		return "", fmt.Errorf("read access link: %w", err)
	}
	return s.linkTo(secret), nil
}

// linkTo is the access link that carries secret.
func (s *Service) linkTo(secret string) string {
	return s.origin + "/#k=" + secret
}

// Rotate preserves the legacy guest-link entry point. Realtime callers should
// use RotateWithEffects to enforce selective guest disconnection after commit.
func (s *Service) Rotate(ctx context.Context) (string, error) {
	link, _, err := s.RotateWithEffects(ctx)
	return link, err
}

// RotateWithEffects replaces the access link. Guests lose server access; those
// with room access carry on as room guests, listed in the effects with every
// other room guest session, and the rest lose their sessions.
func (s *Service) RotateWithEffects(ctx context.Context) (string, Effects, error) {
	secret := rand.Text()
	var effects Effects
	keep := map[string]bool{}
	s.reservations.mu.Lock()
	defer s.reservations.mu.Unlock()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		accounts, err := identities(ctx, tx, "SELECT identity_id FROM accounts")
		if err != nil {
			return err
		}
		for _, id := range accounts {
			keep[id] = true
		}
		if err := s.keepRoomGuests(ctx, tx, &effects); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT id, identity_id FROM sessions WHERE account_id IS NULL AND access_generation IS NULL")
		if err != nil {
			return err
		}
		for rows.Next() {
			var sessionID, identityID string
			if err := rows.Scan(&sessionID, &identityID); err != nil {
				_ = rows.Close()
				return err
			}
			effects.RoomGuestSessions = append(effects.RoomGuestSessions, sessionID)
			keep[identityID] = true
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE access
			SET link_secret = ?, generation = generation + 1, rotated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
			WHERE id = 1`, secret)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return ErrNoLink
		}
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT generation FROM access WHERE id=1").Scan(&effects.GuestGeneration)
	})
	if errors.Is(err, ErrNoLink) {
		return "", Effects{}, err
	}
	if err != nil {
		return "", Effects{}, fmt.Errorf("rotate access link: %w", err)
	}
	for key, hold := range s.reservations.held {
		if !keep[hold.visitorID] {
			delete(s.reservations.held, key)
		}
	}
	return s.linkTo(secret), effects, nil
}

// keepRoomGuests turns the current sessions of guests with room access into
// room guest sessions, before the access link they were bound to is replaced,
// and lists those guests for refresh. Without a room access check no guest
// keeps a session.
func (s *Service) keepRoomGuests(ctx context.Context, tx *sql.Tx, effects *Effects) error {
	if s.roomAccess == nil {
		return nil
	}
	guests, err := identities(ctx, tx, `SELECT DISTINCT t.identity_id FROM sessions t JOIN access g ON g.id=1
		WHERE t.account_id IS NULL AND t.access_generation=g.generation AND t.expires_at>?
		AND NOT EXISTS(SELECT 1 FROM accounts a WHERE a.identity_id=t.identity_id)
		ORDER BY t.identity_id`, s.now().Unix())
	if err != nil {
		return err
	}
	for _, id := range guests {
		has, err := s.roomAccess(ctx, tx, id)
		if err != nil {
			return err
		}
		if !has {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET access_generation=NULL
			WHERE identity_id=? AND account_id IS NULL AND access_generation=(SELECT generation FROM access WHERE id=1)`, id); err != nil {
			return err
		}
		effects.Refresh = append(effects.Refresh, id)
	}
	return nil
}

// identities reads the identity IDs query selects.
func identities(ctx context.Context, q queryer, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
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
