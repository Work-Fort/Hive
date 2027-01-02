// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Sign-in of accounts of kind openai-chatgpt, and of the API key kinds that
// name a keeper (anthropic-api, google-api, xai-api, openai-compatible). The program
// kinds claude-acp, agy-acp, github-copilot and grok-acp sign in with their own program,
// run by the keeper when the user clicks: the app starts it (Start), the
// keeper answers with the link (OpenRequest with a start_id and url). The keeper (the
// one principal named by ProviderAccount.Keeper) opens a request with an age
// public key; the WorkFort app signs the user in and delivers the result
// encrypted to that key; the keeper collects and reports. Hive only passes
// the encrypted data on and never sees a token.

// Reported sign-in states. SignInStateWaitingForReceiver is shown while a
// delivery waits for the keeper; it is never stored.
const (
	SignInStateSignInRequired     = "sign_in_required"
	SignInStateConnected          = "connected"
	SignInStateFailed             = "failed"
	SignInStateWaitingForReceiver = "waiting_for_receiver"
)

// Sign-in bounds.
const (
	// SignInMaxRequestLifetime caps how far in the future a request expires.
	SignInMaxRequestLifetime = 48 * time.Hour
	// SignInDeliveryTTL is how long an uncollected delivery is kept.
	SignInDeliveryTTL = 10 * time.Minute
	// SignInMaxSealedBytes caps the decoded size of a delivery.
	SignInMaxSealedBytes = 64 << 10
	// SignInMaxReasonLen caps the reported reason.
	SignInMaxReasonLen = 1024
	// SignInStartTTL is how long a start waits for the keeper's request.
	SignInStartTTL = 5 * time.Minute
	// SignInMaxStartRequestLifetime caps a request of a started sign-in.
	SignInMaxStartRequestLifetime = time.Hour
	// SignInMaxURLLen and SignInMaxUserCodeLen cap the link and its code.
	SignInMaxURLLen      = 4096
	SignInMaxUserCodeLen = 64
)

var (
	// ErrInvalidSignIn is returned for a malformed sign-in request, delivery
	// or report.
	ErrInvalidSignIn = errors.New("invalid sign-in")
	// ErrSignInConflict is returned when a delivery does not match the open
	// request or a delivery is already waiting.
	ErrSignInConflict = errors.New("sign-in conflict")
)

var (
	signInIDRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	agePublicKeyRe = regexp.MustCompile(`^age1[0-9a-z]{20,}$`)
	principalRe    = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
)

