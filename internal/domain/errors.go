// SPDX-License-Identifier: Apache-2.0
package domain

import "errors"

var (
	// ErrNotFound is returned when an entity does not exist.
	ErrNotFound = errors.New("not found")

	// ErrAlreadyExists is returned when creating a duplicate entity.
	ErrAlreadyExists = errors.New("already exists")

	// ErrHasDependencies is returned when deleting an entity that has
	// dependent entities (e.g., deleting a team with agents).
	ErrHasDependencies = errors.New("has dependencies")

	// ErrDepthExceeded is returned when a role inheritance chain would
	// exceed the configured max depth.
	ErrDepthExceeded = errors.New("role depth exceeded")

	// ErrInvalidTeam is returned when a team or team member field is malformed.
	ErrInvalidTeam = errors.New("invalid team")

	// ErrInvalidRole is returned when a role field is malformed or the
	// owner and parent rules of roles are broken.
	ErrInvalidRole = errors.New("invalid role")

	// ErrCycleDetected is returned when a role parent assignment or an
	// agent lead assignment would create a cycle in the hierarchy.
	ErrCycleDetected = errors.New("cycle detected")

	// ErrPermissionDenied is returned when an agent lacks a required permission.
	ErrPermissionDenied = errors.New("permission denied")

	// ErrAlreadyInitialized is returned when importing a local-mode seed into a
	// database that has, or once had, a policy.
	ErrAlreadyInitialized = errors.New("already initialized")

	// ErrBuiltinReadOnly is returned when changing or deleting a built-in
	// role or one of its documents. Create a child role instead.
	ErrBuiltinReadOnly = errors.New("built-in role is read-only")

	// ErrPoolExhausted is returned when no free agent matches a claim.
	ErrPoolExhausted = errors.New("no free agents available")

	// ErrWorkflowMismatch is returned when a release or renew is issued by a
	// different workflow than the one currently holding the claim.
	ErrWorkflowMismatch = errors.New("workflow id does not match current claim")
)
