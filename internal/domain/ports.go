// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"io"
	"time"
)

// TeamStore persists teams, their members and the team directory. Every
// mutation that changes the directory (including agent create, delete, rename
// and team reassignment in AgentStore) bumps its revision in the same
// transaction. Soft-deleted teams are invisible to every read.
type TeamStore interface {
	// CreateTeam normalizes t (see Team.Normalize) and stores it. Names and
	// slugs of deleted teams stay reserved and return ErrAlreadyExists. It sets
	// the team's place in the creation history.
	CreateTeam(ctx context.Context, t *Team) error
	GetTeam(ctx context.Context, id string) (*Team, error)
	ListTeams(ctx context.Context) ([]*Team, error)
	UpdateTeam(ctx context.Context, id string, u TeamUpdate) error
	// DeleteTeam tombstones the team: it clears the Sharkfin handle and
	// removes its members, default profile, base prompts and memory. Returns ErrHasDependencies
	// while the team still has agents or tasks.
	DeleteTeam(ctx context.Context, id string, actor Actor) error
	LookupTeamByName(ctx context.Context, name string) (*Team, error)

	// ListTeamMembers returns the effective members ordered by kind, then
	// principal: explicit rows plus agents whose primary team is teamID.
	ListTeamMembers(ctx context.Context, teamID string) ([]TeamMember, error)
	// ListTeamMemberships returns the effective memberships of one principal
	// (an agent ID or OIDC sub) in live teams, ordered by team ID.
	ListTeamMemberships(ctx context.Context, kind MemberKind, principal string) ([]TeamMember, error)
	// UpsertTeamMember creates or replaces an explicit member. Agent
	// principals must be the ID of an existing agent, else ErrNotFound.
	UpsertTeamMember(ctx context.Context, m *TeamMember) error
	// RemoveTeamMember deletes an explicit member, or returns ErrNotFound.
	RemoveTeamMember(ctx context.Context, teamID string, kind MemberKind, principal string) error
	// GetTeamDirectory returns a consistent snapshot ordered by slug.
	GetTeamDirectory(ctx context.Context) (*TeamDirectory, error)
	// GetTeamCreationCheckpoint returns the creation history at number seq, also
	// when that team was deleted; 0 is the start, before any team. It returns
	// ErrNotFound when no team has that number yet.
	GetTeamCreationCheckpoint(ctx context.Context, seq int64) (*TeamCreationCheckpoint, error)
}

// RoleStore persists role metadata and handles inheritance queries.
type RoleStore interface {
	CreateRole(ctx context.Context, r *Role) error
	GetRole(ctx context.Context, id string) (*Role, error)
	ListRoles(ctx context.Context, parentID string) ([]*Role, error)
	UpdateRole(ctx context.Context, id, name, parentID string) error
	// SetRoleOwner moves a role to a team; "" removes the owner. The parent
	// and child rules of CheckRoleOwnership apply.
	SetRoleOwner(ctx context.Context, id, ownerTeamID string) error
	// SetRoleLock sets the lock mode (domain.RoleLock*).
	SetRoleLock(ctx context.Context, id, mode string) error
	DeleteRole(ctx context.Context, id string, actor Actor) error

	// GetRoleChain returns the inheritance chain from the given role
	// to the root, up to maxDepth levels. The result is ordered
	// leaf-to-root (index 0 = the given role).
	GetRoleChain(ctx context.Context, roleID string, maxDepth int) ([]*Role, error)
	LookupRoleByName(ctx context.Context, name string) (*Role, error)
	// MarkRoleBuiltin flags a role as built-in at the given bundle version.
	MarkRoleBuiltin(ctx context.Context, id string, version int) error
	// ListRoleHolders maps each role name to the names of the agents that
	// hold it directly, sorted. Roles without holders are absent.
	ListRoleHolders(ctx context.Context) (map[string][]string, error)
}

