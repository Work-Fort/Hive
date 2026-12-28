// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/signins_test.go.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

const testAgeKey = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"

func openSignIn(t *testing.T, s *Store, account, requestID string, now time.Time) {
	t.Helper()
	_, err := s.UpdateAccountSignIn(context.Background(), account, func(si *domain.AccountSignIn) error {
		return si.OpenRequest(domain.SignInRequest{Version: 1, RequestID: requestID, AccountID: account,
			PublicKey: testAgeKey, HostID: "urn:uuid:h", ExpiresAt: now.Add(time.Hour)}, now, false)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func deliverSignIn(t *testing.T, s *Store, account, requestID string, now time.Time) {
	t.Helper()
	_, err := s.UpdateAccountSignIn(context.Background(), account, func(si *domain.AccountSignIn) error {
		return si.Deliver(requestID, "c2VhbGVk", now)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAccountSignInStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	acct := &domain.ProviderAccount{Name: "gpt", Kind: domain.AccountKindOpenAIChatGPT, CredentialRef: "gpt", Keeper: "keeper-1"}
	if err := s.CreateProviderAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetProviderAccount(ctx, "gpt"); err != nil || got.Keeper != "keeper-1" {
		t.Fatalf("get account = %+v, %v", got, err)
	}
	if _, err := s.GetAccountSignIn(ctx, "gpt"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get missing sign-in err = %v", err)
	}
	if _, err := s.UpdateAccountSignIn(ctx, "nope", func(*domain.AccountSignIn) error { return nil }); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("update sign-in of missing account err = %v", err)
	}

	openSignIn(t, s, "gpt", "r1", now)
	deliverSignIn(t, s, "gpt", "r1", now)
	si, err := s.GetAccountSignIn(ctx, "gpt")
	if err != nil {
		t.Fatal(err)
	}
	if si.Request == nil || si.Request.RequestID != "r1" || si.Request.PublicKey != testAgeKey || !si.Request.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("request = %+v", si.Request)
	}
	if si.Delivery == nil || si.Delivery.Sealed != "c2VhbGVk" || si.Delivery.RequestID != "r1" || !si.Delivery.DeliveredAt.Equal(now) {
		t.Fatalf("delivery = %+v", si.Delivery)
	}
	if si.State != domain.SignInStateSignInRequired || si.DisplayState(now) != domain.SignInStateWaitingForReceiver {
		t.Fatalf("state = %q / %q", si.State, si.DisplayState(now))
	}
	if got, err := s.ListSignInDeliveryAccounts(ctx); err != nil || !slices.Equal(got, []string{"gpt"}) {
		t.Fatalf("delivery accounts = %v, %v", got, err)
	}

	// An error from fn saves nothing.
	boom := errors.New("boom")
	if _, err := s.UpdateAccountSignIn(ctx, "gpt", func(si *domain.AccountSignIn) error {
		si.Delivery = nil
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("aborted update err = %v", err)
	}
	if si, _ := s.GetAccountSignIn(ctx, "gpt"); si.Delivery == nil {
		t.Fatal("aborted update was saved")
	}

	// The report closes the request and deletes the encrypted data.
	if _, err := s.UpdateAccountSignIn(ctx, "gpt", func(si *domain.AccountSignIn) error {
		return si.Report(domain.SignInReport{State: domain.SignInStateConnected, Connected: true, RequestID: "r1"}, now)
	}); err != nil {
		t.Fatal(err)
	}
	si, _ = s.GetAccountSignIn(ctx, "gpt")
	if si.Request != nil || si.Delivery != nil || si.State != domain.SignInStateConnected || !si.Connected {
		t.Fatalf("after report = %+v", si)
	}
	if got, _ := s.ListSignInDeliveryAccounts(ctx); len(got) != 0 {
		t.Fatalf("delivery accounts after report = %v", got)
	}

	// Other changes keep the sign-in; a new keeper or kind deletes it.
	acct.Description = "team plan"
	if err := s.UpdateProviderAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAccountSignIn(ctx, "gpt"); err != nil {
		t.Fatalf("sign-in after description change: %v", err)
	}
	acct.Keeper = "keeper-2"
	if err := s.UpdateProviderAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAccountSignIn(ctx, "gpt"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("sign-in after keeper change err = %v", err)
	}
	openSignIn(t, s, "gpt", "r2", now)
	acct.Kind, acct.Keeper = domain.AccountKindAnthropicAPI, ""
	if err := s.UpdateProviderAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAccountSignIn(ctx, "gpt"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("sign-in after kind change err = %v", err)
	}
	if err := s.UpdateProviderAccount(ctx, &domain.ProviderAccount{Name: "nope", Kind: domain.AccountKindAnthropicAPI}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("update missing account err = %v", err)
	}

	// Deleting the account deletes its sign-in.
	acct.Kind, acct.Keeper = domain.AccountKindOpenAIChatGPT, "keeper-1"
	if err := s.UpdateProviderAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	openSignIn(t, s, "gpt", "r3", now)
	deliverSignIn(t, s, "gpt", "r3", now)
	if err := s.DeleteProviderAccount(ctx, "gpt"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM account_sign_ins").Scan(&n); err != nil || n != 0 {
		t.Fatalf("sign-in rows after account deletion = %d, %v", n, err)
	}
}

func TestAccountSignIn_MigrationDownUp(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if err := s.CreateProviderAccount(ctx, &domain.ProviderAccount{Name: "gpt", Kind: domain.AccountKindOpenAIChatGPT,
		CredentialRef: "gpt", Keeper: "keeper-1"}); err != nil {
		t.Fatal(err)
	}
	openSignIn(t, s, "gpt", "r1", time.Now().UTC())
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 26); err != nil {
		t.Fatalf("migrate down to 26: %v", err)
	}
	if _, err := s.db.Exec("SELECT keeper FROM provider_accounts"); err == nil {
		t.Fatal("keeper column survived the down migration")
	}
	if _, err := s.db.Exec("SELECT account FROM account_sign_ins"); err == nil {
		t.Fatal("account_sign_ins survived the down migration")
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	if a, err := s.GetProviderAccount(ctx, "gpt"); err != nil || a.Keeper != "" {
		t.Fatalf("account after down/up = %+v, %v", a, err)
	}
}
