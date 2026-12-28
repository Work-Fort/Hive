// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"encoding/json"
	"testing"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"google.golang.org/protobuf/proto"

	"github.com/Work-Fort/Hive/internal/domain"
)

// The provisioning response serves these domain types directly. Their JSON
// must stay byte for byte that of the generated messages it had before.
func TestDomainJSONMatchesProto(t *testing.T) {
	zero := &domain.ModelContextMetadata{ContextWindow: proto.Int64(0), EffectiveContextWindowPercent: proto.Int32(0)}
	full := &domain.ModelContextMetadata{ContextWindow: proto.Int64(272000), MaxContextWindow: proto.Int64(872000), AutoCompactTokenLimit: proto.Int64(320000), EffectiveContextWindowPercent: proto.Int32(95)}
	binding := domain.ToolBinding{Tool: "web-search.brave", ToolAccountID: "tac_0123456789abcdef", CredentialSource: domain.ToolCredentialSource{Kind: "file", Ref: "brave"}}
	type pair struct{ got, want any }
	for name, p := range map[string]pair{
		"metadata":       {full, modelContextProto(full)},
		"zero metadata":  {zero, modelContextProto(zero)},
		"empty metadata": {&domain.ModelContextMetadata{}, &hivev1.ModelContextMetadata{}},
		"binding":        {binding, toolBindingProto(binding)},
		"empty binding":  {domain.ToolBinding{}, toolBindingProto(domain.ToolBinding{})},
	} {
		got, err := json.Marshal(p.got)
		must(t, err)
		want, err := json.Marshal(p.want)
		must(t, err)
		if string(got) != string(want) {
			t.Errorf("%s: domain JSON %s, proto JSON %s", name, got, want)
		}
	}
	if modelContextProto(nil) != nil {
		t.Error("nil metadata became a message")
	}
}