// AgentStore persists agent metadata and role assignments.
type AgentStore interface {
	CreateAgent(ctx context.Context, a *Agent) error
	GetAgent(ctx context.Context, id string) (*Agent, error)
	ListAgents(ctx context.Context, teamID string) ([]*Agent, error)
	UpdateAgent(ctx context.Context, a *Agent) error
	DeleteAgent(ctx context.Context, id string, actor Actor) error
	// IsRestrictedAgentID reports whether the last agent with this ID was
	// deleted while its primary team didn't have OrgMemoryFull. Its credentials
	// may still work, so a new agent with the ID must not get organization
	// memory unnoticed. False again once such an agent was created.
	IsRestrictedAgentID(ctx context.Context, id string) (bool, error)

	// SetAgentAccess saves the agent's access state with who set it and why. When
	// that disables an active agent, the same transaction invalidates its handoff
	// and writer proofs. The switch stays as it is.
	SetAgentAccess(ctx context.Context, agentID string, access AgentAccess) error
	// AgentAccessDenied reports whether id is an agent whose access is not
	// active. With orName, an id of no agent is also tried as an agent's name. It
	// is false when there is no such agent.
	AgentAccessDenied(ctx context.Context, id string, orName bool) (bool, error)

	SetAgentRoles(ctx context.Context, agentID string, roles []AgentRole) error
	GetAgentRoles(ctx context.Context, agentID string) ([]AgentRole, error)
	LookupAgentByName(ctx context.Context, name string) (*Agent, error)

	// ClaimAgent atomically picks one free agent that is switched on and sets
	// its current assignment. Returns the chosen agent, or ErrPoolExhausted when no
	// free agent is available.
	ClaimAgent(ctx context.Context, role, project, workflowID string, leaseExpiresAt time.Time) (*Agent, error)

	// ReleaseAgent clears the current assignment if current_workflow_id
	// matches workflowID. Returns ErrWorkflowMismatch on mismatch,
	// ErrNotFound if the agent doesn't exist.
	ReleaseAgent(ctx context.Context, agentID, workflowID string) error

	// RenewAgentLease extends lease_expires_at if current_workflow_id
	// matches workflowID. Returns ErrWorkflowMismatch on mismatch.
	RenewAgentLease(ctx context.Context, agentID, workflowID string, leaseExpiresAt time.Time) error

	// ListAgentsByAssignment lists agents with optional pool filters.
	ListAgentsByAssignment(ctx context.Context, filter AgentAssignmentFilter) ([]*Agent, error)

	// SweepExpiredLeases clears the current assignment on any agent whose
	// lease_expires_at is non-NULL and earlier than `now`. Returns the
	// agents that were released (for audit logging).
	SweepExpiredLeases(ctx context.Context, now time.Time) ([]*Agent, error)

	// CountActiveLeases counts the agents whose lease has not expired at `now`.
	CountActiveLeases(ctx context.Context, now time.Time) (int, error)
}

