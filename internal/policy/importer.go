// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"crypto/rand"
	"fmt"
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
// granting a privileged capability are marked protected (creating an empty
// protected row for OIDC-only groups so protection is explicit in the DB).
func BuildImportSnapshot(doc *Policy, current *domain.PolicySnapshot, opts ImportOptions) *domain.PolicySnapshot {
	out := &domain.PolicySnapshot{}
	groupIdx := map[string]int{}
	seenRules := map[string]struct{}{}

	if !opts.Replace && current != nil {
		for _, g := range current.Groups {
			g.Members = append([]string{}, g.Members...)
			groupIdx[g.Name] = len(out.Groups)
			out.Groups = append(out.Groups, g)
		}
		for _, r := range current.Rules {
			seenRules[canonicalRule(Rule{Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities})] = struct{}{}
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
			out.Groups = append(out.Groups, domain.PolicyGroup{Name: name, Members: mergeMembers(nil, members)})
		}
		for _, r := range doc.Hive {
			key := canonicalRule(r)
			if _, dup := seenRules[key]; dup {
				continue
			}
			seenRules[key] = struct{}{}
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
		if !RuleIsPrivilegedGrant(r.Team, r.Capabilities) {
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
