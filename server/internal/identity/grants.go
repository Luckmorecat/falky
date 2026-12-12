package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Permission is something an account may do beyond its own rooms. Handlers
// and services ask whether an account has a permission, never which grants
// it holds: grants are this file's business.
type Permission string

const (
	// ManageServer is the admin API: ordinary rooms, the access link,
	// invitations, accounts and their private room marks.
	ManageServer Permission = "manage_server"
	// OverseePrivateRooms is the overseer API: every private room's
	// metadata and management, never its content without room access.
	OverseePrivateRooms Permission = "oversee_private_rooms"
	// CreatePrivateRooms lets an account create private rooms.
	CreatePrivateRooms Permission = "create_private_rooms"
)

// grant is the name of a role an account holds, as stored in
// account_grants. Only the operator grants or revokes admin and overseer;
// admins also set private_rooms from the app.
type grant string

const (
	grantAdmin        grant = "admin"
	grantOverseer     grant = "overseer"
	grantPrivateRooms grant = "private_rooms"
)

// roles are the permissions each grant gives. A stored name missing here
// gives nothing. An overseer can do everything an admin can.
var roles = map[grant][]Permission{
	grantAdmin:        {ManageServer},
	grantOverseer:     {ManageServer, OverseePrivateRooms},
	grantPrivateRooms: {CreatePrivateRooms},
}

// grantsGiving lists the grants whose role gives p, in a stable order.
func grantsGiving(p Permission) []any {
	var names []string
	for g, permissions := range roles {
		if slices.Contains(permissions, p) {
			names = append(names, string(g))
		}
	}
	slices.Sort(names)
	out := make([]any, len(names))
	for i, name := range names {
		out[i] = name
	}
	return out
}

func permissionsOf(names []string) []Permission {
	var out []Permission
	for _, name := range names {
		for _, p := range roles[grant(name)] {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

var (
	// ErrAdminRequired refuses a guest or an account without ManageServer.
	ErrAdminRequired = errors.New("an admin account is required")
	// ErrOverseerRequired refuses an admin without OverseePrivateRooms.
	ErrOverseerRequired = errors.New("an overseer account is required")
	// ErrAccountIsAdmin refuses disabling an admin or overseer account from
	// the app.
	ErrAccountIsAdmin = errors.New("account is an admin")
)

// refusals are the errors a session guard answers for a missing permission.
var refusals = map[Permission]error{ManageServer: ErrAdminRequired, OverseePrivateRooms: ErrOverseerRequired}

// Permitted reports whether the identity identityID is an enabled account
// holding a grant that gives p now, read through q. Guests, room guests and
// disabled accounts have no permissions.
func Permitted(ctx context.Context, q Querier, identityID string, p Permission) (bool, error) {
	names := grantsGiving(p)
	if len(names) == 0 {
		return false, nil
	}
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM account_grants g JOIN accounts a ON a.identity_id=g.identity_id
		WHERE g.identity_id=? AND a.disabled=0 AND g.name IN (?`+strings.Repeat(",?", len(names)-1)+`))`,
		append([]any{identityID}, names...)...).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check permission %s: %w", p, err)
	}
	return ok, nil
}

// Can reports whether session's account has the permission p now. A guest
// session has none.
func (s *Service) Can(ctx context.Context, session Session, p Permission) (bool, error) {
	if session.Kind != Account {
		return false, nil
	}
	return Permitted(ctx, s.db.Read(), session.Visitor.ID, p)
}

// heldGrants lists the grant names stored for accountID, known or not, in
// name order. With enabledOnly, a disabled account holds none.
func heldGrants(ctx context.Context, q queryer, accountID string, enabledOnly bool) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT g.name FROM account_grants g JOIN accounts a ON a.identity_id=g.identity_id
		WHERE g.identity_id=? AND (a.disabled=0 OR NOT ?) ORDER BY g.name`, accountID, enabledOnly)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// everyGrant lists the grant names stored for every account that holds one,
// in name order.
func everyGrant(ctx context.Context, q queryer) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT identity_id,name FROM account_grants ORDER BY identity_id,name")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	grants := map[string][]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		grants[id] = append(grants[id], name)
	}
	return grants, rows.Err()
}

// AdminSession resolves token to a current account session that may use the
// admin API: the account has ManageServer, read on every call, and the
// session has a recent passkey proof under the same rule as passkey
// management. The permission is checked first, so a caller who is not an
// admin fails with ErrAdminRequired and is never asked for a proof.
func (s *Service) AdminSession(ctx context.Context, token string) (Session, error) {
	return s.permittedSession(ctx, token, ManageServer)
}