// DocumentStore persists markdown documents for roles, agents and teams. Every
// change of a document, also its deletion with its owner, records a revision in
// the same transaction.
type DocumentStore interface {
	// CreateDocument stores d and sets it to the document as committed.
	CreateDocument(ctx context.Context, d *Document, actor Actor) error
	GetDocument(ctx context.Context, id string) (*Document, error)
	// GetDocumentsMetaByIDs returns the existing documents among ids in one
	// query, without their Content. Unknown ids are skipped.
	GetDocumentsMetaByIDs(ctx context.Context, ids []string) ([]*Document, error)
	// ListDocumentsMeta returns all documents of kind (every kind when kind
	// is empty) without content, ordered by updated_at DESC, then id ASC.
	ListDocumentsMeta(ctx context.Context, kind DocumentKind) ([]*Document, error)
	// UpdateDocument changes document id and returns it as committed. A save
	// that changes neither title, content nor load changes nothing and
	// records no revision. This and the other conditional writes check their
	// base revision under the document's write lock, before anything else
	// changes: DocumentRevisionConflictError when it is not current, also for
	// a save that would change nothing.
	UpdateDocument(ctx context.Context, id string, u DocumentUpdate, actor Actor) (*Document, error)
	// DeleteDocument deletes document id, if base is nil or its current
	// revision.
	DeleteDocument(ctx context.Context, id string, base *int, actor Actor) error
	// SetDocumentMarks changes the review marks of memory document id and
	// records a version when that changes them.
	SetDocumentMarks(ctx context.Context, id string, m DocumentMarks, actor Actor) (*Document, error)
	// ListMemoryOf returns the memory documents of kind held by ownerIDs
	// (agent, team or project IDs), with content, by title; every document
	// of kind when ownerIDs is nil. Organization memory has no owners.
	ListMemoryOf(ctx context.Context, kind DocumentKind, ownerIDs []string) ([]*Document, error)
	// ListDocumentRevisions returns up to limit revisions of a document,
	// newest first and without content, only those numbered below before when
	// it is positive. Empty for an unknown document.
	ListDocumentRevisions(ctx context.Context, documentID string, before, limit int) ([]*DocumentRevision, error)
	// GetDocumentRevision returns one revision with its content.
	GetDocumentRevision(ctx context.Context, documentID string, number int) (*DocumentRevision, error)
	// ListDeletedDocuments returns the last version of each document that is
	// deleted (its last version is a delete), newest deletion first, without
	// content. kind and ownerID filter when not empty; offset and limit page.
	ListDeletedDocuments(ctx context.Context, kind DocumentKind, ownerID string, offset, limit int) ([]*DocumentRevision, error)
	// RestoreDocumentRevision writes the title, content and load of a version
	// as a new version, never rewriting history. A deleted document comes
	// back under its ID. ErrNotFound for an unknown version and
	// ErrRestoreConflict for a purged one, or when the owner of a deleted
	// document is gone or its title is taken. base, unless nil, must be the
	// document's latest revision; of a deleted document, the deletion.
	RestoreDocumentRevision(ctx context.Context, documentID string, number int, base *int, actor Actor) (*Document, error)
	// PurgeDocumentRevisions removes the title and content of the versions
	// the rule picks, keeping their rows, and says who purged them and when.
	// The current version of an existing document is never purged; with
	// Revisions, naming it is ErrInvalidPurge. A dry run changes nothing.
	PurgeDocumentRevisions(ctx context.Context, target PurgeTarget, rule PurgeRule, actor Actor, dryRun bool) (PurgeResult, error)
	// RecordLoadedDocuments records the current version of each document in
	// documentIDs as what was served to the agent, when that set differs from
	// the last one recorded for it. Reports whether a set was recorded.
	RecordLoadedDocuments(ctx context.Context, agentID string, documentIDs []string, at time.Time) (bool, error)
	// GetLoadedDocuments returns the last set recorded at or before at, with
	// the title of each version (empty for purged ones). ErrNotFound when
	// none was recorded by then. Purges do not touch the records.
	GetLoadedDocuments(ctx context.Context, agentID string, at time.Time) (*LoadedSet, error)

	ListRoleDocuments(ctx context.Context, roleID string) ([]*Document, error)
	ListAgentMemory(ctx context.Context, agentID string) ([]*Document, error)
	// ListTeamMemory returns the team's memory documents, most recently
	// updated first, then by ID.
	ListTeamMemory(ctx context.Context, teamID string) ([]*Document, error)
	// UpdateTeamMemory is UpdateDocument for a document of teamID. ErrNotFound
	// when the team does not own it.
	UpdateTeamMemory(ctx context.Context, teamID, id string, u DocumentUpdate, actor Actor) (*Document, error)
	// ListOrgMemory returns the organization memory documents, most recently
	// updated first, then by ID.
	ListOrgMemory(ctx context.Context) ([]*Document, error)
	// ListProjectMemory returns the project's memory documents, most recently
	// updated first, then by ID.
	ListProjectMemory(ctx context.Context, projectID string) ([]*Document, error)
	// UpdateSharedMemory is UpdateDocument for a shared memory document of
	// kind. ErrNotFound when id is not a document of that kind.
	UpdateSharedMemory(ctx context.Context, kind DocumentKind, id string, u DocumentUpdate, actor Actor) (*Document, error)
	LookupDocumentByOwnerAndTitle(ctx context.Context, ownerID, title string) (*Document, error)
	// CreateDocumentAttachment stores a file on document a.DocumentID, after
	// a.Prepare. ErrNotFound for an unknown document, ErrAttachmentLimit when
	// the document has no room for it. With a.StorageKey, a.Data is already in
	// the BlobStorage: it is not stored again, and the deletion
	// PromotionDeletionID(a.ID) is dropped in the same transaction.
	// ErrUploadExpired when that has started.
	CreateDocumentAttachment(ctx context.Context, a *DocumentAttachmentData) error
	// ListDocumentAttachments returns the attachments of a document, oldest
	// first, without reading their bytes.
	ListDocumentAttachments(ctx context.Context, documentID string) ([]*DocumentAttachment, error)
	// GetDocumentAttachment returns attachment id of documentID with its bytes.
	GetDocumentAttachment(ctx context.Context, documentID, id string) (*DocumentAttachmentData, error)
	// DeleteDocumentAttachment deletes attachment id of documentID.
	DeleteDocumentAttachment(ctx context.Context, documentID, id string) error
	// SearchMemory full-text searches memory documents (both loads), best
	// match first. Callers filter the hits by what the caller may read.
	SearchMemory(ctx context.Context, q MemorySearch) ([]MemorySearchHit, error)
	// CountMemory counts the memory documents of every owner that has any,
	// ordered by kind and owner. Callers filter the counts by what the caller
	// may read.
	CountMemory(ctx context.Context) ([]MemoryCount, error)
}

