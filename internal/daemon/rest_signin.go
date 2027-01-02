// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// Sign-in of subscription accounts. The keeper (the principal named by the
// account's keeper field) opens a request and collects the encrypted result;
// the WorkFort app (global agent:manage) reads the state and delivers the
// result. Hive passes the encrypted data on and never sees a token. The
// encrypted data is never logged and never returned to anyone but the keeper.

// signInNow is the sign-in clock (replaced in tests).
var signInNow = func() time.Time { return time.Now().UTC() }

// keepCapability is required in a scoped API key for keeper calls.
const keepCapability = "account:keep"

// --- types ---

// SignInRequestBody is a keeper's sign-in request. It is exported because Huma
// omits embedded unexported structs from the schema.
type SignInRequestBody struct {
	Version   int       `json:"version" doc:"Request format version" minimum:"1" maximum:"1000"`
	RequestID string    `json:"request_id" doc:"Request ID chosen by the keeper" minLength:"1" maxLength:"128"`
	AccountID string    `json:"account_id" doc:"Must equal the account name" minLength:"1" maxLength:"64"`
	PublicKey string    `json:"public_key" doc:"age recipient (age1...) the result is encrypted to" minLength:"1" maxLength:"4100"`
	HostID    string    `json:"host_id" doc:"Keeper host ID" minLength:"1" maxLength:"256"`
	ExpiresAt time.Time `json:"expires_at" doc:"Expiry, at most 48 hours from now"`
	ClientID  string    `json:"client_id,omitempty" doc:"Optional OAuth client ID" maxLength:"256"`
	Subject   string    `json:"subject,omitempty" doc:"Optional expected subject" maxLength:"256"`
	// The next four are for claude-acp, agy-acp, github-copilot and grok-acp only (422 for other kinds).
	StartID    string `json:"start_id,omitempty" doc:"The pending start this request answers (required for claude-acp, agy-acp, github-copilot, grok-acp; 409 when it is not the pending start)" maxLength:"128"`
	URL        string `json:"url,omitempty" doc:"Sign-in link of the program: https, a host, no user info, at most 4096 characters (required for those kinds). Belongs to one sign-in; never logged" maxLength:"4096"`
	UserCode   string `json:"user_code,omitempty" doc:"Code the user enters at the link, at most 64 printable characters. Never logged" maxLength:"64"`
	NeedsInput *bool  `json:"needs_input,omitempty" doc:"Whether the user's answer (POST .../sign-in/sealed) is needed; false refuses an answer"`
}

type signInRequestResponse struct {
	SignInRequestBody
	CreatedAt time.Time `json:"created_at" doc:"When the request was opened"`
}

type signInResponse struct {
	State     string     `json:"state" doc:"sign_in_required, connected, failed or waiting_for_receiver" enum:"sign_in_required,connected,failed,waiting_for_receiver"`
	Connected bool       `json:"connected" doc:"Whether the keeper has a working sign-in"`
	Reason    string     `json:"reason" doc:"Reason reported by the keeper"`
	UpdatedAt *time.Time `json:"updated_at" doc:"Last change; null before the first" nullable:"true"`
	// StartRequestedAt is when the user started the program; null when no start is pending.
	StartRequestedAt *time.Time             `json:"start_requested_at" doc:"When the user started the sign-in; null when no start is pending (a start expires after 5 minutes)" nullable:"true"`
	Request          *signInRequestResponse `json:"request" doc:"The open request; null when none is open"`
}

type SignInOutput struct {
	Body signInResponse
}

// PutSignInRequestInput reads a workfort.hive.v1 SignInRequest.
type PutSignInRequestInput struct {
	Account string `path:"account" doc:"Provider account name"`
	Body    putSignInRequestBody
}

type putSignInRequestBody struct {
	protoBody[hivev1.SignInRequest, *hivev1.SignInRequest]
}