// SignInRequest is the keeper's open request. None of it is secret.
type SignInRequest struct {
	Version   int       `json:"version"`
	RequestID string    `json:"request_id"`
	AccountID string    `json:"account_id"`
	PublicKey string    `json:"public_key"`
	HostID    string    `json:"host_id"`
	ExpiresAt time.Time `json:"expires_at"`
	ClientID  string    `json:"client_id,omitempty"`
	Subject   string    `json:"subject,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// The next four belong to the program kinds (see KindSignInStartedByUser).
	// URL and UserCode belong to one sign-in: never log them.
	StartID    string `json:"start_id,omitempty"`
	URL        string `json:"url,omitempty"`
	UserCode   string `json:"user_code,omitempty"`
	NeedsInput bool   `json:"needs_input,omitempty"`
}

// SignInDelivery is an encrypted sign-in result waiting for the keeper.
// Sealed is standard base64 of a binary age file; Hive never interprets it.
type SignInDelivery struct {
	RequestID   string
	Sealed      string
	DeliveredAt time.Time
}

// SignInReport is the keeper's state report.
type SignInReport struct {
	State     string
	Connected bool
	Reason    string
	// RequestID, when set, closes that request if it is the open one.
	RequestID string
	// StartID, when set, names the start the report is about (program kinds
	// only): it ends the pending start, or closes the request that answered it.
	StartID string
}

// AccountSignIn is the sign-in row of one account.
type AccountSignIn struct {
	Account string
	// State is the last reported state (never waiting_for_receiver).
	State string
	// Connected reports whether the keeper has a working sign-in.
	Connected bool
	Reason    string
	Request   *SignInRequest
	Delivery  *SignInDelivery
	UpdatedAt time.Time
	// StartID and StartRequestedAt are set while a start waits for the
	// keeper's request (program kinds only).
	StartID          string
	StartRequestedAt time.Time
}

// ApplySignInDefaults completes an account of the sign-in kind that leaves its
// credential name or keeper empty: the credential is named after the account
// and defaultKeeper ("" = none) keeps it. Explicit values stay.
func ApplySignInDefaults(a *ProviderAccount, defaultKeeper string) {
	if !KindHasSignIn(a.Kind) {
		return
	}
	// The default keeper is only for ChatGPT; the API key kinds are opt-in.
	if a.Kind == AccountKindOpenAIChatGPT && a.Keeper == "" {
		a.Keeper = defaultKeeper
	}
	if a.CredentialRef == "" && a.HasSignIn() {
		a.CredentialRef = a.Name
	}
}

// KindHasSignIn reports whether accounts of the kind can have a sign-in: the
// ChatGPT subscription and the API key kinds (when they have a keeper).
func KindHasSignIn(kind string) bool {
	switch kind {
	case AccountKindOpenAIChatGPT, AccountKindAnthropicAPI, AccountKindGoogleAPI, AccountKindXAIAPI, AccountKindOpenAICompatible:
		return true
	}
	return KindSignInStartedByUser(kind)
}

// KindSignInStartedByUser reports whether the sign-in of the kind is started
// by the user's click: the kind signs in with its own program, run by the
// keeper (claude-acp, agy-acp, github-copilot, grok-acp).
func KindSignInStartedByUser(kind string) bool {
	switch kind {
	case AccountKindClaudeACP, AccountKindAgyACP, AccountKindGitHubCopilot, AccountKindGrokACP:
		return true
	}
	return false
}

// KindHasLoginFolder reports whether accounts of the kind have a login folder
// in the auth share before they get a keeper (claude-acp, agy-acp, grok-acp).
func KindHasLoginFolder(kind string) bool {
	return kind == AccountKindClaudeACP || kind == AccountKindAgyACP || kind == AccountKindGrokACP
}

// SignInStartedByUser reports whether the account has a sign-in that the
// user starts: one of those kinds, with a keeper.
func (a *ProviderAccount) SignInStartedByUser() bool {
	return KindSignInStartedByUser(a.Kind) && a.Keeper != ""
}

// HasSignIn reports whether the account has a sign-in: its kind allows one
// and, for the API key kinds, it has a keeper. A ChatGPT account always has
// one. Without a keeper an API key account keeps its key in the agents'
// secrets directory.
func (a *ProviderAccount) HasSignIn() bool {
	if a.Kind == AccountKindOpenAIChatGPT {
		return true
	}
	return KindHasSignIn(a.Kind) && a.Keeper != ""
}

// CredentialSource returns where the runtime resolves the account's
// credential_ref: the auth_share for an account with a sign-in, else by kind
// ("" when the kind does not tell).
func (a *ProviderAccount) CredentialSource() string {
	if a.HasSignIn() {
		return CredentialSourceAuthShare
	}
	return CredentialSourceOfKind(a.Kind)
}

// CheckSignInCredential refuses a credential name that is already taken: the
// keeper stores each sign-in in a folder of that name, in a share that also
// holds other logins. A name is taken when another account uses it or when the
// auth_share inventory (shared) lists it. ownFolder skips the inventory: the
// account already owns that folder (a program kind that gets a keeper).
func CheckSignInCredential(a *ProviderAccount, accounts []*ProviderAccount, shared []*CredentialRefEntry, ownFolder bool) error {
	for _, other := range accounts {
		if other.Name != a.Name && other.CredentialRef == a.CredentialRef {
			return fmt.Errorf("%w: credential name %q is used by account %q; choose another name",
				ErrAlreadyExists, a.CredentialRef, other.Name)
		}
	}
	if ownFolder {
		return nil
	}
	for _, e := range shared {
		if e.Source == CredentialSourceAuthShare && e.Ref == a.CredentialRef {
			return fmt.Errorf("%w: credential name %q belongs to an existing shared login; choose another name",
				ErrAlreadyExists, a.CredentialRef)
		}
	}
	return nil
}

// NewAccountSignIn returns the sign-in of an account that has none stored.
func NewAccountSignIn(account string) *AccountSignIn {
	return &AccountSignIn{Account: account, State: SignInStateSignInRequired}
}

func invalidSignIn(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidSignIn, fmt.Sprintf(format, args...))
}

func conflictSignIn(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrSignInConflict, fmt.Sprintf(format, args...))
}

// ValidatePrincipalName checks a principal's canonical name: 1-256 printable
// ASCII characters without spaces.
func ValidatePrincipalName(field, v string) error {
	if !principalRe.MatchString(v) {
		return invalid("%s must be 1-256 printable characters without spaces", field)
	}
	return nil
}

func validateSignInText(field, v string, required bool) error {
	if v == "" {
		if required {
			return invalidSignIn("%s is required", field)
		}
		return nil
	}
	if !principalRe.MatchString(v) {
		return invalidSignIn("%s must be 1-256 printable characters without spaces", field)
	}
	return nil
}

// ValidateSignInRequest checks a request for account at time now.
func ValidateSignInRequest(account string, r *SignInRequest, now time.Time) error {
	if r.Version < 1 || r.Version > 1000 {
		return invalidSignIn("version must be between 1 and 1000")
	}
	if !signInIDRe.MatchString(r.RequestID) {
		return invalidSignIn("request_id must match %s", signInIDRe)
	}
	if r.AccountID != account {
		return invalidSignIn("account_id must equal the account name %q", account)
	}
	if len(r.PublicKey) > 4100 || !agePublicKeyRe.MatchString(r.PublicKey) {
		return invalidSignIn("public_key must be an age recipient (age1...)")
	}
	if err := validateSignInText("host_id", r.HostID, true); err != nil {
		return err
	}
	if err := validateSignInText("client_id", r.ClientID, false); err != nil {
		return err
	}
	if err := validateSignInText("subject", r.Subject, false); err != nil {
		return err
	}
	if !r.ExpiresAt.After(now) {
		return invalidSignIn("expires_at must be in the future")
	}
	if r.ExpiresAt.After(now.Add(SignInMaxRequestLifetime)) {
		return invalidSignIn("expires_at must be at most %s from now", SignInMaxRequestLifetime)
	}
	return nil
}

// OpenRequestAt returns the open request, or nil when none is open or it has
// expired.
func (s *AccountSignIn) OpenRequestAt(now time.Time) *SignInRequest {
	if s.Request == nil || !now.Before(s.Request.ExpiresAt) {
		return nil
	}
	return s.Request
}

// ExpireDelivery drops a delivery older than SignInDeliveryTTL and reports
// whether it did.
func (s *AccountSignIn) ExpireDelivery(now time.Time) bool {
	if s.Delivery == nil || now.Before(s.Delivery.DeliveredAt.Add(SignInDeliveryTTL)) {
		return false
	}
	s.Delivery = nil
	s.UpdatedAt = now
	return true
}

// DisplayState returns the state to show: waiting_for_receiver while a
// delivery waits, otherwise the reported state.
func (s *AccountSignIn) DisplayState(now time.Time) string {
	if s.Delivery != nil && now.Before(s.Delivery.DeliveredAt.Add(SignInDeliveryTTL)) {
		return SignInStateWaitingForReceiver
	}
	return s.State
}

// PendingStartAt returns the pending start's ID, or "" when none is pending
// or it has expired.
func (s *AccountSignIn) PendingStartAt(now time.Time) string {
	if s.StartID == "" || s.StartRequestedAt.IsZero() || !now.Before(s.StartRequestedAt.Add(SignInStartTTL)) {
		return ""
	}
	return s.StartID
}

// Start records a new start by the user. It drops an open request and an
// uncollected delivery, so an old link is never shown; state, connected and
// reason stay.
func (s *AccountSignIn) Start(now time.Time) error {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Errorf("start id: %w", err)
	}
	s.StartID = hex.EncodeToString(b[:])
	s.StartRequestedAt = now
	s.Request = nil
	s.Delivery = nil
	s.UpdatedAt = now
	return nil
}

// validateStartedRequest checks the fields of a program kind's request.
func validateStartedRequest(r *SignInRequest, now time.Time) error {
	if !signInIDRe.MatchString(r.StartID) {
		return invalidSignIn("start_id must match %s", signInIDRe)
	}
	if r.URL == "" {
		return invalidSignIn("url is required")
	}
	if len(r.URL) > SignInMaxURLLen {
		return invalidSignIn("url must be at most %d characters", SignInMaxURLLen)
	}
	u, err := url.Parse(r.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return invalidSignIn("url must be an https link with a host and no user info")
	}
	if len(r.UserCode) > SignInMaxUserCodeLen {
		return invalidSignIn("user_code must be at most %d characters", SignInMaxUserCodeLen)
	}
	for _, c := range r.UserCode {
		if !unicode.IsPrint(c) {
			return invalidSignIn("user_code must be printable characters")
		}
	}
	if r.ExpiresAt.After(now.Add(SignInMaxStartRequestLifetime)) {
		return invalidSignIn("expires_at must be at most %s from now for this kind", SignInMaxStartRequestLifetime)
	}
	return nil
}

// OpenRequest opens or replaces the request. Replacing drops an uncollected
// delivery. For a program kind (startedByUser) the request answers the pending
// start: start_id and url are required, start_id must be the pending start
// (409), and opening the request uses the start up. The same request sent
// again for the same start_id succeeds and keeps its delivery. For the other
// kinds the program fields are refused.
func (s *AccountSignIn) OpenRequest(r SignInRequest, now time.Time, startedByUser bool) error {
	if err := ValidateSignInRequest(s.Account, &r, now); err != nil {
		return err
	}
	if !startedByUser {
		if r.StartID != "" || r.URL != "" || r.UserCode != "" || r.NeedsInput {
			return invalidSignIn("start_id, url, user_code and needs_input are only for the kinds that sign in with their own program")
		}
		r.ExpiresAt = r.ExpiresAt.UTC()
		r.CreatedAt = now
		s.Request = &r
		s.Delivery = nil
		s.UpdatedAt = now
		return nil
	}
	if err := validateStartedRequest(&r, now); err != nil {
		return err
	}
	r.ExpiresAt = r.ExpiresAt.UTC()
	if open := s.OpenRequestAt(now); open != nil && open.StartID == r.StartID {
		// A retry after a lost answer.
		if open.RequestID != r.RequestID {
			return conflictSignIn("start_id was already used by another request")
		}
		r.CreatedAt = open.CreatedAt
		s.Request = &r
		s.UpdatedAt = now
		return nil
	}
	if pending := s.PendingStartAt(now); pending == "" || pending != r.StartID {
		return conflictSignIn("start_id is not the pending start")
	}
	r.CreatedAt = now
	s.Request = &r
	s.Delivery = nil
	s.StartID, s.StartRequestedAt = "", time.Time{}
	s.UpdatedAt = now
	return nil
}

// Deliver stores the encrypted result for the open request. sealed must be
// standard base64 of at most SignInMaxSealedBytes; its content is never
// interpreted.
func (s *AccountSignIn) Deliver(requestID, sealed string, now time.Time) error {
	if sealed == "" {
		return invalidSignIn("sealed is required")
	}
	if base64.StdEncoding.DecodedLen(len(sealed)) > SignInMaxSealedBytes+2 {
		return invalidSignIn("sealed must be at most %d bytes", SignInMaxSealedBytes)
	}
	// The decoder skips line breaks; standard base64 has none.
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || strings.ContainsAny(sealed, "\r\n") {
		return invalidSignIn("sealed must be standard base64")
	}
	if len(raw) == 0 || len(raw) > SignInMaxSealedBytes {
		return invalidSignIn("sealed must be 1 to %d bytes", SignInMaxSealedBytes)
	}
	s.ExpireDelivery(now)
	open := s.OpenRequestAt(now)
	switch {
	case s.Request == nil || s.Request.RequestID != requestID:
		return conflictSignIn("request_id is not the open request")
	case open == nil:
		return conflictSignIn("the request has expired")
	case s.Request.StartID != "" && !s.Request.NeedsInput:
		return conflictSignIn("the request takes no answer (needs_input is false)")
	case s.Delivery != nil:
		return conflictSignIn("a delivery is already waiting for the keeper")
	}
	s.Delivery = &SignInDelivery{RequestID: requestID, Sealed: sealed, DeliveredAt: now}
	s.UpdatedAt = now
	return nil
}

// Report records the keeper's state. With a RequestID equal to the open
// request it closes that request and deletes its delivery; a report for an
// older request leaves the newer one alone. With a StartID it does the same
// for that start, and fails for an older one. A report with neither, such as a
// failed renewal, leaves a pending start and an open request alone.
func (s *AccountSignIn) Report(r SignInReport, now time.Time) error {
	switch r.State {
	case SignInStateSignInRequired, SignInStateConnected, SignInStateFailed:
	default:
		return invalidSignIn("state must be %q, %q or %q", SignInStateSignInRequired, SignInStateConnected, SignInStateFailed)
	}
	if len(r.Reason) > SignInMaxReasonLen {
		return invalidSignIn("reason must be at most %d characters", SignInMaxReasonLen)
	}
	if r.RequestID != "" && !signInIDRe.MatchString(r.RequestID) {
		return invalidSignIn("request_id must match %s", signInIDRe)
	}
	if r.StartID != "" {
		if !signInIDRe.MatchString(r.StartID) {
			return invalidSignIn("start_id must match %s", signInIDRe)
		}
		answered := s.Request != nil && s.Request.StartID == r.StartID
		if !answered && s.PendingStartAt(now) != r.StartID {
			// The user has started again, or the start has expired: a late
			// report must not replace the state of the newer attempt.
			return conflictSignIn("start_id is neither the pending start nor the one of the open request")
		}
		if answered {
			s.Request, s.Delivery = nil, nil
		} else {
			s.StartID, s.StartRequestedAt = "", time.Time{}
		}
	}
	s.State, s.Connected, s.Reason = r.State, r.Connected, r.Reason
	if r.RequestID != "" && s.Request != nil && s.Request.RequestID == r.RequestID {
		s.Request = nil
		s.Delivery = nil
	}
	s.UpdatedAt = now
	return nil
}