// ProjectStore persists projects.
type ProjectStore interface {
	// CreateProject stores p. ErrAlreadyExists when the name is taken,
	// ErrNotFound when its team does not exist.
	CreateProject(ctx context.Context, p *Project) error
	GetProject(ctx context.Context, id string) (*Project, error)
	LookupProjectByName(ctx context.Context, name string) (*Project, error)
	// ListProjects lists projects by name, only those of teamID when set.
	ListProjects(ctx context.Context, teamID string) ([]*Project, error)
	// DeleteProject deletes the project and its memory. ErrHasDependencies
	// while agents belong to it.
	DeleteProject(ctx context.Context, id string, actor Actor) error
	// UpdateProject renames and/or moves the project to another live team; ""
	// keeps the current value. ErrHasDependencies when renaming a project that
	// agents belong to, ErrAlreadyExists when the name is taken.
	UpdateProject(ctx context.Context, id, name, teamID string) (*Project, error)
	// SetProjectMemory sets the project's memory switch. ErrNotFound when
	// the project does not exist.
	SetProjectMemory(ctx context.Context, id string, mode MemoryMode) (*Project, error)
	// GetProjectLeads returns the Leads of the project with this ID.
	GetProjectLeads(ctx context.Context, projectID string) (*ProjectLeads, error)
	// SetProjectLeads replaces the Leads. It fails with ErrLeadsChanged,
	// ErrIneligibleLead or ErrLeadSelfAssignment, and then changes nothing.
	// It marks the project and every agent it names as used for good.
	SetProjectLeads(ctx context.Context, c ProjectLeadsChange) (*ProjectLeads, error)
}

// TaskStore persists tasks scoped to teams.
type TaskStore interface {
	CreateTask(ctx context.Context, t *Task) error
	GetTask(ctx context.Context, id string) (*Task, error)
	ListTeamTasks(ctx context.Context, teamID string) ([]*Task, error)
	UpdateTask(ctx context.Context, id string, t *Task) error
	DeleteTask(ctx context.Context, id string) error
	LookupTaskByTeamAndTitle(ctx context.Context, teamID, title string) (*Task, error)
}

// PermissionStore manages RBAC permissions.
type PermissionStore interface {
	// SeedPermissions ensures all named permissions exist in the database.
	SeedPermissions(ctx context.Context, names []string) error

	GetAgentPermissions(ctx context.Context, agentID string) ([]AgentPermission, error)
	SetAgentPermissions(ctx context.Context, agentID string, perms []AgentPermission) error

	// HasPermission checks if an agent has a specific permission,
	// either globally or scoped to the given team.
	HasPermission(ctx context.Context, agentID, permName, scopeTeamID string) (bool, error)

	ListPermissions(ctx context.Context) ([]*Permission, error)
	LookupPermissionByName(ctx context.Context, name string) (*Permission, error)
}

// APIKeyStore persists scoped API key metadata and SHA-256 hashes.
type APIKeyStore interface {
	CreateAPIKey(ctx context.Context, k *APIKey) error
	// CreateAPIKeyWithAgent stores k and, unless an agent with ID a.ID
	// exists, a, in one transaction. An existing agent only takes over
	// a.Runtime, unless that is empty.
	CreateAPIKeyWithAgent(ctx context.Context, k *APIKey, a *Agent) error
	GetAPIKey(ctx context.Context, id string) (*APIKey, error)
	LookupAPIKeyByHash(ctx context.Context, keyHash string) (*APIKey, error)
	ListAPIKeys(ctx context.Context, principal string) ([]*APIKey, error)
	RevokeAPIKey(ctx context.Context, id string, revokedAt time.Time) error
	TouchAPIKeyLastUsed(ctx context.Context, id string, usedAt time.Time) error
}

