// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Translation between domain types and workfort.hive.v1 messages.

// toolCredentialSourceFromProto converts a ToolCredentialSource; nil gives the
// zero source, which Validate refuses.
func toolCredentialSourceFromProto(p *hivev1.ToolCredentialSource) domain.ToolCredentialSource {
	return domain.ToolCredentialSource{Kind: p.GetKind(), Ref: p.GetRef()}
}

func toolCredentialSourceProto(c domain.ToolCredentialSource) *hivev1.ToolCredentialSource {
	return &hivev1.ToolCredentialSource{Kind: c.Kind, Ref: c.Ref}
}

func toolAccountProto(a *domain.ToolAccount) *hivev1.ToolAccount {
	return &hivev1.ToolAccount{
		Id: a.ID, Tool: a.Tool, Name: a.Name, Description: a.Description,
		CredentialSource: toolCredentialSourceProto(a.Credential),
		CreatedAt:        timestamppb.New(a.CreatedAt), UpdatedAt: timestamppb.New(a.UpdatedAt),
	}
}

func toolGrantProto(g *domain.ToolGrant) *hivev1.ToolGrant {
	return &hivev1.ToolGrant{ToolAccountId: g.ToolAccountID, AgentId: g.AgentID, GrantedBy: g.GrantedBy, GrantedAt: timestamppb.New(g.GrantedAt)}
}

func toolBindingProto(b domain.ToolBinding) *hivev1.ToolBinding {
	return &hivev1.ToolBinding{Tool: b.Tool, ToolAccountId: b.ToolAccountID, CredentialSource: toolCredentialSourceProto(b.CredentialSource)}
}

// toolBindingsProto converts bindings; nil when there are none.
func toolBindingsProto(bindings []domain.ToolBinding) []*hivev1.ToolBinding {
	if len(bindings) == 0 {
		return nil
	}
	out := make([]*hivev1.ToolBinding, len(bindings))
	for i, b := range bindings {
		out[i] = toolBindingProto(b)
	}
	return out
}

// modelContextProto converts the metadata; nil stays nil.
func modelContextProto(c *domain.ModelContextMetadata) *hivev1.ModelContextMetadata {
	if c == nil {
		return nil
	}
	return &hivev1.ModelContextMetadata{
		ContextWindow: c.ContextWindow, MaxContextWindow: c.MaxContextWindow,
		AutoCompactTokenLimit: c.AutoCompactTokenLimit, EffectiveContextWindowPercent: c.EffectiveContextWindowPercent,
	}
}
