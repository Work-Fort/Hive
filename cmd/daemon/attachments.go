// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/Work-Fort/Hive/internal/boot"
	"github.com/Work-Fort/Hive/internal/config"
	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/infra/attachmentfs"
	"github.com/Work-Fort/Hive/internal/infra/s3"
)

var attachmentKeys = []string{
	"attachment-storage", "attachment-dir",
	"attachment-s3-endpoint", "attachment-s3-region", "attachment-s3-bucket", "attachment-s3-prefix",
	"attachment-s3-access-key-id", "attachment-s3-secret-key-file", "attachment-s3-presign-ttl", "attachment-s3-if-none-match",
}

func addAttachmentFlags(flags *pflag.FlagSet) {
	flags.String("attachment-storage", "", "Where new files attached to documents are kept: db (the database), fs (files below --attachment-dir) or s3 (an object storage, see --attachment-s3-endpoint) (default s3 with --attachment-s3-endpoint, otherwise db)")
	flags.String("attachment-dir", "", "Directory for --attachment-storage fs, created if needed (default attachments in the state directory; required with PostgreSQL outside local mode)")
	flags.String("attachment-s3-endpoint", "", "Base URL of the S3-compatible object storage for --attachment-storage s3, without the bucket; clients transfer the files directly and must reach it too")
	flags.String("attachment-s3-region", s3.DefaultRegion, "Signing region of the object storage")
	flags.String("attachment-s3-bucket", "", "Bucket of the object storage")
	flags.String("attachment-s3-prefix", "", "Start of every key in the bucket, different for each Hive that uses it")
	flags.String("attachment-s3-access-key-id", "", "Access key ID for the object storage")
	flags.String("attachment-s3-secret-key-file", "", "Path to a file with the secret access key for the object storage")
	flags.Duration("attachment-s3-presign-ttl", s3.DefaultPresignTTL, "How long the upload and download URLs for clients work")
	flags.Bool("attachment-s3-if-none-match", false, "Have the object storage refuse a second upload to the same URL; it must support If-None-Match for PUT")
}

// newAttachmentObjects returns the storage for attachments outside the
// database, or nil when they are kept in that.
func newAttachmentObjects() (*hiveDaemon.AttachmentObjects, error) {
	s3Configured := strings.TrimSpace(viper.GetString("attachment-s3-endpoint")) != ""
	if !s3Configured && strings.TrimSpace(viper.GetString("attachment-s3-bucket")) != "" {
		return nil, errors.New("--attachment-s3-bucket requires --attachment-s3-endpoint")
	}
	backend, err := boot.AttachmentBackend(strings.TrimSpace(viper.GetString("attachment-storage")), s3Configured)
	if err != nil {
		return nil, fmt.Errorf("--attachment-storage: %w", err)
	}
	dir := strings.TrimSpace(viper.GetString("attachment-dir"))
	if dir != "" && backend != boot.AttachmentsInFS {
		return nil, errors.New("--attachment-dir requires --attachment-storage fs")
	}
	switch backend {
	case boot.AttachmentsInFS:
		return newAttachmentFiles(dir)
	case boot.AttachmentsInS3:
		return newS3Attachments()
	}
	return nil, nil
}

// newAttachmentFiles keeps attachments in dir, or by default in the state
// directory, which a stateless daemon doesn't have.
func newAttachmentFiles(dir string) (*hiveDaemon.AttachmentObjects, error) {
	if dir == "" {
		if Stateless() {
			return nil, errors.New("--attachment-storage fs requires --attachment-dir with PostgreSQL: the daemon otherwise keeps nothing on the local disk")
		}
		dir = filepath.Join(config.GlobalPaths.StateDir, "attachments")
	}
	files, err := attachmentfs.New(dir)
	if err != nil {
		return nil, err
	}
	return hiveDaemon.NewAttachmentFiles(files), nil
}

func newS3Attachments() (*hiveDaemon.AttachmentObjects, error) {
	get := func(key string) string { return strings.TrimSpace(viper.GetString("attachment-s3-" + key)) }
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
