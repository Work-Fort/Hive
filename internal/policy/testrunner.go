// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/tailscale/hujson"
)

// TestSuite represents a HuJSON/JSON file containing policy assertion test cases.
type TestSuite struct {
	Tests []TestCase `json:"tests"`
}

// TestCase defines a single authorization check against a Policy.
type TestCase struct {
	Name     string   `json:"name"`
	Subject  string   `json:"subject,omitempty"`
	Username string   `json:"username,omitempty"`
	Groups   []string `json:"groups,omitempty"`
	// AuthMethod is the caller's auth method ("oidc", "mtls", "api_key");
	// typed principals ("user:x", "agent:x") match only with it set.
	AuthMethod string `json:"auth_method,omitempty"`
	CallerTeam string `json:"caller_team,omitempty"`
	Team       string `json:"team"`
	Capability string `json:"capability"`
	Expect     string `json:"expect"` // "allow" or "deny"
}

// TestResult captures the outcome of running one TestCase.
type TestResult struct {
	Name   string
	Passed bool
	Got    string
	Want   string
}

// ParseTestSuite parses a HuJSON/JSON policy test suite.
func ParseTestSuite(testData []byte) (*TestSuite, error) {
	std, err := hujson.Standardize(testData)
	if err != nil {
		return nil, fmt.Errorf("standardize test suite hujson: %w", err)
	}
	var suite TestSuite
	dec := json.NewDecoder(bytes.NewReader(std))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&suite); err != nil {
		return nil, fmt.Errorf("decode test suite: %w", err)
	}
	return &suite, nil
}

// RunTests parses testData (HuJSON/JSON) and evaluates every TestCase against pol.
func RunTests(pol *Policy, testData []byte) ([]TestResult, error) {
	if pol == nil {
		return nil, fmt.Errorf("policy is nil")
	}
	suitePtr, err := ParseTestSuite(testData)
	if err != nil {
		return nil, err
	}
	suite := *suitePtr

	results := make([]TestResult, 0, len(suite.Tests))
	for i, tc := range suite.Tests {
		if _, ok := KnownCapabilities[tc.Capability]; !ok {
			return nil, fmt.Errorf("test %d (%q): invalid capability %q", i, tc.Name, tc.Capability)
		}
		if tc.Expect != "allow" && tc.Expect != "deny" {
			return nil, fmt.Errorf("test %d (%q): invalid expect %q (want allow or deny)", i, tc.Name, tc.Expect)
		}
		allowed := pol.CanWithAuthMethod(tc.Subject, tc.Username, tc.Groups, tc.AuthMethod, tc.Capability, tc.Team, tc.CallerTeam)
		got := "deny"
		if allowed {
			got = "allow"
		}
		results = append(results, TestResult{
			Name:   tc.Name,
			Passed: got == tc.Expect,
			Got:    got,
			Want:   tc.Expect,
		})
	}
	return results, nil
}

// RunTestsFile reads a test suite file from disk and evaluates it against pol.
func RunTestsFile(pol *Policy, testFilePath string) ([]TestResult, error) {
	data, err := os.ReadFile(testFilePath)
	if err != nil {
		return nil, fmt.Errorf("read policy tests %s: %w", testFilePath, err)
	}
	return RunTests(pol, data)
}
