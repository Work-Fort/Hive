// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Images maps a runtime to its image variants, and a variant to its image. One
// runtime runs on several images with different tools; images that share a
// variant name differ only in the runtime. Build it with NewImages.
type Images map[string]map[string]string

// NewImages validates m. Names are case-insensitive, because the config file
// reader lowercases map keys.
func NewImages(m map[string]map[string]string) (Images, error) {
	images := Images{}
	seen := map[string]string{}
	for runtime, variants := range m {
		rt := strings.ToLower(runtime)
		if strings.TrimSpace(rt) == "" || len(variants) == 0 {
			return nil, fmt.Errorf("runtime %q has no name or no images", runtime)
		}
		if images[rt] != nil {
			return nil, fmt.Errorf("runtime %q is listed twice", rt)
		}
		images[rt] = map[string]string{}
		for variant, image := range variants {
			v := strings.ToLower(variant)
			if strings.TrimSpace(v) == "" || image == "" || strings.ContainsAny(image, " \t\r\n") {
				return nil, fmt.Errorf("invalid variant %q of runtime %q", variant, runtime)
			}
			if images[rt][v] != "" {
				return nil, fmt.Errorf("variant %q of runtime %q is listed twice", v, rt)
			}
			// It could not be told which runtime such an image belongs to.
			name := rt + "/" + v
			if other, ok := seen[image]; ok {
				return nil, fmt.Errorf("image %s is listed twice, as %s and %s", image, min(other, name), max(other, name))
			}
			seen[image] = name
			images[rt][v] = image
		}
	}
	return images, nil
}

// adjutantRuntimes maps the names an agent record may use for its runtime, which
// are those Adjutant accepts, to the names in --runtime-images and --runtime-env.
var adjutantRuntimes = map[string]string{
	"acp":              "adjutant-acp",
	"claude":           "adjutant-acp",
	"claude-agent-acp": "adjutant-acp",
	"agy":              "adjutant-acp",
	"antigravity":      "adjutant-acp",
	"copilot":          "adjutant-acp",
	"openai":           "adjutant-openai",
}

// runtime returns the name under which the agent's images and environment are
// configured. prof is the agent's profile, or nil without one.
func (s *Service) runtime(agent *domain.Agent, prof *domain.ResolvedProfile) string {
	if prof != nil {
		return prof.Runtime
	}
	own := strings.ToLower(agent.Runtime)
	name, ok := adjutantRuntimes[own]
	if !ok || s.Env[agent.Runtime] != nil {
		return agent.Runtime
	}
	if s.Images[own] != nil || s.Env[own] != nil {
		return own
	}
	return name
}

// target returns the image that an agent on image current needs for runtime,
// or "" to keep current. It only ever moves an agent to the same variant of
// another runtime, so that a customised image never loses its tools.
func (m Images) target(runtime, current string) (string, error) {
	if len(m) == 0 || runtime == "" { // nothing configured, or no runtime wanted
		return "", nil
	}
	runtime = strings.ToLower(runtime)

	// Rollout tools own image versions, so another tag of a listed repository
	// is the same variant. An exact match goes first: some images are told
	// apart by their tag only.
	variants := m.find(func(image string) bool { return image == current })
	if len(variants) == 0 {
		variants = m.find(func(image string) bool { return imageRepo(image) == imageRepo(current) })
	}
	if len(variants) == 0 {
		return "", fmt.Errorf("image %s is not listed in --runtime-images, so its runtime is unknown; add it there", current)
	}
	if len(variants[runtime]) > 0 {
		return "", nil
	}
	var names []string
	for _, v := range variants {
		names = append(names, v...)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) > 1 {
		return "", fmt.Errorf("image %s could be any of the variants %s in --runtime-images; add its exact tag there", current, strings.Join(names, ", "))
	}
	image := m[runtime][names[0]]
	if image == "" {
		return "", fmt.Errorf("no image is configured for variant %q of runtime %q; add it to --runtime-images", names[0], runtime)
	}
	return image, nil
}

// find returns the names of the matching variants by runtime.
func (m Images) find(match func(image string) bool) map[string][]string {
	found := map[string][]string{}
	for runtime, variants := range m {
		for variant, image := range variants {
			if match(image) {
				found[runtime] = append(found[runtime], variant)
			}
		}
	}
	return found
}

// imageRepo strips the tag and digest of an image reference.
func imageRepo(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	if i := strings.LastIndexByte(ref, ':'); i > strings.LastIndexByte(ref, '/') {
		ref = ref[:i]
	}
	return ref
}
