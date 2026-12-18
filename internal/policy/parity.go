// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"fmt"
	"sort"
	"strings"
)

// ParityCase is a single authorization question used to compare two policies.
type ParityCase struct {
	Name       string   `json:"name,omitempty"`
	Subject    string   `json:"subject,omitempty"`
	Username   string   `json:"username,omitempty"`
	Groups     []string `json:"groups,omitempty"`
	AuthMethod string   `json:"auth_method,omitempty"`
	Capability string   `json:"capability"`
	Team       string   `json:"team"`
	CallerTeam string   `json:"caller_team,omitempty"`
}

// ParityMismatch records a case on which two policies decide differently.
type ParityMismatch struct {
	Case ParityCase `json:"case"`
	Want bool       `json:"want"`
	Got  bool       `json:"got"`
}

func (m ParityMismatch) String() string {
	c := m.Case
	return fmt.Sprintf("%s user=%q subject=%q groups=%v auth_method=%q cap=%s team=%q caller_team=%q: want %v, got %v",
		c.Name, c.Username, c.Subject, c.Groups, c.AuthMethod, c.Capability, c.Team, c.CallerTeam, m.Want, m.Got)
}

const (
	parityNobody    = "parity-nobody"
	parityOtherTeam = "parity-other-team"
)

// ParityCasesFromSuite converts policy test cases into parity cases.
func ParityCasesFromSuite(suite *TestSuite) []ParityCase {
	if suite == nil {
		return nil
	}
	out := make([]ParityCase, 0, len(suite.Tests))
	for _, tc := range suite.Tests {
		out = append(out, ParityCase{
			Name: tc.Name, Subject: tc.Subject, Username: tc.Username, Groups: tc.Groups, AuthMethod: tc.AuthMethod,
			Capability: tc.Capability, Team: tc.Team, CallerTeam: tc.CallerTeam,
		})
	}
	return out
}

// SynthesizeParityCases builds a decision matrix covering every principal,
// group, team, and known capability referenced by the given policies.
func SynthesizeParityCases(pols ...*Policy) []ParityCase {
	principals := map[string]struct{}{parityNobody: {}}
	groups := map[string]struct{}{}
	typed := false
	addName := func(pr string) {
		if _, target, ok := splitTypedPrincipal(pr); ok {
			typed = true
			if pr = target; pr == "*" {
				return
			}
		}
		if prefix, ok := principalPrefix(pr); ok {
			pr = prefix + parityNobody
		}
		principals[pr] = struct{}{}
	}
	teams := map[string]struct{}{parityOtherTeam: {}}
	for _, p := range pols {
		if p == nil {
			continue
		}
		for g, members := range p.Groups {
			groups[g] = struct{}{}
			for _, m := range members {
				addName(m)
			}
		}
		for _, r := range p.Hive {
			for _, pr := range r.Principals {
				switch {
				case pr == "*":
				case strings.HasPrefix(pr, "group:"):
					groups[strings.TrimPrefix(pr, "group:")] = struct{}{}
				default:
					addName(pr)
				}
			}
			if r.Team != "*" && r.Team != "self" {
				teams[r.Team] = struct{}{}
				if lit := globToLiteral(r.Team); lit != r.Team {
					teams[lit] = struct{}{}
				}
			}
		}
	}
	caps := sortedKeys(KnownCapabilities)
	teamList := append([]string{""}, sortedKeys(teams)...)

	type ident struct {
		user   string
		groups []string
	}
	var idents []ident
	for _, p := range sortedKeys(principals) {
		idents = append(idents, ident{user: p})
	}
	for _, g := range sortedKeys(groups) {
		idents = append(idents, ident{user: parityNobody, groups: []string{g}})
	}

	// Typed principals ("user:x", "agent:x") decide by auth method, so
	// probe each kind of caller when any are present.
	methods := []string{""}
	if typed {
		methods = append(methods, "oidc", "mtls")
	}

	out := make([]ParityCase, 0, len(methods)*len(idents)*len(caps)*len(teamList)*len(teamList))
	for _, m := range methods {
		for _, id := range idents {
			for _, c := range caps {
				for _, t := range teamList {
					for _, ct := range teamList {
						out = append(out, ParityCase{
							Subject: id.user, Username: id.user, Groups: id.groups, AuthMethod: m,
							Capability: c, Team: t, CallerTeam: ct,
						})
					}
				}
			}
		}
	}
	return out
}

func globToLiteral(pattern string) string {
	r := strings.NewReplacer("*", "x", "?", "x", "[", "", "]", "")
	return r.Replace(pattern)
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CheckParity evaluates cases against want and got. When subsetOnly is true,
// only cases allowed by want but denied by got are reported (used for merge
// imports, where the result may legitimately grant more).
func CheckParity(want, got *Policy, cases []ParityCase, subsetOnly bool) []ParityMismatch {
	var out []ParityMismatch
	for _, c := range cases {
		w := want.CanWithAuthMethod(c.Subject, c.Username, c.Groups, c.AuthMethod, c.Capability, c.Team, c.CallerTeam)
		g := got.CanWithAuthMethod(c.Subject, c.Username, c.Groups, c.AuthMethod, c.Capability, c.Team, c.CallerTeam)
		if w == g || (subsetOnly && !w) {
			continue
		}
		out = append(out, ParityMismatch{Case: c, Want: w, Got: g})
	}
	return out
}

// Canonical returns a normalized textual form of the policy (sorted groups,
// members, and rules) suitable for structural comparison.
func (p *Policy) Canonical() []string {
	var lines []string
	if p == nil {
		return lines
	}
	for _, g := range sortedKeysOf(p.Groups) {
		if len(p.Groups[g]) == 0 {
			continue // empty groups never affect decisions
		}
		members := append([]string{}, p.Groups[g]...)
		sort.Strings(members)
		lines = append(lines, fmt.Sprintf("group %s = [%s]", g, strings.Join(dedupe(members), ", ")))
	}
	var rules []string
	for _, r := range p.Hive {
		rules = append(rules, canonicalRule(r))
	}
	sort.Strings(rules)
	lines = append(lines, dedupe(rules)...)
	return lines
}

func canonicalRule(r Rule) string {
	pr := dedupe(sortedCopy(r.Principals))
	cp := dedupe(sortedCopy(r.Capabilities))
	return fmt.Sprintf("rule team=%s principals=[%s] capabilities=[%s]", r.Team, strings.Join(pr, ", "), strings.Join(cp, ", "))
}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func dedupe(sorted []string) []string {
	out := sorted[:0:0]
	for i, s := range sorted {
		if i > 0 && s == sorted[i-1] {
			continue
		}
		out = append(out, s)
	}
	return out
}

func sortedKeysOf(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// StructuralDiff returns lines present only in a ("- ...") or only in b ("+ ...").
func StructuralDiff(a, b *Policy) []string {
	al, bl := a.Canonical(), b.Canonical()
	as := map[string]struct{}{}
	bs := map[string]struct{}{}
	for _, l := range al {
		as[l] = struct{}{}
	}
	for _, l := range bl {
		bs[l] = struct{}{}
	}
	var out []string
	for _, l := range al {
		if _, ok := bs[l]; !ok {
			out = append(out, "- "+l)
		}
	}
	for _, l := range bl {
		if _, ok := as[l]; !ok {
			out = append(out, "+ "+l)
		}
	}
	return out
}