// BasePromptStore persists base_prompts profiles.
type BasePromptStore interface {
	// CreateBasePrompt stores b at revision 1, and sets b to what was stored.
	CreateBasePrompt(ctx context.Context, b *BasePrompt) error
	GetBasePrompt(ctx context.Context, id string) (*BasePrompt, error)
	// ListBasePrompts returns all profiles (enabled and disabled) ordered
	// by priority, then name.
	ListBasePrompts(ctx context.Context) ([]*BasePrompt, error)
	// UpdateBasePrompt applies u to the current profile and returns it as
	// committed. An update that changes nothing makes no revision. teamID is
	// the team that the caller was authorized for: a profile that is not
	// there any more fails with ErrRevisionConflict. An old u.BaseRevision
	// fails with a BasePromptRevisionConflictError.
	UpdateBasePrompt(ctx context.Context, id, teamID string, u BasePromptUpdate, actor Actor) (*BasePrompt, error)
	// DeleteBasePrompt deletes the profile, with teamID and base as for
	// UpdateBasePrompt; a nil base deletes in any case.
	DeleteBasePrompt(ctx context.Context, id, teamID string, base *int) error
}

// HandoffStore persists the single-slot agent handoffs.
type HandoffStore interface {
	// MintHandoffContextRef returns a new writer proof for a session of the
	// agent that starts now, bound to the agent's current authorization
	// generation. Call it before reading anything that the session gets.
	// SECRET: never log it.
	MintHandoffContextRef(ctx context.Context, agentID string) (string, error)
	// PutAgentHandoff creates or replaces the agent's handoff. It fails with
	// ErrHandoffProofStale, or without a proof with ErrHandoffProofRequired when
	// there is a verified handoff or every write needs a proof. Another handoff
	// without a proof is kept apart, and nothing returns it.
	PutAgentHandoff(ctx context.Context, w HandoffWrite) (*AgentHandoff, error)
	// DeleteAgentHandoff deletes the agent's handoff if it has noteVersion, else
	// it fails with ErrHandoffVersionMismatch. It succeeds when there is no
	// verified handoff.
	DeleteAgentHandoff(ctx context.Context, agentID, noteVersion string) error
	// GetAgentHandoff returns ErrNotFound when the agent has no verified handoff
	// of its current authorization generation.
	GetAgentHandoff(ctx context.Context, agentID string) (*AgentHandoff, error)
	// HandoffProofRequired reports whether every handoff needs a writer proof.
	HandoffProofRequired(ctx context.Context) (bool, error)
	// SetHandoffProofRequired changes HandoffProofRequired at once.
	SetHandoffProofRequired(ctx context.Context, required bool, actor Actor) error
}

