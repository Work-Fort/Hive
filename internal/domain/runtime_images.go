// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalidRuntimeImage is returned for a runtime image without a runtime,
// tool set or image, or with whitespace in the image.
var ErrInvalidRuntimeImage = errors.New("invalid runtime image")

// RuntimeImage is the image of one runtime with one tool set (the variant in
// the deprecated --runtime-images flag). Every image belongs to exactly one
// runtime and tool set, so that Hive can tell which runtime an image runs.
type RuntimeImage struct {
	Runtime   string
	ToolSet   string
	Image     string
	UpdatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Normalize lowercases the names (they are case-insensitive) and validates
// the entry.
func (i *RuntimeImage) Normalize() error {
	i.Runtime = strings.ToLower(strings.TrimSpace(i.Runtime))
	i.ToolSet = strings.ToLower(strings.TrimSpace(i.ToolSet))
	i.Image = strings.TrimSpace(i.Image)
	switch {
	case i.Runtime == "":
		return fmt.Errorf("%w: runtime is required", ErrInvalidRuntimeImage)
	case i.ToolSet == "":
		return fmt.Errorf("%w: tool set is required", ErrInvalidRuntimeImage)
	case strings.Contains(i.Runtime, "/") || strings.Contains(i.ToolSet, "/"):
		return fmt.Errorf("%w: runtime and tool set must not contain /", ErrInvalidRuntimeImage)
	case i.Image == "":
		return fmt.Errorf("%w: image is required", ErrInvalidRuntimeImage)
	case strings.ContainsAny(i.Image, " \t\r\n"):
		return fmt.Errorf("%w: image %q contains whitespace", ErrInvalidRuntimeImage, i.Image)
	}
	return nil
}

// RuntimeImageStore persists the runtime → tool set → image map.
type RuntimeImageStore interface {
	// ListRuntimeImages returns every entry ordered by runtime and tool set.
	ListRuntimeImages(ctx context.Context) ([]*RuntimeImage, error)
	// PutRuntimeImage normalizes i, then creates or replaces the entry of its
	// runtime and tool set and fills in the timestamps. It returns
	// ErrAlreadyExists when another entry has the image.
	PutRuntimeImage(ctx context.Context, i *RuntimeImage) error
	// DeleteRuntimeImage returns ErrNotFound without the entry. Names are
	// case-insensitive.
	DeleteRuntimeImage(ctx context.Context, runtime, toolSet string) error
	// ImportRuntimeImages stores images in one transaction, but only while
	// there are no entries; it then reports false and stores nothing.
	ImportRuntimeImages(ctx context.Context, images []*RuntimeImage) (bool, error)
}
