package identity

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

func (s *Service) user(ctx context.Context, q queryer, id string) (accountUser, int64, error) {
	u := accountUser{id: id}
	var generation int64
	var disabled bool
	err := q.QueryRowContext(ctx, "SELECT v.name,a.generation,a.disabled FROM accounts a JOIN identities v ON v.id=a.identity_id WHERE a.identity_id=?", id).Scan(&u.name, &generation, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return u, 0, ErrNoVisitor
	}
	if err != nil {
		return u, 0, err
	}
	if disabled {
		return u, 0, ErrDisabled
	}
	rows, err := q.QueryContext(ctx, "SELECT credential FROM passkeys WHERE identity_id=? ORDER BY created_at,credential_id", id)
	if err != nil {
		return u, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var body string
		var credential webauthn.Credential
		if err := rows.Scan(&body); err != nil {
			return u, 0, err
		}
		if err := json.Unmarshal([]byte(body), &credential); err != nil {
			return u, 0, err
		}
		u.credentials = append(u.credentials, credential)
	}
	return u, generation, rows.Err()
}

func (s *Service) BeginAuthentication(ctx context.Context, browser string) (Ceremony, error) {
	if browser == "" {
		return Ceremony{}, ErrInvalidProof
	}
	w, err := s.verifier()
	if err != nil {
		return Ceremony{}, err
	}
	options, data, err := w.BeginDiscoverableLogin()
	if err != nil {
		return Ceremony{}, err
	}
	c := Ceremony{ID: opaque(), ExpiresAt: s.now().Add(CeremonyTTL), Assertion: options}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		return s.storeCeremony(ctx, tx, c, browser, "authenticate", accountUser{}, "", nil, data)
	})
	return c, err
}

func (s *Service) FinishAuthentication(ctx context.Context, id, browser string, response []byte) (Enrollment, error) {
	var result Enrollment
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		c, err := s.loadCeremony(ctx, tx, id, browser, "authenticate")
		if err != nil {
			return err
		}
		parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
		if err != nil {
			return invalidProof(err)
		}
		w, err := s.verifier()
		if err != nil {
			return err
		}
		verified, credential, err := w.ValidatePasskeyLogin(func(rawID, handle []byte) (webauthn.User, error) {
			u, _, err := s.user(ctx, tx, string(handle))
			return u, err
		}, c.data, parsed)
		if err != nil {
			return invalidProof(err)
		}
		if credential.Authenticator.CloneWarning {
			return ErrInvalidProof
		}
		if err = s.updateCredential(ctx, tx, verified.WebAuthnID(), credential); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM account_ceremonies WHERE id=?", id); err != nil {
			return err
		}
		result.Session, result.Token, err = s.issueSession(ctx, tx, string(verified.WebAuthnID()), Account, credential.ID)
		return err
	})
	if err != nil {
		return Enrollment{}, err
	}
	return result, nil
}

func invalidProof(err error) error { return fmt.Errorf("%w: %w", ErrInvalidProof, err) }

func (s *Service) updateCredential(ctx context.Context, tx *sql.Tx, id []byte, credential *webauthn.Credential) error {
	body, err := json.Marshal(credential)
	if err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, "UPDATE passkeys SET credential=?,last_used_at=? WHERE credential_id=? AND identity_id=?", string(body), s.now().Unix(), credential.ID, string(id))
	return affected(r, err, ErrInvalidProof)
}

func (s *Service) ownerSession(ctx context.Context, tx *sql.Tx, token string, recent bool) (Session, error) {
	var id string
	err := tx.QueryRowContext(ctx, "SELECT id FROM sessions WHERE token_hash=? AND account_id IS NOT NULL", hashToken(token)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNoVisitor
	}
	if err != nil {
		return Session{}, err
	}
	current, err := s.sessionByID(ctx, tx, id)
	if err != nil {
		return Session{}, err
	}
	if recent {
		valid, err := s.recentAuthentication(ctx, tx, current)
		if err != nil {
			return Session{}, err
		}
		if !valid {
			return Session{}, ErrRecentProof
		}
	}
	return current, nil
}

func (s *Service) BeginReauthentication(ctx context.Context, token, browser string) (Ceremony, error) {
	if browser == "" {
		return Ceremony{}, ErrInvalidProof
	}
	var c Ceremony
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, false)
		if err != nil {
			return err
		}
		u, _, err := s.user(ctx, tx, owner.Visitor.ID)
		if err != nil {
			return err
		}
		w, err := s.verifier()
		if err != nil {
			return err
		}
		options, data, err := w.BeginLogin(u)
		if err != nil {
			return err
		}
		c = Ceremony{ID: opaque(), ExpiresAt: s.now().Add(CeremonyTTL), Assertion: options}
		return s.storeCeremony(ctx, tx, c, browser, "reauthenticate", u, owner.ID, nil, data)
	})
	return c, err
}