// ProfileStore persists provider accounts, curated model presets, the
// discovered-models catalog, the keyless credential inventory, agent/team
// worker profiles and per-agent profile revisions.
type ProfileStore interface {
	CreateProviderAccount(ctx context.Context, a *ProviderAccount) error
	GetProviderAccount(ctx context.Context, name string) (*ProviderAccount, error)
	ListProviderAccounts(ctx context.Context) ([]*ProviderAccount, error)
	// UpdateProviderAccount replaces every mutable field of account a.Name.
	// Changing the kind or the keeper deletes the account's sign-in.
	UpdateProviderAccount(ctx context.Context, a *ProviderAccount) error
	// DeleteProviderAccount returns ErrHasDependencies when a profile
	// references the account. The account's sign-in is removed with it.
	DeleteProviderAccount(ctx context.Context, name string) error

	// GetAccountSignIn returns ErrNotFound when the account has no sign-in.
	GetAccountSignIn(ctx context.Context, account string) (*AccountSignIn, error)
	// UpdateAccountSignIn locks the account, loads its sign-in (a new one
	// from NewAccountSignIn when none is stored), applies fn and saves the
	// result. It returns ErrNotFound when the account does not exist; an
	// error from fn aborts without saving.
	UpdateAccountSignIn(ctx context.Context, account string, fn func(*AccountSignIn) error) (*AccountSignIn, error)
	// ListSignInDeliveryAccounts returns the accounts whose sign-in holds a
	// delivery (expired or not).
	ListSignInDeliveryAccounts(ctx context.Context) ([]string, error)

	CreateModelPreset(ctx context.Context, p *ModelPreset) error
	GetModelPreset(ctx context.Context, name string) (*ModelPreset, error)
	// ListModelPresets returns presets ordered by priority, then name.
	ListModelPresets(ctx context.Context) ([]*ModelPreset, error)
	UpdateModelPreset(ctx context.Context, p *ModelPreset) error
	// DeleteModelPreset returns ErrHasDependencies when a profile
	// references the preset explicitly.
	DeleteModelPreset(ctx context.Context, name string) error

	// AddDiscoveredModels inserts new model IDs for account and, for
	// existing ones, replaces all reported metadata (display name, context
	// window, default settings, features; omitted values reset) and
	// last_seen_at. It never deletes models. When the
	// account would exceed maxTotal models, nothing is written and
	// ErrInvalidProfile is returned. Returns the number of new IDs.
	AddDiscoveredModels(ctx context.Context, account string, models []DiscoveredModel, maxTotal int) (int, error)
	// ReportDiscoveredModels is AddDiscoveredModels. With complete, models is
	// the account's whole current list: in the same transaction every other
	// model is marked unavailable (kept, with unavailable_since). A reported
	// model is available again. Complete reports preserve previously known
	// context fields independently when omitted or null. complete with no models returns
	// ErrInvalidProfile and changes nothing.
	ReportDiscoveredModels(ctx context.Context, account string, models []DiscoveredModel, maxTotal int, complete bool) (int, error)
	ListDiscoveredModels(ctx context.Context, account string) ([]*DiscoveredModel, error)

	// ReplaceCredentialInventory atomically replaces every entry of source
	// with refs (deduplicated; empty clears the source) and returns the new
	// entries ordered by ref. Other sources are untouched. Unknown sources,
	// malformed refs or more than MaxCredentialRefsPerSource refs return
	// ErrInvalidProfile and write nothing.
	ReplaceCredentialInventory(ctx context.Context, source string, refs []string, seenAt time.Time) ([]*CredentialRefEntry, error)
	// ListCredentialInventory returns entries ordered by (source, ref). An
	// empty source returns all of them.
	ListCredentialInventory(ctx context.Context, source string) ([]*CredentialRefEntry, error)

	GetAgentProfile(ctx context.Context, agentID string) (*AgentProfile, error)
	PutAgentProfile(ctx context.Context, p *AgentProfile) error
	DeleteAgentProfile(ctx context.Context, agentID string) error
	GetTeamProfile(ctx context.Context, teamID string) (*TeamProfile, error)
	PutTeamProfile(ctx context.Context, p *TeamProfile) error
	DeleteTeamProfile(ctx context.Context, teamID string) error

	// GetProfileRevision returns the agent's revision state (zero value
	// when none was recorded yet).
	GetProfileRevision(ctx context.Context, agentID string) (*ProfileRevision, error)
	// AdvanceProfileRevision atomically bumps profile_revision when force
	// is set or hash differs from the stored resolved hash, storing hash.
	// When it bumps and restart is set, restart_requested_revision is set
	// to the new profile_revision. Returns the resulting state.
	AdvanceProfileRevision(ctx context.Context, agentID, hash string, force, restart bool) (*ProfileRevision, error)

	AppliedProfileStore
}

// AppliedProfileStore records which profile revision an agent's runtime
// actually runs.
type AppliedProfileStore interface {
	// GetAppliedProfile returns the agent's last recorded applied profile,
	// or nil (and no error) when none was recorded yet.
	GetAppliedProfile(ctx context.Context, agentID string) (*AppliedProfile, error)
	// RecordAppliedProfile stores a as the agent's applied profile, creating
	// the agent's revision row when needed (its profile_revision and
	// restart_requested_revision stay untouched). Returns ErrNotFound when
	// the agent does not exist.
	RecordAppliedProfile(ctx context.Context, a *AppliedProfile) error
}

