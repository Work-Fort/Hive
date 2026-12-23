// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ErrInvalidToolAccount is returned when a tool account or grant is malformed.
var ErrInvalidToolAccount = errors.New("invalid tool account")

// ToolCredentialSourceFile is the only credential source kind today: a file
// that the runtime mounts read-only (for example a JSON config). A runtime
// whose file is missing must fail the tool closed.
const ToolCredentialSourceFile = "file"

// ToolAccountIDPrefix starts every tool account ID ("tac_" + 16 hex).
const ToolAccountIDPrefix = "tac_"

// ToolAccount is one set of credentials for one tool. It is a separate
// namespace from model accounts: profiles, model selection and auto-switch
// never see it. Hive stores only an opaque reference to the credential,
// never the secret.
type ToolAccount struct {
	// ID is stable and never reused; usage records key on it.
	ID string
	// Tool is the tool ID, a slug such as "web-search.brave".
	Tool string
	// Name is a unique slug for people.
	Name        string
	Description string
	Credential  ToolCredentialSource
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ToolCredentialSource says where a runtime finds a tool credential.
type ToolCredentialSource struct {
	// Kind is how Ref is resolved; only ToolCredentialSourceFile today.
	Kind string
	// Ref is a bare credential name the runtime resolves.
	Ref string
}

// ToolGrant gives one agent (a lead or a worker identity) a tool account.
// Agents without a grant get no binding.
type ToolGrant struct {
	ToolAccountID string
	AgentID       string
	GrantedBy     string
	GrantedAt     time.Time
}

// ToolBinding is what a granted agent is given for one tool account.
type ToolBinding struct {
	Tool             string
	ToolAccountID    string
	CredentialSource ToolCredentialSource
}

// ToolCredentialSourceFromProto converts the workfort.hive.v1 form; nil gives
// the zero source, which Validate refuses.
func ToolCredentialSourceFromProto(p *hivev1.ToolCredentialSource) ToolCredentialSource {
	return ToolCredentialSource{Kind: p.GetKind(), Ref: p.GetRef()}
}

// Proto returns the workfort.hive.v1 ToolCredentialSource.
func (c ToolCredentialSource) Proto() *hivev1.ToolCredentialSource {
	return &hivev1.ToolCredentialSource{Kind: c.Kind, Ref: c.Ref}
}

// Proto returns the workfort.hive.v1 ToolAccount.
func (a *ToolAccount) Proto() *hivev1.ToolAccount {
	return &hivev1.ToolAccount{
		Id: a.ID, Tool: a.Tool, Name: a.Name, Description: a.Description,
		CredentialSource: a.Credential.Proto(),
		CreatedAt:        timestamppb.New(a.CreatedAt), UpdatedAt: timestamppb.New(a.UpdatedAt),
	}
}

// Proto returns the workfort.hive.v1 ToolGrant.
func (g *ToolGrant) Proto() *hivev1.ToolGrant {
	return &hivev1.ToolGrant{ToolAccountId: g.ToolAccountID, AgentId: g.AgentID, GrantedBy: g.GrantedBy, GrantedAt: timestamppb.New(g.GrantedAt)}
}

// Proto returns the workfort.hive.v1 ToolBinding.
func (b ToolBinding) Proto() *hivev1.ToolBinding {
	return &hivev1.ToolBinding{Tool: b.Tool, ToolAccountId: b.ToolAccountID, CredentialSource: b.CredentialSource.Proto()}
}

// ToolBindingsProto converts bindings; nil when there are none.
func ToolBindingsProto(bindings []ToolBinding) []*hivev1.ToolBinding {
	if len(bindings) == 0 {
		return nil
	}
	out := make([]*hivev1.ToolBinding, len(bindings))
	for i, b := range bindings {
		out[i] = b.Proto()
	}
	return out
}

// ToolAccountStore persists tool accounts and their grants.
type ToolAccountStore interface {
	// CreateToolAccount stores a. It returns ErrAlreadyExists when the ID or
	// name is taken.
	CreateToolAccount(ctx context.Context, a *ToolAccount) error
	// GetToolAccount returns ErrNotFound when there is no such ID.
	GetToolAccount(ctx context.Context, id string) (*ToolAccount, error)
	// ListToolAccounts returns all tool accounts ordered by name.
	ListToolAccounts(ctx context.Context) ([]*ToolAccount, error)
	// UpdateToolAccount saves name, description and credential of a.ID; tool
	// and ID never change.
	UpdateToolAccount(ctx context.Context, a *ToolAccount) error
	// DeleteToolAccount deletes the account and its grants.
	DeleteToolAccount(ctx context.Context, id string) error
	// PutToolGrant grants the account to the agent. Granting again keeps
	// the first grant. It returns ErrNotFound without the account or agent.
	PutToolGrant(ctx context.Context, g *ToolGrant) error
	// DeleteToolGrant revokes a grant; ErrNotFound when there was none.
	DeleteToolGrant(ctx context.Context, toolAccountID, agentID string) error
	// ListToolGrants lists the grants of an account ("" for all), or of an
	// agent ("" for all), ordered by account, then agent.
	ListToolGrants(ctx context.Context, toolAccountID, agentID string) ([]*ToolGrant, error)
	// ListToolBindings returns the bindings of the agent's grants, ordered
	// by tool, then account ID. None for an agent without grants.
	ListToolBindings(ctx context.Context, agentID string) ([]ToolBinding, error)
}

var (
	toolAccountIDRe = regexp.MustCompile(`^tac_[0-9a-f]{16}$`)
	// Prefixes of common API keys and Hive's own keys: a ref that starts
	// with one is a secret pasted in the wrong field.
	secretPrefixes = []string{"sk-", "sk_", "sfk_", "flk_", "hvk_", "ghp_", "gho_", "ghs_", "github_pat_", "xoxb-", "xoxp-", "glpat-"}
)

// ValidToolAccountID reports whether id has the form of a tool account ID.
func ValidToolAccountID(id string) bool { return toolAccountIDRe.MatchString(id) }

// Normalize validates a and brings it into its stored form. Errors name the
// field but never repeat the credential ref, which may be a secret pasted by
// mistake.
func (a *ToolAccount) Normalize() error {
	if !ValidToolAccountID(a.ID) {
		return fmt.Errorf("%w: id must be %q followed by 16 hexadecimal characters", ErrInvalidToolAccount, ToolAccountIDPrefix)
	}
	if len(a.Tool) > 64 || !slugRe.MatchString(a.Tool) {
		return fmt.Errorf("%w: tool must be at most 64 characters and match %s", ErrInvalidToolAccount, slugRe)
	}
	if len(a.Name) > 64 || !slugRe.MatchString(a.Name) {
		return fmt.Errorf("%w: name must be at most 64 characters and match %s", ErrInvalidToolAccount, slugRe)
	}
	if len(a.Description) > 2048 || hasControl(strings.ReplaceAll(a.Description, "\n", " ")) {
		return fmt.Errorf("%w: description is longer than 2048 bytes or has control characters", ErrInvalidToolAccount)
	}
	return a.Credential.Validate()
}

// Validate checks the source without repeating the ref in errors.
func (c ToolCredentialSource) Validate() error {
	if c.Kind != ToolCredentialSourceFile {
		return fmt.Errorf("%w: credential_source.kind must be %q", ErrInvalidToolAccount, ToolCredentialSourceFile)
	}
	if len(c.Ref) > 128 || !slugRe.MatchString(c.Ref) {
		return fmt.Errorf("%w: credential_source.ref must be a bare credential name of at most 128 characters matching %s", ErrInvalidToolAccount, slugRe)
	}
	for _, p := range secretPrefixes {
		if strings.HasPrefix(c.Ref, p) {
			return fmt.Errorf("%w: credential_source.ref looks like a secret; give the name of the credential, never its value", ErrInvalidToolAccount)
		}
	}
	return nil
}
