package httpapi

import (
	"context"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
)

func deviceBody(d identity.Device) api.DeviceDescription {
	return api.DeviceDescription{Browser: d.Browser, Os: d.OS}
}

func (s *server) RenamePasskey(ctx context.Context, req api.RenamePasskeyRequestObject) (api.RenamePasskeyResponseObject, error) {
	p, err := s.identity.RenamePasskey(ctx, accountToken(ctx), req.CredentialId, req.Body.Label)
	if s.accountError(ctx, err) {
		return nil, nil
	}
	return api.RenamePasskey200JSONResponse(passkeyBody(p)), nil
}

func (s *server) ListAccountSessions(ctx context.Context, _ api.ListAccountSessionsRequestObject) (api.ListAccountSessionsResponseObject, error) {
	sessions, err := s.identity.DeviceSessions(ctx, accountToken(ctx))
	if s.accountError(ctx, err) {
		return nil, nil
	}
	result := make([]api.AccountDeviceSession, 0, len(sessions))
	for _, d := range sessions {
		result = append(result, api.AccountDeviceSession{
			Id: d.ID, Device: deviceBody(d.Device), CreatedAt: d.CreatedAt, LastActiveAt: d.LastActiveAt,
			ExpiresAt: d.ExpiresAt, Current: d.Current,
		})
	}
	return api.ListAccountSessions200JSONResponse{Sessions: result}, nil
}

// EndAccountSession revokes under the lifecycle gate and enforces before
// answering, as logout does, so the ended browser loses live and voice access.
func (s *server) EndAccountSession(ctx context.Context, req api.EndAccountSessionRequestObject) (api.EndAccountSessionResponseObject, error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	effects, err := s.identity.EndDeviceSession(ctx, accountToken(ctx), req.SessionId)
	if s.accountError(ctx, err) {
		return nil, nil
	}
	if err := s.lifecycle.Apply(ctx, effects); err != nil {
		return nil, err
	}
	return api.EndAccountSession200JSONResponse{}, nil
}

func (s *server) EndOtherAccountSessions(ctx context.Context, _ api.EndOtherAccountSessionsRequestObject) (api.EndOtherAccountSessionsResponseObject, error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	effects, err := s.identity.EndOtherDeviceSessions(ctx, accountToken(ctx))
	if s.accountError(ctx, err) {
		return nil, nil
	}
	if err := s.lifecycle.Apply(ctx, effects); err != nil {
		return nil, err
	}
	return api.EndOtherAccountSessions200JSONResponse{Ended: len(effects.RevokedSessions)}, nil
}

func (s *server) ListSignInHistory(ctx context.Context, _ api.ListSignInHistoryRequestObject) (api.ListSignInHistoryResponseObject, error) {
	entries, err := s.identity.SignInHistory(ctx, accountToken(ctx))
	if s.accountError(ctx, err) {
		return nil, nil
	}
	result := make([]api.SignInHistoryEntry, 0, len(entries))
	for _, e := range entries {
		result = append(result, api.SignInHistoryEntry{
			Id: e.ID, Type: api.SignInHistoryEntryType(e.Type), Outcome: api.SignInHistoryEntryOutcome(e.Outcome),
			Device: deviceBody(e.Device), CreatedAt: e.CreatedAt, ApprovedAt: e.ApprovedAt, SignedInAt: e.SignedInAt,
		})
	}
	return api.ListSignInHistory200JSONResponse{SignIns: result}, nil
}
