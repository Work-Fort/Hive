// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// ErrRuntimeImageRequest is returned for a lookup without a runtime, or
// without exactly one of a tool set and a current image.
var ErrRuntimeImageRequest = errors.New("invalid runtime image request")

// RuntimeImage is the image of one runtime and variant (tool set) in
// --runtime-images.
type RuntimeImage struct {
	Runtime string
	ToolSet string
	Image   string
}

// NoRuntimeImageError is returned when no image fits a lookup. ToolSet is
// empty when the variant of a current image is unknown.
type NoRuntimeImageError struct {
	Runtime string
	ToolSet string
	Detail  string
}

func (e *NoRuntimeImageError) Error() string { return e.Detail }

// runtimeImages returns the runtime images: those in the database when the
// service has a catalog, else Config.Images. It is the one place the lookups
// read them from.
func (s *Service) runtimeImages(ctx context.Context) (Images, error) {
	if s == nil {
		return nil, nil
	}
	if s.Catalog != nil {
		return s.Catalog.Images(ctx)
	}
	return s.Images, nil
}

// images is runtimeImages for the checks that cannot fail: when the images
// cannot be read at all, nothing is configured, so no image is changed.
func (s *Service) images(ctx context.Context) Images {
	images, err := s.runtimeImages(ctx)
	if err != nil {
		s.log().Warn("cannot read the runtime images", "err", err)
	}
	return images
}

// imageRuntime returns the name under which runtime's images are configured,
// with the aliases resolved as for an agent with that runtime and no profile.
func (s *Service) imageRuntime(ctx context.Context, runtime string) string {
	runtime = strings.TrimSpace(runtime)
	if s == nil {
		return strings.ToLower(runtime)
	}
	return strings.ToLower(s.runtime(ctx, &domain.Agent{Runtime: runtime}, nil))
}

// ListRuntimeImages returns every runtime image, ordered by
// runtime and variant.
func (s *Service) ListRuntimeImages(ctx context.Context) ([]RuntimeImage, error) {
	images, err := s.runtimeImages(ctx)
	if err != nil {
		return nil, err
	}
	out := []RuntimeImage{}
	for runtime, variants := range images {
		for variant, image := range variants {
			out = append(out, RuntimeImage{Runtime: runtime, ToolSet: variant, Image: image})
		}
	}
	slices.SortFunc(out, func(a, b RuntimeImage) int {
		return cmp.Or(cmp.Compare(a.Runtime, b.Runtime), cmp.Compare(a.ToolSet, b.ToolSet))
	})
	return out, nil
}

// ResolveRuntimeImage returns the image of runtime with variant toolSet, or,
// given current instead, with the variant of image current: the same rule that
// moves an agent to another runtime, which keeps its variant. Exactly one of
// toolSet and current must be set. A *NoRuntimeImageError says why no image
// fits.
func (s *Service) ResolveRuntimeImage(ctx context.Context, runtime, toolSet, current string) (RuntimeImage, error) {
	runtime, toolSet, current = strings.TrimSpace(runtime), strings.TrimSpace(toolSet), strings.TrimSpace(current)
	switch {
	case runtime == "":
		return RuntimeImage{}, fmt.Errorf("%w: runtime is required", ErrRuntimeImageRequest)
	case (toolSet == "") == (current == ""):
		return RuntimeImage{}, fmt.Errorf("%w: set exactly one of tool_set and current_image", ErrRuntimeImageRequest)
	}
	images, err := s.runtimeImages(ctx)
	if err != nil {
		return RuntimeImage{}, err
	}
	name := images.pairedName(s.imageRuntime(ctx, runtime))
	if current != "" {
		variants := images.variantsOf(current)
		names := variantNames(variants)
		switch {
		case len(names) == 0:
			return RuntimeImage{}, &NoRuntimeImageError{Runtime: name,
				Detail: fmt.Sprintf("image %s is not listed, so its tool set is unknown", current)}
		case len(names) > 1:
			return RuntimeImage{}, &NoRuntimeImageError{Runtime: name,
				Detail: fmt.Sprintf("image %s could be any of %s; list its exact tag", current, strings.Join(names, ", "))}
		}
		toolSet = names[0]
	}
	variants, _ := lookupFold(images, name)
	image, ok := lookupFold(variants, toolSet)
	if !ok {
		set := strings.ToLower(toolSet)
		return RuntimeImage{}, &NoRuntimeImageError{Runtime: name, ToolSet: set,
			Detail: fmt.Sprintf("no image for runtime %q and tool set %q", name, set)}
	}
	return RuntimeImage{Runtime: name, ToolSet: strings.ToLower(toolSet), Image: image}, nil
}

// RuntimeImagesMap returns the images of each runtime, or nil when none are
// listed or they cannot be read.
func (s *Service) RuntimeImagesMap(ctx context.Context) map[string]map[string]string {
	images := s.images(ctx)
	if len(images) == 0 {
		return nil
	}
	return images
}
