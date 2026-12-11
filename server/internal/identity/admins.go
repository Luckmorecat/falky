package identity

import (
	"context"
	"database/sql"
	"errors"
)

var (
	// ErrAdminRequired refuses a guest or an account without the admin flag.
	ErrAdminRequired = errors.New("an admin account is required")
	// ErrAccountIsAdmin refuses disabling an admin account from the app.
	ErrAccountIsAdmin = errors.New("account is an admin")
)

// Admin reports whether session belongs to an enabled account that holds the
// admin flag now. A guest session is never an admin.
func (s *Service) Admin(ctx context.Context, session Session) (bool, error) {
	if session.Kind != Account {
		return false, nil
	}
	return s.admin(ctx, s.db.Read(), session.Visitor.ID)
}

func (s *Service) admin(ctx context.Context, q queryer, accountID string) (bool, error) {
	var admin bool
	err := q.QueryRowContext(ctx, "SELECT admin FROM accounts WHERE identity_id=? AND disabled=0", accountID).Scan(&admin)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return admin, err
}

// AdminSession resolves token to a current account session that may use the
// admin API: the account holds the admin flag, read on every call, and the
// session has a recent passkey proof under the same rule as passkey
// management. The flag is checked first, so a caller who is not an admin
// fails with ErrAdminRequired and is never asked for a proof.
func (s *Service) AdminSession(ctx context.Context, token string) (Session, error) {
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
	if session.Kind != Account {
		return Session{}, ErrAdminRequired
	}
	admin, err := s.admin(ctx, tx, session.Visitor.ID)
	if err != nil {
		return Session{}, err
	}
	if !admin {
		return Session{}, ErrAdminRequired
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

// SetAdmin grants or revokes the admin flag of the account accountID. It
// fails with ErrNoVisitor for an unknown account, and refuses granting the
// flag to a disabled account with ErrDisabled, since disabling is permanent
// and the flag could never take effect.
func (s *Service) SetAdmin(ctx context.Context, accountID string, admin bool) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		var disabled bool
		err := tx.QueryRowContext(ctx, "SELECT disabled FROM accounts WHERE identity_id=?", accountID).Scan(&disabled)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoVisitor
		}
		if err != nil {
			return err
		}
		if admin && disabled {
			return ErrDisabled
		}
		_, err = tx.ExecContext(ctx, "UPDATE accounts SET admin=? WHERE identity_id=?", admin, accountID)
		return err
	})
}
