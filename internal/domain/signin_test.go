// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const signInTestKey = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"

func signInRequest(id string, now time.Time) SignInRequest {
	return SignInRequest{Version: 1, RequestID: id, AccountID: "gpt", PublicKey: signInTestKey,
		HostID: "urn:uuid:host", ExpiresAt: now.Add(24 * time.Hour)}
}

func TestValidateSignInRequest(t *testing.T) {
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	ok := signInRequest("r1", now)
	if err := ValidateSignInRequest("gpt", &ok, now); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*SignInRequest){
		"version":         func(r *SignInRequest) { r.Version = 0 },
		"request_id":      func(r *SignInRequest) { r.RequestID = "has space" },
		"account_id":      func(r *SignInRequest) { r.AccountID = "other" },
		"public_key":      func(r *SignInRequest) { r.PublicKey = "ssh-ed25519 AAAA" },
		"public_key case": func(r *SignInRequest) { r.PublicKey = strings.ToUpper(signInTestKey) },
		"public_key long": func(r *SignInRequest) { r.PublicKey = "age1" + strings.Repeat("q", 5000) },
		"host_id":         func(r *SignInRequest) { r.HostID = "" },
		"client_id":       func(r *SignInRequest) { r.ClientID = "a b" },
		"subject":         func(r *SignInRequest) { r.Subject = strings.Repeat("s", 300) },
		"expired":         func(r *SignInRequest) { r.ExpiresAt = now },
		"over 48 hours":   func(r *SignInRequest) { r.ExpiresAt = now.Add(48*time.Hour + time.Second) },
	} {
		r := signInRequest("r1", now)
		mutate(&r)
		if err := ValidateSignInRequest("gpt", &r, now); !errors.Is(err, ErrInvalidSignIn) {
			t.Errorf("%s: err = %v, want ErrInvalidSignIn", name, err)
		}
	}
	r := signInRequest("r1", now)
	r.ExpiresAt = now.Add(48 * time.Hour)
	r.ClientID, r.Subject = "app_123", "user-abc"
	if err := ValidateSignInRequest("gpt", &r, now); err != nil {
		t.Errorf("48 hours exactly: %v", err)
	}
}

