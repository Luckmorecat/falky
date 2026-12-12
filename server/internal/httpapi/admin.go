package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/rooms"
)

// The admin API offers admin accounts a subset of the operator commands.
// Each change logs one line naming the acting account; the lines never carry
// an access link or an invitation link, which are bearer secrets.

// admin answers the request itself, and reports false, unless it comes from
// an account with ManageServer whose session has a recent passkey proof.
func (s *server) admin(ctx context.Context) (identity.Session, bool) {
	return s.permitted(ctx, s.identity.AdminSession)
}

// overseer is admin for the overseer API: the account also needs
// OverseePrivateRooms. An admin that is not an overseer is refused with
// overseer_required before any proof is asked for.
func (s *server) overseer(ctx context.Context) (identity.Session, bool) {
	return s.permitted(ctx, s.identity.OverseerSession)
}

func (s *server) permitted(ctx context.Context, check func(context.Context, string) (identity.Session, error)) (identity.Session, bool) {
	session, err := check(ctx, accountToken(ctx))
	if err == nil {
		return session, true
	}
	_, w := accountHTTP(ctx)
	switch {
	case errors.Is(err, identity.ErrAdminRequired):
		writeError(w, 403, "admin_required", "only an admin account can manage the server")
	case errors.Is(err, identity.ErrOverseerRequired):
		writeError(w, 403, "overseer_required", "only an overseer account can oversee private rooms")
	default:
		s.accountError(ctx, err)
	}
	return identity.Session{}, false
}

var (
	roomNameTaken   = api.Error{Code: "name_taken", Message: "another room has this name"}
	accountNotFound = api.Error{Code: "account_not_found", Message: "no account has this ID"}
)

func (s *server) AdminCreateRoom(ctx context.Context, req api.AdminCreateRoomRequestObject) (api.AdminCreateRoomResponseObject, error) {
	by, ok := s.admin(ctx)
	if !ok {
		return nil, nil
	}
	room, err := s.rooms.Create(ctx, req.Body.Name)
	switch {
	case errors.Is(err, rooms.ErrInvalidName):
		return api.AdminCreateRoom400JSONResponse{InvalidNameJSONResponse: invalidName(err)}, nil
	case errors.Is(err, rooms.ErrNameTaken):
		return api.AdminCreateRoom409JSONResponse(roomNameTaken), nil
	case err != nil:
		return nil, err
	}
	s.logger.InfoContext(ctx, "admin created room", "room", room.ID, "name", room.Name, "by", by.Visitor.ID)
	return api.AdminCreateRoom201JSONResponse{Id: room.ID, Name: room.Name}, nil
}

func (s *server) AdminRenameRoom(ctx context.Context, req api.AdminRenameRoomRequestObject) (api.AdminRenameRoomResponseObject, error) {
	by, ok := s.admin(ctx)
	if !ok {
		return nil, nil
	}
	room, err := s.rooms.Rename(ctx, req.Id, req.Body.Name)
	switch {
	case errors.Is(err, rooms.ErrInvalidName):
		return api.AdminRenameRoom400JSONResponse{InvalidNameJSONResponse: invalidName(err)}, nil
	case errors.Is(err, rooms.ErrNotFound):
		return api.AdminRenameRoom404JSONResponse{RoomNotFoundJSONResponse: roomNotFound}, nil
	case errors.Is(err, rooms.ErrNameTaken):
		return api.AdminRenameRoom409JSONResponse(roomNameTaken), nil
	case err != nil:
		return nil, err
	}
	s.logger.InfoContext(ctx, "admin renamed room", "room", room.ID, "name", room.Name, "by", by.Visitor.ID)
	return api.AdminRenameRoom200JSONResponse{Id: room.ID, Name: room.Name}, nil
}

func (s *server) AdminGetAccessLink(ctx context.Context, _ api.AdminGetAccessLinkRequestObject) (api.AdminGetAccessLinkResponseObject, error) {
	if _, ok := s.admin(ctx); !ok {
		return nil, nil
	}
	link, err := s.identity.Link(ctx)
	if err != nil {
		return nil, err
	}
	return api.AdminGetAccessLink200JSONResponse{Link: link}, nil
}