// OverseerSession is AdminSession for the overseer API: the account also
// has OverseePrivateRooms. The checks run admin, then overseer, then proof,
// so an admin that is not an overseer fails with ErrOverseerRequired and only
// an overseer is ever asked for a proof.
func (s *Service) OverseerSession(ctx context.Context, token string) (Session, error) {
	return s.permittedSession(ctx, token, ManageServer, OverseePrivateRooms)
}

// permittedSession resolves token to a current account session whose
// account has every permission in need, checked in order, and then a recent
// passkey proof. A missing permission fails with its refusal, or with a
// plain error for a permission that has none, so a guard never passes by
// default.
func (s *Service) permittedSession(ctx context.Context, token string, need ...Permission) (Session, error) {
	if len(need) == 0 {
		return Session{}, errors.New("a session guard needs a permission")
	}
	if token == "" {
		return Session{}, ErrNoVisitor
	}
	tx, err := s.db.Read().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var id string
	err = tx.QueryRowContext(ctx, "SELECT id FROM sessions WHERE token_hash=?", hashToken(token)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNoVisitor
	}
	if err != nil {
		return Session{}, err
	}
	session, err := s.sessionByID(ctx, tx, id)
	if err != nil {
		return Session{}, err
	}
	var held []Permission
	if session.Kind == Account {
		names, err := heldGrants(ctx, tx, session.Visitor.ID, true)
		if err != nil {
			return Session{}, err
		}
		held = permissionsOf(names)
	}
	for _, p := range need {
		if !slices.Contains(held, p) {
			if refusal, ok := refusals[p]; ok {
				return Session{}, refusal
			}
			return Session{}, fmt.Errorf("account lacks permission %s", p)
		}
	}
	recent, err := s.recentAuthentication(ctx, tx, session)
	if err != nil {
		return Session{}, err
	}
	if !recent {
		return Session{}, ErrRecentProof
	}
	return session, nil
}

// SetAdmin grants or revokes admin to the account accountID. It fails with
// ErrNoVisitor for an unknown account, and refuses granting to a disabled
// account with ErrDisabled, since disabling is permanent and the grant could
// never take effect. It reports whether the account's grants changed.
func (s *Service) SetAdmin(ctx context.Context, accountID string, held bool) (bool, error) {
	return s.setGrant(ctx, accountID, grantAdmin, held, true)
}

// SetOverseer grants or revokes overseer as SetAdmin grants admin.
func (s *Service) SetOverseer(ctx context.Context, accountID string, held bool) (bool, error) {
	return s.setGrant(ctx, accountID, grantOverseer, held, true)
}

// SetPrivateRooms marks the account accountID as allowed to create private
// rooms, or clears the mark. It takes effect on the account's next request.
// It fails with ErrNoVisitor for an unknown account. Unlike SetAdmin it marks
// a disabled account too, where the mark has no effect. It reports whether
// the mark changed.
func (s *Service) SetPrivateRooms(ctx context.Context, accountID string, allowed bool) (bool, error) {
	changed, err := s.setGrant(ctx, accountID, grantPrivateRooms, allowed, false)
	if err != nil && !errors.Is(err, ErrNoVisitor) {
		return false, fmt.Errorf("mark account for private rooms: %w", err)
	}
	return changed, err
}

// setGrant gives or takes g and reports whether the account's grants
// changed. Giving it again keeps when it was first given.
func (s *Service) setGrant(ctx context.Context, accountID string, g grant, held, refuseDisabled bool) (bool, error) {
	var changed bool
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var disabled bool
		err := tx.QueryRowContext(ctx, "SELECT disabled FROM accounts WHERE identity_id=?", accountID).Scan(&disabled)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoVisitor
		}
		if err != nil {
			return err
		}
		var res sql.Result
		if held {
			if refuseDisabled && disabled {
				return ErrDisabled
			}
			res, err = tx.ExecContext(ctx, "INSERT INTO account_grants(identity_id,name,granted_at) VALUES(?,?,?) ON CONFLICT DO NOTHING", accountID, string(g), s.now().Unix())
		} else {
			res, err = tx.ExecContext(ctx, "DELETE FROM account_grants WHERE identity_id=? AND name=?", accountID, string(g))
		}
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		changed = n > 0
		return err
	})
	return changed, err
}

// mayManageServer reports whether the account accountID holds a grant that
// gives ManageServer, whether or not it is disabled.
func mayManageServer(ctx context.Context, q queryer, accountID string) (bool, error) {
	names, err := heldGrants(ctx, q, accountID, false)
	return slices.Contains(permissionsOf(names), ManageServer), err
}

// describeGrants fills a's grant fields from the names it holds.
func (a *AccountInfo) describeGrants(names []string) {
	held := permissionsOf(names)
	a.Grants = append([]string{}, names...)
	a.Admin = slices.Contains(held, ManageServer)
	a.Overseer = slices.Contains(held, OverseePrivateRooms)
	a.PrivateRooms = slices.Contains(held, CreatePrivateRooms)
}
