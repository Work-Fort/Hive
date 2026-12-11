// SPDX-License-Identifier: GPL-3.0-or-later

// Package policy parses, validates, hot-reloads, and evaluates HuJSON
// authorization policy files for Hive.
package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/tailscale/hujson"
)

// KnownCapabilities lists all valid capability strings (excluding "*").
var KnownCapabilities = map[string]struct{}{
	"role:read":    {},
	"role:write":   {},
	"memory:read":  {},
	"memory:write": {},
	"task:read":    {},
	"task:write":   {},
	"agent:manage": {},
	"team:manage":  {},
}

// Policy defines coarse group memberships and Hive capability rules loaded from HuJSON.
// Top-level keys owned by other services (such as "channels" or "acls") are ignored.
type Policy struct {
	Groups map[string][]string `json:"groups"`
	Hive   []Rule              `json:"hive"`
}

// Rule grants capabilities on matching teams to matching principals.
type Rule struct {
	Team         string   `json:"team"`
	Principals   []string `json:"principals"`
	Capabilities []string `json:"capabilities"`
}

// Parse parses and validates a HuJSON or JSON policy document.
// Unknown top-level keys are ignored so a single shared permissions.hujson
// can hold sections for multiple WorkFort services. Fields inside "groups"
// and "hive" rules are strictly validated.
func Parse(data []byte) (*Policy, error) {
	std, err := hujson.Standardize(data)
	if err != nil {
		return nil, fmt.Errorf("standardize hujson: %w", err)
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(std, &top); err != nil {
		return nil, fmt.Errorf("decode policy object: %w", err)
	}

	p := &Policy{
		Groups: make(map[string][]string),
	}

	if rawGroups, ok := top["groups"]; ok && !isNullJSON(rawGroups) {
		if err := decodeStrict(rawGroups, &p.Groups); err != nil {
			return nil, fmt.Errorf("decode groups: %w", err)
		}
		for gName, members := range p.Groups {
			if strings.TrimSpace(gName) == "" {
				return nil, fmt.Errorf("groups: empty group name")
			}
			for i, m := range members {
				if strings.TrimSpace(m) == "" {
					return nil, fmt.Errorf("groups[%q][%d]: empty member", gName, i)
				}
			}
		}
	}

	if rawHive, ok := top["hive"]; ok && !isNullJSON(rawHive) {
		if err := decodeStrict(rawHive, &p.Hive); err != nil {
			return nil, fmt.Errorf("decode hive rules: %w", err)
		}
	}

	for i, rule := range p.Hive {
		if strings.TrimSpace(rule.Team) == "" {
			return nil, fmt.Errorf("hive[%d]: team pattern is required", i)
		}
		if rule.Team != "*" && rule.Team != "self" {
			if _, err := path.Match(rule.Team, "probe"); err != nil {
				return nil, fmt.Errorf("hive[%d]: invalid team glob %q: %w", i, rule.Team, err)
			}
		}
		if len(rule.Principals) == 0 {
			return nil, fmt.Errorf("hive[%d]: principals must not be empty", i)
		}
		for j, pr := range rule.Principals {
			pr = strings.TrimSpace(pr)
			if pr == "" {
				return nil, fmt.Errorf("hive[%d].principals[%d]: principal must not be empty", i, j)
			}
			if strings.HasPrefix(pr, "group:") && strings.TrimSpace(strings.TrimPrefix(pr, "group:")) == "" {
				return nil, fmt.Errorf("hive[%d].principals[%d]: group name must not be empty", i, j)
			}
		}
		if len(rule.Capabilities) == 0 {
			return nil, fmt.Errorf("hive[%d]: capabilities must not be empty", i)
		}
		for j, capName := range rule.Capabilities {
			if capName == "*" {
				continue
			}
			if _, ok := KnownCapabilities[capName]; !ok {
				return nil, fmt.Errorf("hive[%d].capabilities[%d]: unknown capability %q", i, j, capName)
			}
		}
	}

	return p, nil
}

func isNullJSON(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeStrict(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("unexpected trailing data")
	}
	return nil
}

// LoadFile reads, parses, and validates a policy file from disk.
func LoadFile(filePath string) (*Policy, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read policy file %s: %w", filePath, err)
	}
	return Parse(data)
}

// EffectiveGroups returns the deduplicated, sorted union of tokenGroups and any
// policy groups that list subject or username as a member.
func (p *Policy) EffectiveGroups(subject, username string, tokenGroups []string) []string {
	set := make(map[string]struct{}, len(tokenGroups))
	for _, g := range tokenGroups {
		if g = strings.TrimSpace(g); g != "" {
			set[g] = struct{}{}
		}
	}
	if p != nil {
		for groupName, members := range p.Groups {
			for _, m := range members {
				if (subject != "" && m == subject) || (username != "" && m == username) {
					set[groupName] = struct{}{}
					break
				}
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for g := range set {
		out = append(out, g)
	}
	sort.Strings(out)
	return out
}

// Can reports whether the caller (identified by subject, username, tokenGroups,
// and optional callerTeam) is allowed to exercise capability on targetTeam.
// Default is deny if policy is nil or no rule matches.
//
// Team matching semantics:
//   - "*" matches any targetTeam (including "" for global operations).
//   - "self" matches only when callerTeam != "" and targetTeam == callerTeam.
//     Callers with no team (callerTeam == "") receive no rights from "self" rules.
//   - Any other pattern matches targetTeam != "" via path.Match.
func (p *Policy) Can(subject, username string, tokenGroups []string, capability, targetTeam, callerTeam string) bool {
	if p == nil {
		return false
	}
	if _, valid := KnownCapabilities[capability]; !valid {
		return false
	}

	groups := p.EffectiveGroups(subject, username, tokenGroups)
	groupSet := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		groupSet[g] = struct{}{}
	}

	for _, rule := range p.Hive {
		if !matchTeam(rule.Team, targetTeam, callerTeam) {
			continue
		}
		if !matchCapability(rule.Capabilities, capability) {
			continue
		}
		if matchesPrincipal(rule.Principals, subject, username, groupSet) {
			return true
		}
	}
	return false
}

func matchTeam(pattern, targetTeam, callerTeam string) bool {
	switch pattern {
	case "*":
		return true
	case "self":
		return callerTeam != "" && targetTeam != "" && targetTeam == callerTeam
	default:
		if targetTeam == "" {
			return false
		}
		matched, err := path.Match(pattern, targetTeam)
		return err == nil && matched
	}
}

func matchCapability(caps []string, want string) bool {
	for _, c := range caps {
		if c == "*" || c == want {
			return true
		}
	}
	return false
}

func matchesPrincipal(principals []string, subject, username string, groupSet map[string]struct{}) bool {
	for _, entry := range principals {
		if entry == "*" {
			return true
		}
		if strings.HasPrefix(entry, "group:") {
			if _, ok := groupSet[strings.TrimPrefix(entry, "group:")]; ok {
				return true
			}
			continue
		}
		if (subject != "" && entry == subject) || (username != "" && entry == username) {
			return true
		}
	}
	return false
}