// lockAsAdmin takes the lifecycle gate for an admin change and reports
// whether the caller may make it. It checks the caller before waiting, so
// refused callers never queue, and again once it holds the gate, because an
// operator change ahead in the queue may have disabled the caller, revoked
// its grant, or let its proof lapse. When it reports false it has answered the
// request and released the gate; it releases the gate also when the recheck
// panics, since a held gate would stall all admission until a restart.
func (s *server) lockAsAdmin(ctx context.Context) (identity.Session, bool) {
	return s.lockAs(ctx, s.admin)
}

func (s *server) lockAs(ctx context.Context, guard func(context.Context) (identity.Session, bool)) (by identity.Session, ok bool) {
	if _, ok := guard(ctx); !ok {
		return identity.Session{}, false
	}
	s.lifecycle.Lock()
	defer func() {
		if !ok {
			s.lifecycle.Unlock()
		}
	}()
	return guard(ctx)
}

// AdminRotateAccessLink replaces the link under the lifecycle gate, as the
// operator command does, so no guest is admitted between the commit and the
// end of the old link's access.
func (s *server) AdminRotateAccessLink(ctx context.Context, _ api.AdminRotateAccessLinkRequestObject) (api.AdminRotateAccessLinkResponseObject, error) {
	by, ok := s.lockAsAdmin(ctx)
	if !ok {
		return nil, nil
	}
	defer s.lifecycle.Unlock()
	link, effects, err := s.identity.RotateWithEffects(ctx)
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "admin rotated access link", "by", by.Visitor.ID)
	if err := s.lifecycle.Apply(ctx, effects); err != nil {
		return nil, err
	}
	return api.AdminRotateAccessLink200JSONResponse{Link: link}, nil
}

func (s *server) AdminListInvitations(ctx context.Context, _ api.AdminListInvitationsRequestObject) (api.AdminListInvitationsResponseObject, error) {
	if _, ok := s.admin(ctx); !ok {
		return nil, nil
	}
	invitations, err := s.identity.Invitations(ctx)
	if err != nil {
		return nil, err
	}
	body := api.AdminListInvitations200JSONResponse{Invitations: make([]api.AdminInvitation, 0, len(invitations))}
	for _, i := range invitations {
		invitation := api.AdminInvitation{Id: i.ID, CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt, Redeemed: i.Redeemed, Revoked: i.Revoked}
		if r := i.Redemption; r != nil {
			invitation.Redemption = &api.AdminInvitationRedemption{At: r.At, AccountId: r.AccountID, AccountName: r.AccountName, Ip: r.IP}
			if r.Location != (identity.Location{}) {
				invitation.Redemption.Location = &api.SignInLocation{CountryCode: r.Location.CountryCode, City: r.Location.City}
			}
		}
		body.Invitations = append(body.Invitations, invitation)
	}
	return body, nil
}

func (s *server) AdminCreateInvitation(ctx context.Context, _ api.AdminCreateInvitationRequestObject) (api.AdminCreateInvitationResponseObject, error) {
	by, ok := s.admin(ctx)
	if !ok {
		return nil, nil
	}
	i, err := s.identity.CreateInvitation(ctx)
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "admin created invitation", "invitation", i.ID, "by", by.Visitor.ID)
	// The times are stored in whole seconds, as the list shows them.
	return api.AdminCreateInvitation201JSONResponse{Id: i.ID, Link: i.Link, CreatedAt: i.CreatedAt.Truncate(time.Second), ExpiresAt: i.ExpiresAt.Truncate(time.Second)}, nil
}

func (s *server) AdminRevokeInvitation(ctx context.Context, req api.AdminRevokeInvitationRequestObject) (api.AdminRevokeInvitationResponseObject, error) {
	by, ok := s.admin(ctx)
	if !ok {
		return nil, nil
	}
	err := s.identity.RevokeInvitation(ctx, req.InvitationId)
	if errors.Is(err, identity.ErrInvalidProof) {
		return api.AdminRevokeInvitation404JSONResponse{Code: "invitation_not_found", Message: "no pending invitation has this reference"}, nil
	}
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "admin revoked invitation", "invitation", req.InvitationId, "by", by.Visitor.ID)
	return api.AdminRevokeInvitation204Response{}, nil
}

