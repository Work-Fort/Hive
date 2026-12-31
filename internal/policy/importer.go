// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"crypto/rand"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// NewRuleID generates a policy rule ID ("pr_<16 hex>").
func NewRuleID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return fmt.Sprintf("pr_%x", b)
}

// ImportOptions controls BuildImportSnapshot.
type ImportOptions struct {
	// Replace discards the current DB policy instead of merging into it.
	Replace bool
}

// BuildImportSnapshot computes the DB policy that results from importing doc
// on top of current. Groups named "admin" and every group referenced by a rule
// granting policy:admin or "*" are marked protected (creating an empty
// protected row for OIDC-only groups so protection is explicit in the DB).
func BuildImportSnapshot(doc *Policy, current *domain.PolicySnapshot, opts ImportOptions) *domain.PolicySnapshot {
	out := &domain.PolicySnapshot{}
	groupIdx := map[string]int{}
	seenRules := map[string]struct{}{}
	// What a replace import leaves as it is keeps its description and ID.
	oldGroups := map[string]domain.PolicyGroup{}
	oldRules := map[string]domain.PolicyRule{}
	if opts.Replace && current != nil {
		for _, g := range current.Groups {
			oldGroups[g.Name] = g
		}
		for _, r := range current.Rules {
			oldRules[canonicalRule(ruleOf(r))] = r
		}
	}

	if !opts.Replace && current != nil {
		for _, g := range current.Groups {
			g.Members = append([]string{}, g.Members...)
			groupIdx[g.Name] = len(out.Groups)
			out.Groups = append(out.Groups, g)
		}
		for _, r := range current.Rules {
			seenRules[canonicalRule(ruleOf(r))] = struct{}{}
			out.Rules = append(out.Rules, r)
		}
	}

	if doc != nil {
		for _, name := range sortedKeysOf(doc.Groups) {
			members := doc.Groups[name]
			if i, ok := groupIdx[name]; ok {
				out.Groups[i].Members = mergeMembers(out.Groups[i].Members, members)
				continue
			}
			groupIdx[name] = len(out.Groups)
			old := oldGroups[name]
			out.Groups = append(out.Groups, domain.PolicyGroup{
				Name: name, Description: old.Description, Members: mergeMembers(nil, members), CreatedAt: old.CreatedAt,
			})
		}
		for _, r := range doc.Hive {
			key := canonicalRule(r)
			if _, dup := seenRules[key]; dup {
				continue
			}
			seenRules[key] = struct{}{}
			if old, ok := oldRules[key]; ok {
				out.Rules = append(out.Rules, old)
				continue
			}
			out.Rules = append(out.Rules, domain.PolicyRule{
				ID:           NewRuleID(),
				Team:         r.Team,
				Principals:   trimAll(r.Principals),
				Capabilities: trimAll(r.Capabilities),
			})
		}
	}

	protect := func(name string) {
		if i, ok := groupIdx[name]; ok {
			out.Groups[i].Protected = true
			return
		}
		groupIdx[name] = len(out.Groups)
		out.Groups = append(out.Groups, domain.PolicyGroup{Name: name, Protected: true, Members: []string{}})
	}
	if _, ok := groupIdx[SuperAdminGroup]; ok {
		protect(SuperAdminGroup)
	}
	for _, r := range out.Rules {
		if !RuleIsPrivilegedGrant(r.Capabilities) {
			continue
		}
		for _, p := range r.Principals {
			if strings.HasPrefix(p, "group:") {
				protect(strings.TrimPrefix(p, "group:"))
			}
		}
	}
	sort.SliceStable(out.Groups, func(i, j int) bool { return out.Groups[i].Name < out.Groups[j].Name })
	return out
}

func ruleOf(r domain.PolicyRule) Rule {
	return Rule{Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities}
}

