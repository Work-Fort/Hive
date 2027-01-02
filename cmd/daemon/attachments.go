// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/infra/s3"
)

var attachmentKeys = []string{
	"attachment-s3-endpoint", "attachment-s3-region", "attachment-s3-bucket", "attachment-s3-prefix",
	"attachment-s3-access-key-id", "attachment-s3-secret-key-file", "attachment-s3-presign-ttl", "attachment-s3-if-none-match",
}

func addAttachmentFlags(flags *pflag.FlagSet) {
	flags.String("attachment-s3-endpoint", "", "Base URL of an S3-compatible object storage for the files attached to documents, without the bucket; clients transfer them directly and must reach it too (empty: files are kept in the database)")
	flags.String("attachment-s3-region", s3.DefaultRegion, "Signing region of the object storage")
	flags.String("attachment-s3-bucket", "", "Bucket of the object storage")
	flags.String("attachment-s3-prefix", "", "Start of every key in the bucket, different for each Hive that uses it")
	flags.String("attachment-s3-access-key-id", "", "Access key ID for the object storage")
	flags.String("attachment-s3-secret-key-file", "", "Path to a file with the secret access key for the object storage")
	flags.Duration("attachment-s3-presign-ttl", s3.DefaultPresignTTL, "How long the upload and download URLs for clients work")
	flags.Bool("attachment-s3-if-none-match", false, "Have the object storage refuse a second upload to the same URL; it must support If-None-Match for PUT")
}

// newAttachmentObjects returns the object storage for attachments, or nil
// without --attachment-s3-endpoint.
func newAttachmentObjects() (*hiveDaemon.AttachmentObjects, error) {
	get := func(key string) string { return strings.TrimSpace(viper.GetString("attachment-s3-" + key)) }
	if get("endpoint") == "" {
		if get("bucket") != "" {
			return nil, errors.New("--attachment-s3-bucket requires --attachment-s3-endpoint")
		}
		return nil, nil
	}
	secretFile := get("secret-key-file")
	if secretFile == "" {
		return nil, errors.New("--attachment-s3-endpoint requires --attachment-s3-secret-key-file")
	}
	secret, err := os.ReadFile(secretFile)
	if err != nil {
		return nil, fmt.Errorf("--attachment-s3-secret-key-file: %w", err)
	}
	storage, err := s3.New(s3.Config{
		Endpoint: get("endpoint"), Region: get("region"), Bucket: get("bucket"), Prefix: get("prefix"),
		AccessKeyID: get("access-key-id"), SecretAccessKey: strings.TrimSpace(string(secret)),
		PresignTTL: viper.GetDuration("attachment-s3-presign-ttl"), IfNoneMatch: viper.GetBool("attachment-s3-if-none-match"),
	})
	if err != nil {
		return nil, fmt.Errorf("--attachment-s3-*: %w", err)
	}
	return hiveDaemon.NewAttachmentObjects(storage, nil), nil
}