func (s *server) AdminListAccounts(ctx context.Context, _ api.AdminListAccountsRequestObject) (api.AdminListAccountsResponseObject, error) {
	if _, ok := s.admin(ctx); !ok {
		return nil, nil
	}
	accounts, err := s.identity.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	body := api.AdminListAccounts200JSONResponse{Accounts: make([]api.AdminAccount, 0, len(accounts))}
	for _, a := range accounts {
		body.Accounts = append(body.Accounts, api.AdminAccount{Id: a.ID, Name: a.Name, Disabled: a.Disabled, Admin: a.Admin, Overseer: a.Overseer, PrivateRooms: a.PrivateRooms})
	}
	return body, nil
}

// AdminDisableAccount disables an account under the lifecycle gate, as the
// operator command does, but never an admin's or an overseer's: the operator
// alone can do that, after revoking the grant or with `falky account disable`.
func (s *server) AdminDisableAccount(ctx context.Context, req api.AdminDisableAccountRequestObject) (api.AdminDisableAccountResponseObject, error) {
	by, ok := s.lockAsAdmin(ctx)
	if !ok {
		return nil, nil
	}
	defer s.lifecycle.Unlock()
	// Every disabling holds the gate, so what is read here still holds.
	before, err := s.identity.AccountInfo(ctx, req.AccountId)
	if err != nil && !errors.Is(err, identity.ErrNoVisitor) {
		return nil, err
	}
	effects, err := s.identity.DisableAccountUnlessAdmin(ctx, req.AccountId)
	switch {
	case errors.Is(err, identity.ErrNoVisitor):
		return api.AdminDisableAccount404JSONResponse(accountNotFound), nil
	case errors.Is(err, identity.ErrAccountIsAdmin):
		return api.AdminDisableAccount409JSONResponse{Code: "account_is_admin", Message: "an admin account cannot be disabled from the app"}, nil
	case err != nil:
		return nil, err
	}
	if !before.Disabled {
		s.logger.InfoContext(ctx, "admin disabled account", "account", req.AccountId, "by", by.Visitor.ID)
	}
	if err := s.lifecycle.Apply(ctx, effects); err != nil {
		return nil, err
	}
	return api.AdminDisableAccount204Response{}, nil
}

// AdminAllowPrivateRooms and AdminDisallowPrivateRooms change the mark as the
// operator commands do, without the lifecycle gate: the mark applies from the
// account's next request and ends nothing already running. Like the commands,
// they mark a disabled account too, where the mark has no effect.
func (s *server) AdminAllowPrivateRooms(ctx context.Context, req api.AdminAllowPrivateRoomsRequestObject) (api.AdminAllowPrivateRoomsResponseObject, error) {
	by, ok := s.admin(ctx)
	if !ok {
		return nil, nil
	}
	changed, err := s.identity.SetPrivateRooms(ctx, req.AccountId, true)
	switch {
	case errors.Is(err, identity.ErrNoVisitor):
		return api.AdminAllowPrivateRooms404JSONResponse(accountNotFound), nil
	case err != nil:
		return nil, err
	}
	if changed {
		s.logger.InfoContext(ctx, "admin allowed private rooms", "account", req.AccountId, "by", by.Visitor.ID)
	}
	return api.AdminAllowPrivateRooms204Response{}, nil
}

func (s *server) AdminDisallowPrivateRooms(ctx context.Context, req api.AdminDisallowPrivateRoomsRequestObject) (api.AdminDisallowPrivateRoomsResponseObject, error) {
	by, ok := s.admin(ctx)
	if !ok {
		return nil, nil
	}
	changed, err := s.identity.SetPrivateRooms(ctx, req.AccountId, false)
	switch {
	case errors.Is(err, identity.ErrNoVisitor):
		return api.AdminDisallowPrivateRooms404JSONResponse(accountNotFound), nil
	case err != nil:
		return nil, err
	}
	if changed {
		s.logger.InfoContext(ctx, "admin disallowed private rooms", "account", req.AccountId, "by", by.Visitor.ID)
	}
	return api.AdminDisallowPrivateRooms204Response{}, nil
}