func (putSignInRequestBody) Schema(huma.Registry) *huma.Schema {
	s := protoSchema(&hivev1.SignInRequest{})
	delete(s.Properties, "created_at") // set by Hive
	requireProps(s, "version", "request_id", "account_id", "public_key", "host_id", "expires_at")
	maxLengths(s, map[string]int{
		"request_id": 128, "account_id": 64, "public_key": 4100, "host_id": 256, "client_id": 256,
		"subject": 256, "start_id": 128, "url": 4096, "user_code": 64,
	})
	for p, d := range map[string]string{
		"version":     "Request format version, 1 to 1000",
		"request_id":  "Request ID chosen by the keeper",
		"account_id":  "Must equal the account name",
		"public_key":  "age recipient (age1...) the result is encrypted to",
		"host_id":     "Keeper host ID",
		"expires_at":  "Expiry, at most 48 hours from now",
		"client_id":   "Optional OAuth client ID",
		"subject":     "Optional expected subject",
		"start_id":    "The pending start this request answers (required for claude-acp, agy-acp, github-copilot, grok-acp; 409 when it is not the pending start)",
		"url":         "Sign-in link of the program: https, a host, no user info, at most 4096 characters (required for those kinds). Belongs to one sign-in; never logged",
		"user_code":   "Code the user enters at the link, at most 64 printable characters. Never logged",
		"needs_input": "Whether the user's answer (POST .../sign-in/sealed) is needed; false refuses an answer",
	} {
		s.Properties[p].Description = d
	}
	return s
}

// PutSignInStateInput reads a workfort.hive.v1 ReportSignInStateRequest.
type PutSignInStateInput struct {
	Account string `path:"account" doc:"Provider account name"`
	Body    signInStateBody
}

type signInStateBody struct {
	protoBody[hivev1.ReportSignInStateRequest, *hivev1.ReportSignInStateRequest]
}

func (signInStateBody) Schema(huma.Registry) *huma.Schema {
	s := maxLengths(protoSchema(&hivev1.ReportSignInStateRequest{}), map[string]int{"reason": 1024, "request_id": 128, "start_id": 128})
	s.Required = []string{"state"}
	s.Properties["state"].Enum = []any{"sign_in_required", "connected", "failed"}
	for p, d := range map[string]string{
		"state":      "Reported state",
		"connected":  "Whether the keeper has a working sign-in (default false)",
		"reason":     "Reason shown to the user",
		"request_id": "Closes this request (and deletes its delivery) when it is the open one",
		"start_id":   "The start this report is about (claude-acp, agy-acp, github-copilot, grok-acp only): ends that start, also before a request was opened, or closes its request; 409 when the user has started again or the start has expired",
	} {
		s.Properties[p].Description = d
	}
	return s
}

type signInSealedBody struct {
	RequestID string `json:"request_id" doc:"The open request" minLength:"1" maxLength:"128"`
	Sealed    string `json:"sealed" doc:"Standard base64 of a binary age file (at most 64 KiB decoded)" minLength:"1" maxLength:"87384"`
}

// PostSignInSealedInput reads a workfort.hive.v1 SealedSignIn.
type PostSignInSealedInput struct {
	Account string `path:"account" doc:"Provider account name"`
	Body    postSignInSealedBody
}

type postSignInSealedBody struct {
	protoBody[hivev1.SealedSignIn, *hivev1.SealedSignIn]
}

func (postSignInSealedBody) Schema(huma.Registry) *huma.Schema {
	s := maxLengths(requireProps(protoSchema(&hivev1.SealedSignIn{}), "request_id", "sealed"), map[string]int{"request_id": 128, "sealed": 87384})
	s.Properties["request_id"].Description = "The open request"
	s.Properties["sealed"].Description = "Standard base64 of a binary age file (at most 64 KiB decoded)"
	return s
}

type GetSignInSealedOutput struct {
	Status int
	Body   *signInSealedBody
}