func (s *Service) FinishReauthentication(ctx context.Context, token, id, browser string, response []byte) (Session, error) {
	var result Session
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, false)
		if err != nil {
			return err
		}
		c, err := s.loadCeremony(ctx, tx, id, browser, "reauthenticate")
		if err != nil {
			return err
		}
		if c.sessionID != owner.ID || c.id != owner.Visitor.ID {
			return ErrInvalidProof
		}
		u, _, err := s.user(ctx, tx, c.id)
		if err != nil {
			return err
		}
		parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
		if err != nil {
			return invalidProof(err)
		}
		w, err := s.verifier()
		if err != nil {
			return err
		}
		credential, err := w.ValidateLogin(u, c.data, parsed)
		if err != nil {
			return invalidProof(err)
		}
		if credential.Authenticator.CloneWarning {
			return ErrInvalidProof
		}
		if err = s.updateCredential(ctx, tx, []byte(c.id), credential); err != nil {
			return err
		}
		if err = s.recordAuthentication(ctx, tx, owner.ID, "reauthentication", sessionAuthentication{method: "passkey", authenticatedAt: s.now().Unix(), credential: credential.ID, recentProof: true}); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM account_ceremonies WHERE id=?", id); err != nil {
			return err
		}
		result = owner
		return nil
	})
	return result, err
}

type Passkey struct {
	ID        string
	Label     string
	CreatedAt time.Time
	// Provider names the passkey manager or security key, when its AAGUID is known.
	Provider   string
	LastUsedAt *time.Time
}

const passkeyColumns = "credential_id,label,created_at,credential,last_used_at"

func scanPasskey(row interface{ Scan(...any) error }) (Passkey, error) {
	var p Passkey
	var raw []byte
	var created int64
	var body string
	var used sql.NullInt64
	if err := row.Scan(&raw, &p.Label, &created, &body, &used); err != nil {
		return p, err
	}
	p.ID = base64.RawURLEncoding.EncodeToString(raw)
	p.CreatedAt = unixTime(created)
	if used.Valid {
		p.LastUsedAt = ptr(unixTime(used.Int64))
	}
	var credential webauthn.Credential
	if err := json.Unmarshal([]byte(body), &credential); err != nil {
		return p, err
	}
	p.Provider = passkeyProvider(credential.Authenticator.AAGUID)
	return p, nil
}

func (s *Service) Passkeys(ctx context.Context, token string) ([]Passkey, error) {
	var result []Passkey
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, false)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+passkeyColumns+" FROM passkeys WHERE identity_id=? ORDER BY created_at,credential_id", owner.Visitor.ID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		result = []Passkey{}
		for rows.Next() {
			p, err := scanPasskey(rows)
			if err != nil {
				return err
			}
			result = append(result, p)
		}
		return rows.Err()
	})
	return result, err
}

// RenamePasskey relabels one of the owner's passkeys under the label rules of
// enrollment. Another account's credential is ErrInvalidProof.
func (s *Service) RenamePasskey(ctx context.Context, token, credentialID, label string) (Passkey, error) {
	var result Passkey
	raw, err := base64.RawURLEncoding.DecodeString(credentialID)
	if err != nil {
		return Passkey{}, ErrInvalidProof
	}
	label, err = passkeyLabel(label)
	if err != nil {
		return Passkey{}, err
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, false)
		if err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, "UPDATE passkeys SET label=? WHERE identity_id=? AND credential_id=?", label, owner.Visitor.ID, raw)
		if err = affected(r, err, ErrInvalidProof); err != nil {
			return err
		}
		result, err = scanPasskey(tx.QueryRowContext(ctx, "SELECT "+passkeyColumns+" FROM passkeys WHERE credential_id=?", raw))
		return err
	})
	if err != nil {
		return Passkey{}, err
	}
	return result, nil
}

