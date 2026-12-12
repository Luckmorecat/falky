package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Profile is how an identity shows in a list of identities, such as a
// private room's room access list: its name now and its kind.
type Profile struct {
	ID   string
	Name string
	Kind ProfileKind
}

// ProfileKind is what kind of identity a Profile is.
type ProfileKind string

const (
	// ProfileAccount is a passkey account.
	ProfileAccount ProfileKind = "account"
	// ProfileGuest is a guest with server access.
	ProfileGuest ProfileKind = "guest"
	// ProfileRoomGuest is a room guest: not an account, and without server
	// access.
	ProfileRoomGuest ProfileKind = "room_guest"
)

// Profiles returns, read through q, the profiles at now of those of the
// identities ids that exist, by ID. An identity removed meanwhile, as a wipe
// removes room guests, is left out.
func Profiles(ctx context.Context, q Querier, ids []string, now time.Time) (map[string]Profile, error) {
	profiles := make(map[string]Profile, len(ids))
	for _, id := range ids {
		if _, ok := profiles[id]; ok {
			continue
		}
		p := Profile{ID: id, Kind: ProfileAccount}
		var account bool
		err := q.QueryRowContext(ctx, "SELECT name, EXISTS(SELECT 1 FROM accounts WHERE identity_id=?1) FROM identities WHERE id=?1", id).Scan(&p.Name, &account)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read profile: %w", err)
		}
		if !account {
			server, err := ServerAccess(ctx, q, id, now)
			if err != nil {
				return nil, err
			}
			p.Kind = ProfileGuest
			if !server {
				p.Kind = ProfileRoomGuest
			}
		}
		profiles[id] = p
	}
	return profiles, nil
}
