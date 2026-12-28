// SPDX-License-Identifier: Apache-2.0
package domain

// The types in this file are what Hive says to and reads from a compute node
// about an agent's drives and the credentials on them. They have only the
// fields that Hive uses.

// NewDrive is a drive to create once per IdempotencyKey.
type NewDrive struct {
	IdempotencyKey string
	Name           string
	Size           string
	MountPath      string
	Tags           []string
}

// CreatedDrive is a drive that a node created.
type CreatedDrive struct {
	ID string
	// Revision is the drive's revision from its creation.
	Revision int64
}

// DriveDeletion removes a drive only when nobody used or changed it since the
// call with ExpectedIdempotencyKey created it at ExpectedRevision.
type DriveDeletion struct {
	IdempotencyKey         string
	DriveID                string
	ExpectedIdempotencyKey string
	ExpectedRevision       int64
}

// NodeCSRIssuer says whether a node can enroll drive credentials. The zero
// value is a node that can't.
type NodeCSRIssuer struct {
	Available         bool
	NodeID            string
	UnavailableReason string
}

// DriveEnrollment asks a node to make a key on a drive and get a certificate
// for it with Token.
type DriveEnrollment struct {
	IdempotencyKey string
	DriveID        string
	EnrollmentID   string
	NodeID         string
	PrincipalID    string
	CommonName     string
	DNSNames       []string
	// Token is a single-use secret; never log it.
	Token string
}

// DriveRetirement asks a node to drop the credential of an enrollment.
type DriveRetirement struct {
	IdempotencyKey string
	DriveID        string
	EnrollmentID   string
}

// DriveCredentialState is how far a node is with a drive credential.
type DriveCredentialState string

const (
	// DriveCredentialNone means the node has no credential for the enrollment.
	DriveCredentialNone DriveCredentialState = ""
	// DriveCredentialPending means the node still works with its token.
	DriveCredentialPending DriveCredentialState = "pending"
	// DriveCredentialStopped means the node gave up: the credential failed,
	// was retired or has an unknown outcome.
	DriveCredentialStopped DriveCredentialState = "stopped"
	// DriveCredentialOther is any other state, such as enrolled.
	DriveCredentialOther DriveCredentialState = "other"
)
