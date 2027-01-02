// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// Sign-in states of an account.
const (
	SignInStateSignInRequired     = "sign_in_required"
	SignInStateConnected          = "connected"
	SignInStateFailed             = "failed"
	SignInStateWaitingForReceiver = "waiting_for_receiver"
)

// SignInRequest is the keeper's sign-in request. None of it is secret.
type SignInRequest struct {
	Version   int       `json:"version"`
	RequestID string    `json:"request_id"`
	AccountID string    `json:"account_id"`
	PublicKey string    `json:"public_key"`
	HostID    string    `json:"host_id"`
	ExpiresAt time.Time `json:"expires_at"`
	ClientID  string    `json:"client_id,omitempty"`
	Subject   string    `json:"subject,omitempty"`
	// StartID, URL, UserCode and NeedsInput are for claude-acp, agy-acp,
	// github-copilot and grok-acp: the keeper answers a pending start with the link. URL and
	// UserCode belong to one sign-in; never log them.
	StartID    string `json:"start_id,omitempty"`
	URL        string `json:"url,omitempty"`
	UserCode   string `json:"user_code,omitempty"`
	NeedsInput *bool  `json:"needs_input,omitempty"`
	// CreatedAt is set by Hive (ignored on PUT).
	CreatedAt time.Time `json:"created_at,omitzero"`
}

// AccountSignIn is the sign-in state of an account. Request is nil when no
// request is open.
type AccountSignIn struct {
	State     string     `json:"state"`
	Connected bool       `json:"connected"`
	Reason    string     `json:"reason"`
	UpdatedAt *time.Time `json:"updated_at"`
	// StartRequestedAt is when the user started the sign-in; nil when no start is pending.
	StartRequestedAt *time.Time     `json:"start_requested_at"`
	Request          *SignInRequest `json:"request"`
}

// SignInReport is the keeper's state report.
type SignInReport struct {
	State     string `json:"state"`
	Connected bool   `json:"connected"`
	Reason    string `json:"reason,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	// StartID names the start the report is about (claude-acp, agy-acp,
	// github-copilot and grok-acp only); a conflict means the user has started again.
	StartID string `json:"start_id,omitempty"`
}

// SealedSignIn is an encrypted sign-in result: standard base64 of a binary
// age file.
type SealedSignIn struct {
	RequestID string `json:"request_id"`
	Sealed    string `json:"sealed"`
}

// KeptSignIn is an account whose sign-in the caller keeps. The keeper stores
// the sign-in under CredentialRef.
type KeptSignIn struct {
	Account       string `json:"account"`
	Kind          string `json:"kind"`
	CredentialRef string `json:"credential_ref"`
	BaseURL       string `json:"base_url,omitempty"`
	State         string `json:"state"`
	Connected     bool   `json:"connected"`
	// StartID and StartRequestedAt are set while a start of a program kind waits for the keeper.
	StartID          string     `json:"start_id,omitempty"`
	StartRequestedAt *time.Time `json:"start_requested_at,omitempty"`
}

// SignInSettings are the sign-in settings of the installation.
type SignInSettings struct {
	// DefaultKeeper keeps new accounts that name no keeper ("" = none).
	DefaultKeeper string `json:"default_keeper"`
	// DefaultLoginKeeper is offered for claude-acp, agy-acp, github-copilot and grok-acp accounts ("" = none).
	DefaultLoginKeeper string `json:"default_login_keeper"`
	// LocalWorkerTeamID is the team that local workers join ("" outside local mode).
	LocalWorkerTeamID string `json:"local_worker_team_id"`
}

// ListSignIns returns the accounts whose keeper is the caller, and no others.
// Only a nil error makes an account's absence meaningful.
func (c *Client) ListSignIns(ctx context.Context) ([]KeptSignIn, error) {
	var out []KeptSignIn
	if err := c.do(ctx, http.MethodGet, "/v1/catalog/sign-ins", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetSignInSettings returns the sign-in settings (agent:manage).
func (c *Client) GetSignInSettings(ctx context.Context) (*SignInSettings, error) {
	var out SignInSettings
	return &out, c.do(ctx, http.MethodGet, "/v1/catalog/sign-in-settings", nil, &out)
}

func signInPath(account string) string {
	return "/v1/catalog/accounts/" + url.PathEscape(account) + "/sign-in"
}

// GetAccountSignIn returns the sign-in state of an account (agent:manage).
func (c *Client) GetAccountSignIn(ctx context.Context, account string) (*AccountSignIn, error) {
	var out AccountSignIn
	return &out, c.do(ctx, http.MethodGet, signInPath(account), nil, &out)
}

// PutAccountSignInRequest opens or replaces the sign-in request (keeper).
func (c *Client) PutAccountSignInRequest(ctx context.Context, account string, req SignInRequest) (*AccountSignIn, error) {
	body := req
	body.CreatedAt = time.Time{}
	var out AccountSignIn
	return &out, c.do(ctx, http.MethodPut, signInPath(account)+"/request", body, &out)
}

// GetAccountSignInSealed collects the encrypted result (keeper). It returns
// nil when nothing is waiting.
func (c *Client) GetAccountSignInSealed(ctx context.Context, account string) (*SealedSignIn, error) {
	var out SealedSignIn
	if err := c.do(ctx, http.MethodGet, signInPath(account)+"/sealed", nil, &out); err != nil {
		return nil, err
	}
	if out.RequestID == "" {
		return nil, nil
	}
	return &out, nil
}

// PutAccountSignInState reports the sign-in state (keeper).
func (c *Client) PutAccountSignInState(ctx context.Context, account string, report SignInReport) (*AccountSignIn, error) {
	var out AccountSignIn
	return &out, c.do(ctx, http.MethodPut, signInPath(account)+"/state", report, &out)
}

// PostAccountSignInSealed delivers the encrypted result for the open request
// (agent:manage).
func (c *Client) PostAccountSignInSealed(ctx context.Context, account string, sealed SealedSignIn) (*AccountSignIn, error) {
	var out AccountSignIn
	return &out, c.do(ctx, http.MethodPost, signInPath(account)+"/sealed", sealed, &out)
}

// StartAccountSignIn starts the sign-in of a claude-acp, agy-acp,
// github-copilot or grok-acp account with a keeper (agent:manage).
func (c *Client) StartAccountSignIn(ctx context.Context, account string) (*AccountSignIn, error) {
	var out AccountSignIn
	return &out, c.do(ctx, http.MethodPost, signInPath(account)+"/start", nil, &out)
}