// ReplacementStore persists agent replacements and the per-agent
// replacement locks.
type ReplacementStore interface {
	// CreateAgentReplacement queues r as pending. When the agent already has a
	// pending replacement, that one is returned instead; r's image then becomes
	// the target of a tool_set replacement, and any other source of r replaces
	// tool_set. Returns ErrNotFound when the agent does not exist.
	CreateAgentReplacement(ctx context.Context, r *AgentReplacement) (*AgentReplacement, error)
	// UpdateAgentReplacement saves r and increments r.Version. It returns
	// ErrReplacementConflict when the stored version differs or another
	// replacement is in progress (only one may be, across all agents).
	// Terminal states always clear the previous environment.
	UpdateAgentReplacement(ctx context.Context, r *AgentReplacement) error
	// ListAgentReplacements returns the agent's replacements, newest first.
	ListAgentReplacements(ctx context.Context, agentID string, limit int) ([]*AgentReplacement, error)
	// ListOpenReplacements returns all unfinished replacements: the one in
	// progress first, then pending ones, oldest first.
	ListOpenReplacements(ctx context.Context) ([]*AgentReplacement, error)
	// CountOpenReplacements counts what ListOpenReplacements returns.
	CountOpenReplacements(ctx context.Context) (int, error)

	// AcquireReplacementLock takes the agent's lock, or renews it for the same
	// holder. When someone else holds it, it returns their lock together with
	// ErrReplacementLocked.
	AcquireReplacementLock(ctx context.Context, agentID, holder, reason string, ttl time.Duration) (*ReplacementLock, error)
	// GetReplacementLock returns ErrNotFound when there is no unexpired lock.
	GetReplacementLock(ctx context.Context, agentID string) (*ReplacementLock, error)
	// ReleaseReplacementLock drops holder's lock, or anyone's with force. It
	// succeeds when there is no unexpired lock and returns
	// ErrReplacementLocked when someone else holds it.
	ReleaseReplacementLock(ctx context.Context, agentID, holder string, force bool) error

	// GetAgentVerifiedState returns ErrNotFound when none was recorded yet.
	GetAgentVerifiedState(ctx context.Context, agentID string) (*AgentVerifiedState, error)
	// UpsertAgentVerifiedState stores st as the agent's verified baseline. It
	// clears the last recovery key, so a later change can be recovered from.
	// The recovery attempt's time and replacement stay. Returns ErrNotFound
	// when the agent does not exist.
	UpsertAgentVerifiedState(ctx context.Context, st *AgentVerifiedState) error
	// RecordAgentManagedImage sets the last image Hive placed on the agent's
	// VM. It does nothing when no verified state exists yet.
	RecordAgentManagedImage(ctx context.Context, agentID, image string) error
	// RecordAgentRecoveryAttempt stores that a recovery was queued for the
	// change fingerprinted by key. Does nothing without a verified state.
	RecordAgentRecoveryAttempt(ctx context.Context, agentID, key, replacementID string, at time.Time) error
}

// WakeSpecStore persists how Hive recreates a persistent agent's VM.
type WakeSpecStore interface {
	// GetAgentWakeSpec returns ErrNotFound when the agent has none.
	GetAgentWakeSpec(ctx context.Context, agentID string) (*AgentWakeSpec, error)
	// PutAgentWakeSpec creates or replaces the agent's spec and fills in its
	// timestamps. Returns ErrNotFound when the agent does not exist.
	PutAgentWakeSpec(ctx context.Context, s *AgentWakeSpec) error
	// SetAgentWakeSpecShares changes only the shares of the agent's spec.
	// Returns ErrNotFound when it has none.
	SetAgentWakeSpecShares(ctx context.Context, agentID string, shares []string, actor string) error
	// DeleteAgentWakeSpec returns ErrNotFound when the agent has none.
	DeleteAgentWakeSpec(ctx context.Context, agentID string) error
	// SetAgentNexusVMID registers the VM the agent runs in now (empty: none).
	// Returns ErrNotFound without the agent and ErrAlreadyExists when another
	// agent has the VM.
	SetAgentNexusVMID(ctx context.Context, agentID, vmID string) error
}

// ToolSetStore persists tool sets and the images reported for them.
type ToolSetStore interface {
	// PutToolSet creates or replaces the set t.Name and fills in the rest of t.
	// The revision rises only when the content changes.
	PutToolSet(ctx context.Context, t *ToolSet) error
	GetToolSet(ctx context.Context, name string) (*ToolSet, error)
	ListToolSets(ctx context.Context) ([]*ToolSet, error)
	// DeleteToolSet also deletes the set's reported images. It returns
	// ErrHasDependencies while an agent refers to the set.
	DeleteToolSet(ctx context.Context, name string) error

	// AddToolSetImage records a report. It returns ErrNotFound without the set,
	// ErrInvalidToolSet for a revision the set never had, and ErrAlreadyExists
	// when the image was reported for another set or runtime.
	AddToolSetImage(ctx context.Context, i *ToolSetImage) error
	// ListToolSetImages returns the reports, newest first. Empty arguments
	// match everything.
	ListToolSetImages(ctx context.Context, set, image string) ([]*ToolSetImage, error)
	// FailToolSetImage marks all reports of image as failed and, with it, fails
	// the pending tool_set replacements that were queued for it. It returns
	// those; pendingError is their error.
	FailToolSetImage(ctx context.Context, image, reason, pendingError string) ([]*AgentReplacement, error)
}