// ImportRequiresAdmin reports whether turning current into next, as planned by
// BuildImportSnapshot, requires policy:admin, and why: it adds, changes or
// removes a rule that grants a protected capability, or a protected group
// (its members or its protection included). Only making explicit in the DB that
// a group is protected already doesn't.
func ImportRequiresAdmin(current, next *domain.PolicySnapshot) (bool, string) {
	before, after := privilegedRules(current), privilegedRules(next)
	for _, r := range sortedKeys(before) {
		if _, ok := after[r]; !ok {
			return true, "the import removes or changes the privileged " + r
		}
	}
	for _, r := range sortedKeys(after) {
		if _, ok := before[r]; !ok {
			return true, "the import adds the privileged " + r
		}
	}
	was, is := NewGuard(current, nil), NewGuard(next, nil)
	old, now := groupsByName(current), groupsByName(next)
	names := map[string]struct{}{}
	for _, groups := range []map[string]domain.PolicyGroup{old, now} {
		for name := range groups {
			names[name] = struct{}{}
		}
	}
	for _, name := range sortedKeys(names) {
		if !was.IsProtectedGroup(name) && !is.IsProtectedGroup(name) {
			continue
		}
		o, existed := old[name]
		n, exists := now[name]
		// A group that only tokens carry gets an empty row.
		madeExplicit := !existed && len(n.Members) == 0 && was.privilegedByRule(name)
		if was.IsProtectedGroup(name) != is.IsProtectedGroup(name) || !exists || (!existed && !madeExplicit) ||
			!slices.Equal(mergeMembers(nil, o.Members), mergeMembers(nil, n.Members)) {
			return true, "the import changes the protected group " + name
		}
	}
	return false, ""
}

// privilegedRules are the canonical forms of the rules of snap that grant a
// protected capability.
func privilegedRules(snap *domain.PolicySnapshot) map[string]struct{} {
	out := map[string]struct{}{}
	if snap != nil {
		for _, r := range snap.Rules {
			if RuleIsPrivilegedGrant(r.Capabilities) {
				out[canonicalRule(ruleOf(r))] = struct{}{}
			}
		}
	}
	return out
}

func groupsByName(snap *domain.PolicySnapshot) map[string]domain.PolicyGroup {
	out := map[string]domain.PolicyGroup{}
	if snap != nil {
		for _, g := range snap.Groups {
			out[g.Name] = g
		}
	}
	return out
}

func mergeMembers(existing, add []string) []string {
	set := map[string]struct{}{}
	for _, m := range existing {
		set[m] = struct{}{}
	}
	for _, m := range add {
		if m = strings.TrimSpace(m); m != "" {
			set[m] = struct{}{}
		}
	}
	return sortedKeys(set)
}

func trimAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, strings.TrimSpace(s))
	}
	return out
}

// ImportReport summarizes an import (or dry run).
type ImportReport struct {
	Snapshot       *domain.PolicySnapshot
	CasesChecked   int
	Mismatches     []ParityMismatch
	TestFailures   []TestResult
	StructuralDiff []string
}

// PlanImport builds the resulting snapshot and checks decision parity between
// doc and the result over the synthesized matrix plus optional suite cases.
// For replace imports parity must be exact; for merges every decision allowed
// by doc must remain allowed.
func PlanImport(doc *Policy, current *domain.PolicySnapshot, opts ImportOptions, suite *TestSuite) *ImportReport {
	snap := BuildImportSnapshot(doc, current, opts)
	result := FromSnapshot(snap)
	cases := append(ParityCasesFromSuite(suite), SynthesizeParityCases(doc, result)...)
	rep := &ImportReport{
		Snapshot:       snap,
		CasesChecked:   len(cases),
		Mismatches:     CheckParity(doc, result, cases, !opts.Replace),
		StructuralDiff: StructuralDiff(FromSnapshot(current), result),
	}
	if suite != nil {
		for _, tc := range suite.Tests {
			allowed := result.CanWithAuthMethod(tc.Subject, tc.Username, tc.Groups, tc.AuthMethod, tc.Capability, tc.Team, tc.CallerTeam)
			got := "deny"
			if allowed {
				got = "allow"
			}
			if got != tc.Expect {
				rep.TestFailures = append(rep.TestFailures, TestResult{Name: tc.Name, Got: got, Want: tc.Expect})
			}
		}
	}
	return rep
}

// OK reports whether the import has no parity mismatches or test failures.
func (r *ImportReport) OK() bool {
	return len(r.Mismatches) == 0 && len(r.TestFailures) == 0
}
