// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestToolAccountNormalize(t *testing.T) {
	good := func() ToolAccount {
		return ToolAccount{ID: "tac_0123456789abcdef", Tool: "web-search.brave", Name: "search",
			Credential: ToolCredentialSource{Kind: ToolCredentialSourceFile, Ref: "brave-search-config"}}
	}
	if a := good(); a.Normalize() != nil {
		t.Fatalf("good account refused: %v", a.Normalize())
	}
	for name, change := range map[string]func(*ToolAccount){
		"id":          func(a *ToolAccount) { a.ID = "tac_XYZ" },
		"id prefix":   func(a *ToolAccount) { a.ID = "acc_0123456789abcdef" },
		"tool":        func(a *ToolAccount) { a.Tool = "Web Search" },
		"name":        func(a *ToolAccount) { a.Name = "" },
		"description": func(a *ToolAccount) { a.Description = "a\x00b" },
		"kind":        func(a *ToolAccount) { a.Credential.Kind = "env" },
		"empty ref":   func(a *ToolAccount) { a.Credential.Ref = "" },
		"path ref":    func(a *ToolAccount) { a.Credential.Ref = "/etc/brave.json" },
		"long ref":    func(a *ToolAccount) { a.Credential.Ref = strings.Repeat("a", 129) },
		"openai key":  func(a *ToolAccount) { a.Credential.Ref = "sk-proj-0123456789" },
		"github key":  func(a *ToolAccount) { a.Credential.Ref = "ghp_0123456789" },
		"hive key":    func(a *ToolAccount) { a.Credential.Ref = "hvk_0123456789" },
	} {
		a := good()
		change(&a)
		err := a.Normalize()
		if !errors.Is(err, ErrInvalidToolAccount) {
			t.Errorf("%s: err = %v", name, err)
			continue
		}
		if a.Credential.Ref != "" && strings.Contains(err.Error(), a.Credential.Ref) {
			t.Errorf("%s: error repeats the ref: %v", name, err)
		}
	}
	a := good()
	a.Description = "two\nlines"
	if err := a.Normalize(); err != nil {
		t.Errorf("multi-line description: %v", err)
	}
}
