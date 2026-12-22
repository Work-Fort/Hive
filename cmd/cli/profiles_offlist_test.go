// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestOfferOffListFix(t *testing.T) {
	p := &client.AgentProfile{
		Profile:           &client.ProfileSpec{Account: "chatgpt-work", Model: "gpt"},
		Effective:         &client.EffectiveProfile{ResolvedProfile: client.ResolvedProfile{Account: "chatgpt-work"}},
		AutoSwitchOffList: true,
	}
	p.Profile.AutoSwitch = &client.AutoSwitch{Enabled: true, Accounts: []client.AutoSwitchAccount{{Account: "claude-work", Model: "opus"}}}

	var out bytes.Buffer
	got, err := offerOffListFix(strings.NewReader("o\n"), &out, p)
	if err != nil || got == nil || got.Enabled || len(got.Accounts) != 1 {
		t.Fatalf("off: %+v, %v", got, err)
	}
	if !strings.Contains(out.String(), "add chatgpt-work") {
		t.Errorf("prompt = %q", out.String())
	}
	got, err = offerOffListFix(strings.NewReader("a\n"), &out, p)
	if err != nil || got == nil || !got.Enabled || len(got.Accounts) != 2 || got.Accounts[1].Account != "chatgpt-work" || got.Accounts[0].Model != "opus" {
		t.Fatalf("add: %+v, %v", got, err)
	}
	if len(p.Profile.AutoSwitch.Accounts) != 1 {
		t.Errorf("the stored list was changed in place: %+v", p.Profile.AutoSwitch)
	}
	for _, in := range []string{"\n", "", "x\n"} {
		if got, err := offerOffListFix(strings.NewReader(in), &out, p); err != nil || got != nil {
			t.Errorf("%q: %+v, %v", in, got, err)
		}
	}
	// The request keeps the rest of the profile.
	req := autoSwitchOnlyRequest(p, &client.AutoSwitch{Enabled: false})
	if req.Account != "chatgpt-work" || req.Model != "gpt" || req.AutoSwitch.Enabled || len(req.AutoSwitch.Accounts) != 1 {
		t.Errorf("req = %+v", req)
	}
}
