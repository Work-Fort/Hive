// SPDX-License-Identifier: Apache-2.0
package boot

import (
	"errors"
	"fmt"
)

// Where the files attached to documents are kept.
const (
	AttachmentsInDB = "db"
	AttachmentsInFS = "fs"
	AttachmentsInS3 = "s3"
)

// AttachmentBackend returns the backend called name. Empty is s3 when the
// object storage is configured, otherwise db. A configured storage that the
// backend would not use is an error.
func AttachmentBackend(name string, s3Configured bool) (string, error) {
	switch name {
	case "":
		if s3Configured {
			return AttachmentsInS3, nil
		}
		return AttachmentsInDB, nil
	case AttachmentsInS3:
		if !s3Configured {
			return "", errors.New("s3 requires the settings of the object storage")
		}
	case AttachmentsInDB, AttachmentsInFS:
		if s3Configured {
			return "", fmt.Errorf("%s cannot be combined with the settings of an object storage", name)
		}
	default:
		return "", fmt.Errorf("unknown backend %q: must be db, fs or s3", name)
	}
	return name, nil
}
