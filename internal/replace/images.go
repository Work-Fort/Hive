// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"fmt"
	"maps"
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
// are those Adjutant accepts, to the names in the runtime images and the runtime environment.
var adjutantRuntimes = map[string]string{
	"acp":              "adjutant-acp",
	"claude":           "adjutant-acp",
	"claude-agent-acp": "adjutant-acp",
	"agy":              "adjutant-acp",
	"antigravity":      "adjutant-acp",
	"copilot":          "adjutant-acp",
	"grok":             "adjutant-acp",
	"openai":           "adjutant-openai",
	"native":           "adjutant-native",
}

// lookupFold returns m[key], comparing keys case-insensitively when there is
// no exact match.
func lookupFold[M ~map[string]V, V any](m M, key string) (V, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	var zero V
	return zero, false
}

// configured reports whether runtime has images or an entry of environment
// variables, which may be empty.
func configured(images Images, env map[string]map[string]string, runtime string) bool {
	_, hasImages := lookupFold(images, runtime)
	_, hasEnv := lookupFold(env, runtime)
	return hasImages || hasEnv
}

// envFor returns the environment variables of runtime, or of its alias (see
// domain.PairedRuntime) when only that is configured. The two are never
// merged, and an entry without variables stops the alias.
func (s *Service) envFor(ctx context.Context, runtime string) map[string]string {
	all := s.runtimeEnv(ctx)
	if env, ok := lookupFold(all, runtime); ok {
		return env
	}
	if alias, ok := domain.PairedRuntime(runtime); ok {
		env, _ := lookupFold(all, alias)
		return env
	}
	return nil
}

// wantEnv returns the environment that Hive keeps on the VM of the agent:
// what runtime needs now, and FlowHoldTargetEnv, which nothing overrides.
func (s *Service) wantEnv(ctx context.Context, runtime, agentID string) map[string]string {
	env := maps.Clone(s.envFor(ctx, runtime))
	if env == nil {
		env = map[string]string{}
	}
	env[FlowHoldTargetEnv] = flowHoldTarget(agentID)
	return env
}

// runtime returns the name under which the agent's images and environment are
// configured. prof is the agent's profile, or nil without one. When neither
// is configured for the name but for its alias (see domain.PairedRuntime),
// it returns the alias.
func (s *Service) runtime(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) string {
	images, env := s.images(ctx), s.runtimeEnv(ctx)
	name := ownRuntime(images, env, agent, prof)
	if !configured(images, env, name) {
		if alias, ok := domain.PairedRuntime(name); ok && configured(images, env, alias) {
			return alias
		}
	}
	return name
}

// ownRuntime is runtime without the alias fallback.
func ownRuntime(images Images, env map[string]map[string]string, agent *domain.Agent, prof *domain.ResolvedProfile) string {
	if prof != nil {
		return prof.Runtime
	}
	own := strings.ToLower(agent.Runtime)
	name, ok := adjutantRuntimes[own]
	if !ok || env[agent.Runtime] != nil {
		return agent.Runtime
	}
	if images[own] != nil || env[own] != nil {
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
	runtime = m.pairedName(strings.ToLower(runtime))
	variants := m.variantsOf(current)
	if len(variants) == 0 {
		return "", fmt.Errorf("image %s is not listed in the runtime images, so its runtime is unknown; add it with hive runtime-images set", current)
	}
	if len(variants[runtime]) > 0 {
		return "", nil
	}
	names := variantNames(variants)
	if len(names) > 1 {
		return "", fmt.Errorf("image %s could be any of the variants %s in the runtime images; add its exact tag with hive runtime-images set", current, strings.Join(names, ", "))
	}
	image := m[runtime][names[0]]
	if image == "" {
		return "", fmt.Errorf("no image is configured for variant %q of runtime %q; add it with hive runtime-images set", names[0], runtime)
	}
	return image, nil
}

// pairedName returns runtime (in lower case), or its alias (see
// domain.PairedRuntime) when only the alias is configured. An exact match
// wins, so that agents move between a runtime and its alias when both are
// configured.
func (m Images) pairedName(runtime string) string {
	if m[runtime] == nil {
		if alias, ok := domain.PairedRuntime(runtime); ok && m[alias] != nil {
			return alias
		}
	}
	return runtime
}

// variantsOf returns the variants by runtime that image current is. Rollout
// tools own image versions, so another tag of a listed repository is the same
// variant. An exact match goes first: some images are told apart by their tag
// only.
func (m Images) variantsOf(current string) map[string][]string {
	variants := m.find(func(image string) bool { return image == current })
	if len(variants) == 0 {
		variants = m.find(func(image string) bool { return imageRepo(image) == imageRepo(current) })
	}
	return variants
}

// variantNames returns the distinct variant names in variants, sorted.
func variantNames(variants map[string][]string) []string {
	var names []string
	for _, v := range variants {
		names = append(names, v...)
	}
	slices.Sort(names)
	return slices.Compact(names)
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