func (s *Service) BeginAddPasskey(ctx context.Context, token, browser string) (Ceremony, error) {
	if browser == "" {
		return Ceremony{}, ErrInvalidProof
	}
	var c Ceremony
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, true)
		if err != nil {
			return err
		}
		u, _, err := s.user(ctx, tx, owner.Visitor.ID)
		if err != nil {
			return err
		}
		w, err := s.verifier()
		if err != nil {
			return err
		}
		exclude := make([]protocol.CredentialDescriptor, len(u.credentials))
		for i, credential := range u.credentials {
			exclude[i] = credential.Descriptor()
		}
		options, data, err := w.BeginRegistration(u, webauthn.WithExclusions(exclude), webauthn.WithExtensions(webauthn.WithExtensionCredProps()))
		if err != nil {
			return err
		}
		c = Ceremony{ID: opaque(), ExpiresAt: s.now().Add(CeremonyTTL), Creation: options}
		return s.storeCeremony(ctx, tx, c, browser, "add", u, owner.ID, nil, data)
	})
	return c, err
}

func (s *Service) FinishAddPasskey(ctx context.Context, token, id, browser string, response []byte, label string) (Passkey, error) {
	var result Passkey
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, true)
		if err != nil {
			return err
		}
		c, err := s.loadCeremony(ctx, tx, id, browser, "add")
		if err != nil {
			return err
		}
		if c.sessionID != owner.ID || c.id != owner.Visitor.ID {
			return ErrInvalidProof
		}
		u, _, err := s.user(ctx, tx, c.id)
		if err != nil {
			return err
		}
		credential, err := s.verifyCreation(u, c.data, response)
		if err != nil {
			return err
		}
		if err = s.availableCredential(ctx, tx, credential.ID); err != nil {
			return err
		}
		if err = s.insertCredential(ctx, tx, c.id, label, credential, false); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM account_ceremonies WHERE id=?", id); err != nil {
			return err
		}
		result, err = scanPasskey(tx.QueryRowContext(ctx, "SELECT "+passkeyColumns+" FROM passkeys WHERE credential_id=?", credential.ID))
		return err
	})
	return result, err
}

func (s *Service) RemovePasskeyWithEffects(ctx context.Context, token, credentialID string) (Effects, error) {
	var effects Effects
	raw, err := base64.RawURLEncoding.DecodeString(credentialID)
	if err != nil {
		return Effects{}, ErrInvalidProof
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, true)
		if err != nil {
			return err
		}
		var exists bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM passkeys WHERE identity_id=? AND credential_id=?)", owner.Visitor.ID, raw).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrInvalidProof
		}
		var count int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM passkeys WHERE identity_id=?", owner.Visitor.ID).Scan(&count); err != nil {
			return err
		}
		if count <= 1 {
			return ErrLastPasskey
		}
		rows, err := tx.QueryContext(ctx, `SELECT t.id,t.generation,t.expires_at FROM sessions t
 JOIN session_authentications e ON e.session_id=t.id AND e.purpose='sign_in'
 WHERE t.identity_id=? AND (e.passkey_credential_id=? OR e.origin_passkey_credential_id=?)`, owner.Visitor.ID, raw, raw)
		if err != nil {
			return err
		}
		var revoked []Session
		for rows.Next() {
			session := Session{Visitor: owner.Visitor, Kind: Account}
			var expires int64
			if err := rows.Scan(&session.ID, &session.Generation, &expires); err != nil {
				_ = rows.Close()
				return err
			}
			session.ExpiresAt = unixTime(expires)
			revoked = append(revoked, session)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		originRequests, err := signInRequests(ctx, tx, "state IN ('pending','approved') AND origin_passkey_credential_id=?", raw)
		if err != nil {
			return err
		}
		for _, r := range originRequests {
			if err = s.cancelRequest(ctx, tx, &effects, r.ID, true); err != nil {
				return err
			}
		}
		for _, session := range revoked {
			if err = s.revokeSession(ctx, tx, session, &effects); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM passkeys WHERE identity_id=? AND credential_id=?", owner.Visitor.ID, raw)
		return err
	})
	if err != nil {
		return Effects{}, err
	}
	return effects, nil
}

func (s *Service) RegenerateRecoveryCodes(ctx context.Context, token string) ([]string, error) {
	var codes []string
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, true)
		if err != nil {
			return err
		}
		codes, err = s.replaceCodes(ctx, tx, owner.Visitor.ID, owner.Generation)
		return err
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

func (s *Service) Logout(ctx context.Context, token string) (Effects, error) {
	var effects Effects
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, "SELECT id FROM sessions WHERE token_hash=?", hashToken(token)).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoVisitor
		}
		if err != nil {
			return err
		}
		current, err := s.sessionByID(ctx, tx, id)
		if err != nil {
			return err
		}
		return s.revokeSession(ctx, tx, current, &effects)
	})
	if err != nil {
		return Effects{}, err
	}
	return effects, nil
}