// SwitchStore persists AgentSwitch, which AgentStore returns with each agent.
type SwitchStore interface {
	// UpdateAgentSwitch saves sw and increments sw.Version. It returns
	// ErrSwitchConflict when the stored version differs or the agent is gone.
	UpdateAgentSwitch(ctx context.Context, agentID string, sw *AgentSwitch) error
	// ListSwitchingAgents returns the IDs of agents whose step is not settled.
	ListSwitchingAgents(ctx context.Context) ([]string, error)
}

// LocalModeStore persists what a local-mode seed creates.
type LocalModeStore interface {
	// PolicyInitialized reports whether the database has, or ever had, a
	// policy. Emptying the policy does not reset it.
	PolicyInitialized(ctx context.Context) (bool, error)
	// ImportLocalSeed stores everything in s in one transaction, or returns
	// ErrAlreadyInitialized when PolicyInitialized holds. beforeCommit, if not
	// nil, runs last in the transaction, while other importers wait; its error
	// undoes the import.
	ImportLocalSeed(ctx context.Context, s *LocalSeed, beforeCommit func() error) error
	// GetLocalMode returns ErrNotFound when no seed was imported.
	GetLocalMode(ctx context.Context) (*LocalMode, error)
	// ChangePrincipalGrants passes plan the policy and all of principal's API
	// keys, revoked ones included, and saves the change it returns, all in one
	// transaction. An empty change or an error writes nothing. plan must not
	// call the store.
	ChangePrincipalGrants(ctx context.Context, principal string, plan func(*PolicySnapshot, []*APIKey) (*GrantChange, error)) error
}

// Store combines all storage interfaces.
type Store interface {
	TeamStore
	RoleStore
	RoleGrantStore
	AgentStore
	UsageStore
	DocumentStore
	AttachmentUploadStore
	ProjectStore
	TaskStore
	PermissionStore
	APIKeyStore
	BasePromptStore
	HandoffStore
	PolicyStore
	BundleStore
	ProfileStore
	ReplacementStore
	WakeSpecStore
	ToolSetStore
	RuntimeImageStore
	RuntimeEnvStore
	KeeperSettingsStore
	ToolAccountStore
	SwitchStore
	LocalModeStore
	RolloutStore
	OIDCPrincipalStore
	UserPreferenceStore
	DeviceGrantStore
	AuthzInvalidationStore
	FleetPauseStore
	ProvisioningStore
	EnrollmentStore
	WorkerEnrollmentStore
	AgentDeleteStore
	SetupGrantStore
	GuardedWriteStore
	// Ping verifies that the underlying storage is reachable.
	Ping(ctx context.Context) error
	io.Closer
}

// RolloutStore persists account rollouts and their agents.
type RolloutStore interface {
	// CreateAccountRollout stores r and its agents. It returns
	// ErrRolloutActive while another rollout is active; the database enforces
	// that.
	CreateAccountRollout(ctx context.Context, r *AccountRollout) error
	// GetAccountRollout returns the rollout with its agents in order.
	GetAccountRollout(ctx context.Context, id string) (*AccountRollout, error)
	// GetActiveAccountRollout returns ErrNotFound when no rollout is active.
	GetActiveAccountRollout(ctx context.Context) (*AccountRollout, error)
	// ListAccountRollouts returns rollouts without their agents, newest first.
	ListAccountRollouts(ctx context.Context, limit int) ([]*AccountRollout, error)
	// UpdateAccountRollout saves the rollout's own fields (not its agents)
	// and increments r.Version. It returns ErrRolloutConflict when the stored
	// version differs.
	UpdateAccountRollout(ctx context.Context, r *AccountRollout) error
	// UpdateRolloutAgent saves the agent's status, reason, previous profile
	// and replacement.
	UpdateRolloutAgent(ctx context.Context, a *RolloutAgent) error
	// ListPendingRolloutAgents returns the agent's entries with status
	// pending in every rollout, finished rollouts included, oldest first.
	ListPendingRolloutAgents(ctx context.Context, agentID string) ([]*RolloutAgent, error)
}