func TestAccountSignIn_Flow(t *testing.T) {
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	s := NewAccountSignIn("gpt")
	if s.DisplayState(now) != SignInStateSignInRequired || s.OpenRequestAt(now) != nil {
		t.Fatalf("new sign-in = %+v", s)
	}
	if err := s.Deliver("r1", "c2VhbGVk", now); !errors.Is(err, ErrSignInConflict) {
		t.Fatalf("deliver without request err = %v", err)
	}
	if err := s.OpenRequest(signInRequest("r1", now), now, false); err != nil {
		t.Fatal(err)
	}

	// Wrong request ID and bad content.
	if err := s.Deliver("r0", "c2VhbGVk", now); !errors.Is(err, ErrSignInConflict) {
		t.Fatalf("wrong request_id err = %v", err)
	}
	for _, bad := range []string{"", "not base64!", "c2VhbGVk\n", strings.Repeat("A", 87384), "c2Vh\r\nbGVk"} {
		if err := s.Deliver("r1", bad, now); !errors.Is(err, ErrInvalidSignIn) {
			t.Errorf("sealed %.20q err = %v", bad, err)
		}
	}
	if err := s.Deliver("r1", strings.Repeat("A", 87384-4)+"AA==", now); err != nil {
		t.Fatalf("64 KiB delivery: %v", err)
	}
	// Repeated delivery while one waits.
	if err := s.Deliver("r1", "c2VhbGVk", now.Add(time.Minute)); !errors.Is(err, ErrSignInConflict) {
		t.Fatalf("repeated delivery err = %v", err)
	}
	if s.DisplayState(now) != SignInStateWaitingForReceiver || s.State != SignInStateSignInRequired {
		t.Fatalf("state after delivery = %q / %q", s.DisplayState(now), s.State)
	}

	// After 10 minutes the delivery expires and the same request works again.
	later := now.Add(SignInDeliveryTTL)
	if s.DisplayState(later) != SignInStateSignInRequired {
		t.Fatalf("state after expiry = %q", s.DisplayState(later))
	}
	if !s.ExpireDelivery(later) || s.Delivery != nil {
		t.Fatal("delivery not expired")
	}
	if err := s.Deliver("r1", "c2VhbGVk", later); err != nil {
		t.Fatalf("retry after expiry: %v", err)
	}

	// Replacing the request drops the delivery.
	if err := s.OpenRequest(signInRequest("r2", later), later, false); err != nil {
		t.Fatal(err)
	}
	if s.Delivery != nil {
		t.Fatal("replacing the request kept the delivery")
	}
	if err := s.Deliver("r1", "c2VhbGVk", later); !errors.Is(err, ErrSignInConflict) {
		t.Fatalf("delivery for the replaced request err = %v", err)
	}
	if err := s.Deliver("r2", "c2VhbGVk", later); err != nil {
		t.Fatal(err)
	}

	// A late report for the old request leaves the new one alone.
	if err := s.Report(SignInReport{State: SignInStateFailed, Reason: "old", RequestID: "r1"}, later); err != nil {
		t.Fatal(err)
	}
	if s.Request == nil || s.Request.RequestID != "r2" || s.Delivery == nil {
		t.Fatalf("late report touched the new request: %+v", s)
	}

	// The report for the open request closes it and deletes the delivery.
	if err := s.Report(SignInReport{State: SignInStateConnected, Connected: true, RequestID: "r2"}, later); err != nil {
		t.Fatal(err)
	}
	if s.Request != nil || s.Delivery != nil || s.DisplayState(later) != SignInStateConnected || !s.Connected {
		t.Fatalf("after report = %+v", s)
	}

	// A failed second sign-in keeps connected.
	if err := s.OpenRequest(signInRequest("r3", later), later, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Report(SignInReport{State: SignInStateFailed, Connected: true, Reason: "other ChatGPT account", RequestID: "r3"}, later); err != nil {
		t.Fatal(err)
	}
	if s.State != SignInStateFailed || !s.Connected || s.Reason != "other ChatGPT account" || s.Request != nil {
		t.Fatalf("after failed sign-in = %+v", s)
	}

	// Expired requests take no delivery.
	if err := s.OpenRequest(signInRequest("r4", later), later, false); err != nil {
		t.Fatal(err)
	}
	expired := later.Add(24 * time.Hour)
	if s.OpenRequestAt(expired) != nil {
		t.Fatal("expired request is open")
	}
	if err := s.Deliver("r4", "c2VhbGVk", expired); !errors.Is(err, ErrSignInConflict) {
		t.Fatalf("delivery for an expired request err = %v", err)
	}

	for _, bad := range []SignInReport{
		{State: SignInStateWaitingForReceiver},
		{State: "bogus"},
		{State: SignInStateFailed, Reason: strings.Repeat("r", SignInMaxReasonLen+1)},
		{State: SignInStateFailed, RequestID: "bad id"},
	} {
		if err := s.Report(bad, later); !errors.Is(err, ErrInvalidSignIn) {
			t.Errorf("report %+v err = %v", bad.State, err)
		}
	}
}

func TestValidateProviderAccount_Keeper(t *testing.T) {
	a := &ProviderAccount{Name: "gpt", Kind: AccountKindOpenAIChatGPT, CredentialRef: "gpt", Keeper: "adjutant-keeper"}
	if err := ValidateProviderAccount(a); err != nil {
		t.Fatal(err)
	}
	a.Keeper = "has space"
	if err := ValidateProviderAccount(a); !errors.Is(err, ErrInvalidProfile) {
		t.Fatalf("bad keeper err = %v", err)
	}
	b := &ProviderAccount{Name: "c", Kind: AccountKindClaudeACP, CredentialRef: "c", Keeper: "adjutant-keeper"}
	if err := ValidateProviderAccount(b); err != nil {
		t.Fatalf("keeper on claude-acp err = %v", err)
	}
	b = &ProviderAccount{Name: "c", Kind: AccountKindOpenAICompatible, CredentialRef: "c", Keeper: "adjutant-keeper"}
	if err := ValidateProviderAccount(b); !errors.Is(err, ErrInvalidProfile) {
		t.Fatalf("keeper on another kind err = %v", err)
	}
}