type keptSignIn struct {
	Account       string `json:"account" doc:"Provider account name"`
	Kind          string `json:"kind" doc:"Account kind"`
	CredentialRef string `json:"credential_ref" doc:"Bare credential name the keeper stores the sign-in under"`
	BaseURL       string `json:"base_url,omitempty" doc:"Base URL of the account, empty when it has none; the keeper uses it to try an API key before storing it"`
	State         string `json:"state" doc:"sign_in_required, connected, failed or waiting_for_receiver" enum:"sign_in_required,connected,failed,waiting_for_receiver"`
	Connected     bool   `json:"connected" doc:"Whether the keeper has a working sign-in"`
	// A pending start of claude-acp, agy-acp, github-copilot and grok-acp; left out otherwise.
	StartID          string     `json:"start_id,omitempty" doc:"The pending start the keeper answers with PUT .../sign-in/request; left out when none is pending"`
	StartRequestedAt *time.Time `json:"start_requested_at,omitempty" doc:"When the user started the sign-in; left out when none is pending"`
}

type ListSignInsOutput struct {
	Body []keptSignIn
}

type SignInSettingsOutput struct {
	Body struct {
		DefaultKeeper string `json:"default_keeper" doc:"Keeper of new openai-chatgpt accounts that name none (never applied to API key kinds); empty when none is configured"`
		// DefaultLoginKeeper is offered by the app for claude-acp, agy-acp, github-copilot and grok-acp; Hive never fills it in.
		DefaultLoginKeeper string `json:"default_login_keeper" doc:"Keeper the app offers for claude-acp, agy-acp, github-copilot and grok-acp accounts; Hive never fills it in on creation or a kind change; empty when none is configured"`
		// LocalWorkerTeamID lets the app offer a new account to the local workers.
		LocalWorkerTeamID string `json:"local_worker_team_id" doc:"Team that local workers join; empty outside local mode"`
	}
}

// --- converters ---

func signInToResponse(si *domain.AccountSignIn, now time.Time) signInResponse {
	r := signInResponse{State: si.DisplayState(now), Connected: si.Connected, Reason: si.Reason}
	if !si.UpdatedAt.IsZero() {
		t := si.UpdatedAt
		r.UpdatedAt = &t
	}
	if si.PendingStartAt(now) != "" {
		t := si.StartRequestedAt
		r.StartRequestedAt = &t
	}
	if req := si.OpenRequestAt(now); req != nil {
		r.Request = &signInRequestResponse{
			SignInRequestBody: SignInRequestBody{
				Version: req.Version, RequestID: req.RequestID, AccountID: req.AccountID, PublicKey: req.PublicKey,
				HostID: req.HostID, ExpiresAt: req.ExpiresAt, ClientID: req.ClientID, Subject: req.Subject,
				StartID: req.StartID, URL: req.URL, UserCode: req.UserCode,
			},
			CreatedAt: req.CreatedAt,
		}
		if req.StartID != "" {
			ni := req.NeedsInput
			r.Request.NeedsInput = &ni
		}
	}
	return r
}

// --- authz ---

// keeperIdentity returns the caller's canonical name for a keeper call. A
// scoped API key needs account:keep.
func keeperIdentity(ctx context.Context) (string, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return "", fmt.Errorf("%w: missing authenticated identity", domain.ErrPermissionDenied)
	}
	if !hasScopeOrUnscoped(id.Scopes, keepCapability) {
		return "", fmt.Errorf("%w: api key scope excludes %s", domain.ErrPermissionDenied, keepCapability)
	}
	return id.CanonicalName(), nil
}

// keeps reports whether the principal name keeps the sign-in of acct.
func keeps(name string, acct *domain.ProviderAccount) bool {
	return acct.HasSignIn() && acct.Keeper != "" && acct.Keeper == name
}

// authorizeModelKeeper allows the keeper of the account, of any kind that
// has one, to report and read its models and nothing else. Sign-in routes
// keep using authorizeKeeper, which needs an account with a sign-in.
func authorizeModelKeeper(ctx context.Context, store domain.Store, account string) error {
	name, err := keeperIdentity(ctx)
	if err != nil {
		return err
	}
	acct, err := store.GetProviderAccount(ctx, account)
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: not the keeper of account %q", domain.ErrPermissionDenied, account)
	}
	if err != nil {
		return err
	}
	if acct.Keeper == "" || acct.Keeper != name {
		return fmt.Errorf("%w: not the keeper of account %q", domain.ErrPermissionDenied, account)
	}
	return nil
}

