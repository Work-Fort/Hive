// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/Work-Fort/Proto/wire"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/replace"
)

func TestREST_RuntimeImages(t *testing.T) {
	e := newReplaceEnv(t)
	images, err := replace.NewImages(map[string]map[string]string{
		"adjutant-acp":    {"dev": "reg/acp-dev:v1", "base": "reg/acp-base:v1"},
		"adjutant-openai": {"dev": "reg/openai-dev:v1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Images = images
	e.tokens["flow-tok"] = hiveauth.Identity{Subject: "flow-svc", Username: "flow-svc", AuthMethod: "mtls"}
	resolve := func(q url.Values) string { return "/v1/runtime-images/resolve?" + q.Encode() }
	dev := resolve(url.Values{"runtime": {"acp"}, "tool_set": {"dev"}})

	// profile:resolve, agent:read or agent:manage on every team is required;
	// managing the agents of one team is not enough.
	e.expect(http.StatusOK, http.MethodGet, "/v1/runtime-images", "reader-tok", nil)
	for _, tok := range []string{"flow-tok", "agent-tok", "lead-tok", "carol-tok"} {
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/runtime-images", tok, nil)
		e.expect(http.StatusForbidden, http.MethodGet, dev, tok, nil)
	}
	e.grant("flow-svc", "*", "profile:resolve")

	list := &hivev1.ListRuntimeImagesResponse{}
	if err := wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/runtime-images", "flow-tok", nil), list); err != nil {
		t.Fatal(err)
	}
	if got := len(list.Images); got != 3 || list.Images[0].Runtime != "adjutant-acp" || list.Images[0].ToolSet != "base" ||
		list.Images[2].Image != "reg/openai-dev:v1" {
		t.Errorf("list = %v", list)
	}

	for _, tc := range []struct {
		q    url.Values
		want *hivev1.RuntimeImage
	}{
		{url.Values{"runtime": {"acp"}, "tool_set": {"dev"}}, &hivev1.RuntimeImage{Runtime: "adjutant-acp", ToolSet: "dev", Image: "reg/acp-dev:v1"}},
		{url.Values{"runtime": {"adjutant-native"}, "current_image": {"reg/acp-dev:v9"}}, &hivev1.RuntimeImage{Runtime: "adjutant-openai", ToolSet: "dev", Image: "reg/openai-dev:v1"}},
	} {
		got := &hivev1.RuntimeImage{}
		if err := wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, resolve(tc.q), "flow-tok", nil), got); err != nil {
			t.Fatal(err)
		}
		if got.Runtime != tc.want.Runtime || got.ToolSet != tc.want.ToolSet || got.Image != tc.want.Image {
			t.Errorf("%v: got %v, want %v", tc.q, got, tc.want)
		}
	}

	for _, tc := range []struct {
		q                url.Values
		runtime, toolSet string
	}{
		{url.Values{"runtime": {"openai"}, "tool_set": {"base"}}, "adjutant-openai", "base"},
		{url.Values{"runtime": {"openai"}, "current_image": {"reg/acp-base:v1"}}, "adjutant-openai", "base"},
		{url.Values{"runtime": {"acp"}, "current_image": {"elsewhere/x:v1"}}, "adjutant-acp", ""},
	} {
		nf := &hivev1.RuntimeImageNotFound{}
		if err := wire.Unmarshal(e.expect(http.StatusNotFound, http.MethodGet, resolve(tc.q), "flow-tok", nil), nf); err != nil {
			t.Fatal(err)
		}
		if nf.Status != http.StatusNotFound || nf.Title != "Not Found" || nf.Detail == "" || nf.Runtime != tc.runtime || nf.ToolSet != tc.toolSet {
			t.Errorf("%v: 404 body = %v", tc.q, nf)
		}
	}

	for _, q := range []url.Values{
		{"tool_set": {"dev"}},
		{"runtime": {"acp"}},
		{"runtime": {"acp"}, "tool_set": {"dev"}, "current_image": {"reg/acp-dev:v1"}},
	} {
		e.expect(http.StatusBadRequest, http.MethodGet, resolve(q), "flow-tok", nil)
	}
}
