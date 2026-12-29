package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/kisshot/falky/server/internal/identity"
)

// Lifecycle is shared with public lifecycle mutations and live/voice admission.
type Lifecycle interface {
	Lock()
	Unlock()
	Apply(context.Context, identity.Effects) error
}

func accountRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("POST /invitations", func(w http.ResponseWriter, r *http.Request) {
		invite, err := deps.Identity.CreateInvitation(r.Context())
		if adminAccountError(w, err) {
			return
		}
		writeJSON(w, 200, invite)
	})
	mux.HandleFunc("GET /invitations", func(w http.ResponseWriter, r *http.Request) {
		invites, err := deps.Identity.Invitations(r.Context())
		if adminAccountError(w, err) {
			return
		}
		writeJSON(w, 200, invites)
	})
	mux.HandleFunc("DELETE /invitations/{id}", func(w http.ResponseWriter, r *http.Request) {
		if adminAccountError(w, deps.Identity.RevokeInvitation(r.Context(), r.PathValue("id"))) {
			return
		}
		writeJSON(w, 200, struct{}{})
	})
	mux.HandleFunc("GET /accounts", func(w http.ResponseWriter, r *http.Request) {
		accounts, err := deps.Identity.Accounts(r.Context())
		if adminAccountError(w, err) {
			return
		}
		writeJSON(w, 200, accounts)
	})
	mux.HandleFunc("POST /accounts/{id}/recovery", func(w http.ResponseWriter, r *http.Request) {
		grant, err := deps.Identity.IssueRecovery(r.Context(), r.PathValue("id"))
		if adminAccountError(w, err) {
			return
		}
		writeJSON(w, 200, grant)
	})
	for method, allowed := range map[string]bool{"PUT": true, "DELETE": false} {
		mux.HandleFunc(method+" /accounts/{id}/private-rooms", func(w http.ResponseWriter, r *http.Request) {
			if _, err := deps.Identity.SetPrivateRooms(r.Context(), r.PathValue("id"), allowed); adminAccountError(w, err) {
				return
			}
			writeJSON(w, 200, struct{}{})
		})
	}
	mux.HandleFunc("POST /accounts/{id}/disable", func(w http.ResponseWriter, r *http.Request) {
		if deps.Lifecycle == nil {
			writeJSON(w, http.StatusServiceUnavailable, errorBody{Error: "lifecycle enforcement unavailable"})
			return
		}
		deps.Lifecycle.Lock()
		defer deps.Lifecycle.Unlock()
		effects, err := deps.Identity.DisableAccount(r.Context(), r.PathValue("id"))
		if adminAccountError(w, err) {
			return
		}
		if adminAccountError(w, deps.Lifecycle.Apply(r.Context(), effects)) {
			return
		}
		writeJSON(w, 200, struct{}{})
	})
	// Admin and overseer are granted and revoked here only: no app endpoint
	// can.
	for tier, set := range map[string]func(context.Context, string, bool) (bool, error){"admin": deps.Identity.SetAdmin, "overseer": deps.Identity.SetOverseer} {
		for method, held := range map[string]bool{"POST": true, "DELETE": false} {
			mux.HandleFunc(method+" /accounts/{id}/"+tier, func(w http.ResponseWriter, r *http.Request) {
				setTier(w, r, deps, tier, set, held)
			})
		}
	}
}

func setTier(w http.ResponseWriter, r *http.Request, deps Deps, tier string, set func(context.Context, string, bool) (bool, error), held bool) {
	id := r.PathValue("id")
	changed, err := set(r.Context(), id, held)
	switch {
	case errors.Is(err, identity.ErrNoVisitor):
		writeJSON(w, http.StatusNotFound, errorBody{Error: fmt.Sprintf("no account has the ID %q", id)})
	case errors.Is(err, identity.ErrDisabled):
		writeJSON(w, http.StatusConflict, errorBody{Error: fmt.Sprintf("account %q is disabled and cannot be an %s", id, tier)})
	case err != nil:
		deps.Logger.Error("admin: set "+tier+" grant", "error", err)
		writeJSON(w, http.StatusInternalServerError, errorBody{Error: "cannot change the " + tier + " grant"})
	default:
		switch {
		case !changed:
		case held:
			deps.Logger.Info(tier+" granted", "account", id, "by", "operator")
		default:
			deps.Logger.Info(tier+" revoked", "account", id, "by", "operator")
		}
		writeJSON(w, http.StatusOK, struct{}{})
	}
}

func adminAccountError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	status := 500
	message := "account operation failed"
	if errors.Is(err, identity.ErrNoVisitor) || errors.Is(err, identity.ErrInvalidProof) || errors.Is(err, identity.ErrDisabled) {
		status = 400
		message = "account or invitation is unavailable"
	}
	writeJSON(w, status, errorBody{Error: message})
	return true
}

func (c *Client) CreateInvitation(ctx context.Context) (identity.Invitation, error) {
	var out identity.Invitation
	err := c.do(ctx, http.MethodPost, "/invitations", nil, &out)
	return out, err
}

func (c *Client) Invitations(ctx context.Context) ([]identity.Invitation, error) {
	var out []identity.Invitation
	err := c.do(ctx, http.MethodGet, "/invitations", nil, &out)
	return out, err
}

func (c *Client) RevokeInvitation(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodDelete, "/invitations/"+url.PathEscape(id), nil, &out)
}

func (c *Client) Accounts(ctx context.Context) ([]identity.AccountInfo, error) {
	var out []identity.AccountInfo
	err := c.do(ctx, http.MethodGet, "/accounts", nil, &out)
	return out, err
}

// AllowPrivateRooms marks the account id as allowed to create private rooms,
// from its next request on.
func (c *Client) AllowPrivateRooms(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodPut, "/accounts/"+url.PathEscape(id)+"/private-rooms", nil, &out)
}

// DisallowPrivateRooms clears the mark AllowPrivateRooms sets. The account's
// private rooms carry on until they go unused.
func (c *Client) DisallowPrivateRooms(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodDelete, "/accounts/"+url.PathEscape(id)+"/private-rooms", nil, &out)
}

func (c *Client) DisableAccount(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodPost, "/accounts/"+url.PathEscape(id)+"/disable", nil, &out)
}

func (c *Client) IssueRecovery(ctx context.Context, id string) (identity.RecoveryGrant, error) {
	var out identity.RecoveryGrant
	err := c.do(ctx, http.MethodPost, "/accounts/"+url.PathEscape(id)+"/recovery", nil, &out)
	return out, err
}

// GrantAdmin lets the account id manage the server from the app.
func (c *Client) GrantAdmin(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodPost, "/accounts/"+url.PathEscape(id)+"/admin", nil, &out)
}

// RevokeAdmin takes admin from the account id; its next admin request is
// refused unless it is an overseer.
func (c *Client) RevokeAdmin(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodDelete, "/accounts/"+url.PathEscape(id)+"/admin", nil, &out)
}

// GrantOverseer lets the account id oversee every private room from the
// app, and do everything an admin can.
func (c *Client) GrantOverseer(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodPost, "/accounts/"+url.PathEscape(id)+"/overseer", nil, &out)
}

// RevokeOverseer takes overseer from the account id; its next overseer
// request is refused.
func (c *Client) RevokeOverseer(ctx context.Context, id string) error {
	var out struct{}
	return c.do(ctx, http.MethodDelete, "/accounts/"+url.PathEscape(id)+"/overseer", nil, &out)
}
