// SPDX-License-Identifier: Apache-2.0
package domain

// LocalMode holds the settings that a local-mode seed leaves in the database.
// Its presence also marks the database as initialized.
type LocalMode struct {
	Issuer   string
	JWKSURL  string
	Audience string
	// HumanSub is the OIDC sub of the local user.
	HumanSub string
	// WorkerPrefix starts the name of every local worker.
	WorkerPrefix string
	// WorkerTeamID is the team that new local workers join.
	WorkerTeamID string
}

// LocalSeed is everything that importing a local-mode seed creates.
type LocalSeed struct {
	LocalMode
	Team   *Team
	Agents []*Agent
	Rules  []PolicyRule
	Keys   []*APIKey
}

// GrantChange changes what one principal may do. It cannot create, activate or
// remove an API key.
type GrantChange struct {
	// KeyScopes maps the IDs of active API keys to their new scopes.
	KeyScopes map[string][]string
	// UpdateRule replaces the policy rule with its ID; nil changes none.
	UpdateRule *PolicyRule
	// CreateRule is a new policy rule; nil adds none.
	CreateRule *PolicyRule
}

// Empty reports whether c, which may be nil, changes nothing.
func (c *GrantChange) Empty() bool {
	return c == nil || len(c.KeyScopes) == 0 && c.UpdateRule == nil && c.CreateRule == nil
}