// authorizeKeeper allows only the keeper of the account: the caller's
// canonical name must equal the account's keeper. No policy grant is needed
// and none suffices; a scoped API key needs account:keep. An unknown account
// is refused like a foreign one.
func authorizeKeeper(ctx context.Context, store domain.Store, account string) error {
	name, err := keeperIdentity(ctx)
	if err != nil {
		return err
	}
	acct, err := store.GetProviderAccount(ctx, account)
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: not the keeper of account %q", domain.ErrPermissionDenied, account)
	}
	if err != nil {
		return err
	}
	if !keeps(name, acct) {
		return fmt.Errorf("%w: not the keeper of account %q", domain.ErrPermissionDenied, account)
	}
	return nil
}

// authorizeSignInApp allows global agent:manage on an account of the sign-in
// kind.
func authorizeSignInApp(ctx context.Context, store domain.Store, authz *AuthzService, account string) error {
	if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
		return err
	}
	acct, err := store.GetProviderAccount(ctx, account)
	if err != nil {
		return err
	}
	if !acct.HasSignIn() {
		return fmt.Errorf("%w: account %q of kind %q has no sign-in", domain.ErrInvalidSignIn, account, acct.Kind)
	}
	return nil
}

// loadSignIn returns the account's sign-in, deleting an expired delivery.
func loadSignIn(ctx context.Context, store domain.Store, account string, now time.Time) (*domain.AccountSignIn, error) {
	si, err := store.GetAccountSignIn(ctx, account)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.NewAccountSignIn(account), nil
	}
	if err != nil {
		return nil, err
	}
	if si.Delivery == nil || si.DisplayState(now) == domain.SignInStateWaitingForReceiver {
		return si, nil
	}
	return store.UpdateAccountSignIn(ctx, account, func(s *domain.AccountSignIn) error {
		s.ExpireDelivery(now)
		return nil
	})
}

// --- routes ---

func registerSignInRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Catalog"}

	huma.Register(api, huma.Operation{
		OperationID: "list-sign-ins",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/sign-ins",
		Summary:     "List the accounts the caller keeps (keeper)",
		Description: "The accounts whose keeper is the caller, ordered by name; empty for anyone else. No policy grant is " +
			"needed, and a scoped API key needs account:keep. Deleted and reassigned accounts drop off the list; any " +
			"failure is an error, never a shorter list.",
		Tags: tags,
	}, func(ctx context.Context, _ *struct{}) (*ListSignInsOutput, error) {
		name, err := keeperIdentity(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		all, err := store.ListProviderAccounts(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		now := signInNow()
		out := []keptSignIn{}
		for _, a := range all {
			if !keeps(name, a) {
				continue
			}
			si, err := loadSignIn(ctx, store, a.Name, now)
			if errors.Is(err, domain.ErrNotFound) {
				continue // Deleted since the list was read.
			}
			if err != nil {
				return nil, mapDomainErr(err)
			}
			k := keptSignIn{Account: a.Name, Kind: a.Kind, CredentialRef: a.CredentialRef, BaseURL: a.BaseURL,
				State: si.DisplayState(now), Connected: si.Connected}
			if id := si.PendingStartAt(now); id != "" && a.SignInStartedByUser() {
				t := si.StartRequestedAt
				k.StartID, k.StartRequestedAt = id, &t
			}
			out = append(out, k)
		}
		return &ListSignInsOutput{Body: out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-sign-in-settings",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/sign-in-settings",
		Summary:     "Get the sign-in settings of this installation",
		Description: "Tells the app whether a new subscription account can be signed in without naming a keeper, and which team the local workers are in. Requires global agent:manage.",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*SignInSettingsOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		keepers, err := store.GetKeeperSettings(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &SignInSettingsOutput{}
		out.Body.DefaultKeeper = keepers.DefaultKeeper
		out.Body.DefaultLoginKeeper = keepers.DefaultLoginKeeper
		if authz.localWorkers != nil {
			out.Body.LocalWorkerTeamID = authz.localWorkers.WorkerTeamID
		}
		return out, nil
	})

	base := "/v1/catalog/accounts/{account}/sign-in"

	huma.Register(api, huma.Operation{
		OperationID: "get-account-sign-in",
		Method:      http.MethodGet,
		Path:        base,
		Summary:     "Get the sign-in state of an account",
		Description: "State, connected, reason and the open request (null when none is open). " +
			"waiting_for_receiver means a delivery waits for the keeper: it is not connected. Requires global agent:manage.",
		Tags: tags,
	}, func(ctx context.Context, input *AccountPathInput) (*SignInOutput, error) {
		if err := authorizeSignInApp(ctx, store, authz, input.Account); err != nil {
			return nil, mapDomainErr(err)
		}
		now := signInNow()
		si, err := loadSignIn(ctx, store, input.Account, now)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &SignInOutput{Body: signInToResponse(si, now)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "start-account-sign-in",
		Method:      http.MethodPost,
		Path:        base + "/start",
		Summary:     "Start the sign-in of a program account (app)",
		Description: "For claude-acp, agy-acp, github-copilot and grok-acp accounts with a keeper (422 for others). The link exists only " +
			"while the keeper's program runs, so the user's click starts it: this stores a new random start_id and the time, " +
			"and drops an open request and an uncollected delivery, so an old link is never shown. State, connected and " +
			"reason stay. A start expires after 5 minutes without a request. Requires global agent:manage.",
		Tags: tags,
	}, func(ctx context.Context, input *AccountPathInput) (*SignInOutput, error) {
		if err := authorizeSignInApp(ctx, store, authz, input.Account); err != nil {
			return nil, mapDomainErr(err)
		}
		acct, err := store.GetProviderAccount(ctx, input.Account)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if !acct.SignInStartedByUser() {
			return nil, mapDomainErr(fmt.Errorf("%w: the sign-in of kind %q is not started by the user", domain.ErrInvalidSignIn, acct.Kind))
		}
		now := signInNow()
		si, err := store.UpdateAccountSignIn(ctx, input.Account, func(s *domain.AccountSignIn) error {
			return s.Start(now)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &SignInOutput{Body: signInToResponse(si, now)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-account-sign-in-request",
		Method:      http.MethodPut,
		Path:        base + "/request",
		Summary:     "Open or replace the sign-in request (keeper)",
		Description: "Only the account's keeper. Replacing the request drops an uncollected delivery. " +
			"account_id must equal the account name; expires_at is at most 48 hours away. " +
			"For claude-acp, agy-acp, github-copilot and grok-acp the request answers the pending start: start_id and url are required " +
			"(409 when start_id is not the pending start), user_code and needs_input are optional, expires_at is at most 1 hour " +
			"away, and opening the request uses the start up. Sending the same request again for the same start_id succeeds. " +
			"For other kinds start_id, url, user_code and needs_input are refused (422).",
		Tags: tags,
	}, func(ctx context.Context, input *PutSignInRequestInput) (*SignInOutput, error) {
		if err := authorizeKeeper(ctx, store, input.Account); err != nil {
			return nil, mapDomainErr(err)
		}
		acct, err := store.GetProviderAccount(ctx, input.Account)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		now := signInNow()
		b := input.Body.Message()
		if err := bodyRange("version", int64(b.GetVersion()), 1, 1000); err != nil {
			return nil, err
		}
		if b.GetExpiresAt() == nil {
			return nil, bodyRequired("expires_at")
		}
		if !acct.SignInStartedByUser() && b.NeedsInput != nil {
			return nil, mapDomainErr(fmt.Errorf("%w: needs_input is only for the kinds that sign in with their own program", domain.ErrInvalidSignIn))
		}
		si, err := store.UpdateAccountSignIn(ctx, input.Account, func(s *domain.AccountSignIn) error {
			return s.OpenRequest(domain.SignInRequest{
				Version: int(b.GetVersion()), RequestID: b.GetRequestId(), AccountID: b.GetAccountId(), PublicKey: b.GetPublicKey(),
				HostID: b.GetHostId(), ExpiresAt: b.GetExpiresAt().AsTime(), ClientID: b.GetClientId(), Subject: b.GetSubject(),
				StartID: b.GetStartId(), URL: b.GetUrl(), UserCode: b.GetUserCode(), NeedsInput: b.GetNeedsInput(),
			}, now, acct.SignInStartedByUser())
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &SignInOutput{Body: signInToResponse(si, now)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-account-sign-in-sealed",
		Method:      http.MethodGet,
		Path:        base + "/sealed",
		Summary:     "Collect the encrypted sign-in result (keeper)",
		Description: "Only the account's keeper. Returns 204 when nothing is waiting. Reading does not delete: " +
			"report the state with the request_id to close the request.",
		Tags: tags,
		Responses: map[string]*huma.Response{
			"204": {Description: "Nothing is waiting"},
		},
	}, func(ctx context.Context, input *AccountPathInput) (*GetSignInSealedOutput, error) {
		if err := authorizeKeeper(ctx, store, input.Account); err != nil {
			return nil, mapDomainErr(err)
		}
		si, err := loadSignIn(ctx, store, input.Account, signInNow())
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if si.Delivery == nil {
			return &GetSignInSealedOutput{Status: http.StatusNoContent}, nil
		}
		return &GetSignInSealedOutput{Status: http.StatusOK,
			Body: &signInSealedBody{RequestID: si.Delivery.RequestID, Sealed: si.Delivery.Sealed}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-account-sign-in-state",
		Method:      http.MethodPut,
		Path:        base + "/state",
		Summary:     "Report the sign-in state (keeper)",
		Description: "Only the account's keeper. With the open request's request_id, closes the request and deletes " +
			"its encrypted data; a report for an older request leaves a newer one alone. connected stays as reported: " +
			"it is true while the keeper has a working sign-in, also when a new attempt fails. " +
			"For claude-acp, agy-acp, github-copilot and grok-acp, start_id names the start the report is about: it ends that start, " +
			"also when the program failed before a request was opened, or closes the request that answered it. 409, with " +
			"nothing changed, when the user has started again or the start has expired. Other kinds refuse start_id (422). " +
			"A report with neither ID only updates the state and leaves a pending start and an open request alone.",
		Tags: tags,
	}, func(ctx context.Context, input *PutSignInStateInput) (*SignInOutput, error) {
		if err := authorizeKeeper(ctx, store, input.Account); err != nil {
			return nil, mapDomainErr(err)
		}
		now := signInNow()
		b := input.Body.Message()
		if b.GetStartId() != "" {
			acct, err := store.GetProviderAccount(ctx, input.Account)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			if !acct.SignInStartedByUser() {
				return nil, mapDomainErr(fmt.Errorf("%w: start_id is only for the kinds that sign in with their own program", domain.ErrInvalidSignIn))
			}
		}
		si, err := store.UpdateAccountSignIn(ctx, input.Account, func(s *domain.AccountSignIn) error {
			return s.Report(domain.SignInReport{State: b.GetState(), Connected: b.GetConnected(), Reason: b.GetReason(),
				RequestID: b.GetRequestId(), StartID: b.GetStartId()}, now)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &SignInOutput{Body: signInToResponse(si, now)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "post-account-sign-in-sealed",
		Method:        http.MethodPost,
		Path:          base + "/sealed",
		Summary:       "Deliver the encrypted sign-in result (app)",
		DefaultStatus: http.StatusAccepted,
		Description: "Requires global agent:manage. sealed is standard base64 of a binary age file encrypted to the " +
			"request's public key, at most 64 KiB; Hive checks the base64 only. 409 when request_id is not the open " +
			"request, has expired, already has a delivery waiting, or (program kinds) has needs_input false. An uncollected delivery is deleted after 10 minutes.",
		Tags: tags,
	}, func(ctx context.Context, input *PostSignInSealedInput) (*SignInOutput, error) {
		if err := authorizeSignInApp(ctx, store, authz, input.Account); err != nil {
			return nil, mapDomainErr(err)
		}
		now := signInNow()
		si, err := store.UpdateAccountSignIn(ctx, input.Account, func(s *domain.AccountSignIn) error {
			return s.Deliver(input.Body.Message().GetRequestId(), input.Body.Message().GetSealed(), now)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &SignInOutput{Body: signInToResponse(si, now)}, nil
	})
}
