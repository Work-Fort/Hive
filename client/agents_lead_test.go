// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient_AgentLead(t *testing.T) {
	var lastBody map[string]any
	var lastQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		lastBody = nil
		if len(b) > 0 {
			_ = json.Unmarshal(b, &lastBody)
		}
		lastQuery = r.URL.RawQuery
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/agents":
			_, _ = w.Write([]byte(`[{"ID":"dev","Name":"dev","TeamID":"t","LeadID":"lead"}]`))
		default:
			_, _ = w.Write([]byte(`{"ID":"dev","Name":"dev","TeamID":"t","LeadID":"lead"}`))
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()

	a, err := c.CreateAgentWithInput(ctx, CreateAgentInput{ID: "dev", Name: "dev", TeamID: "t", LeadID: "lead"})
	if err != nil || a.LeadID != "lead" || lastBody["lead_id"] != "lead" {
		t.Fatalf("create: %+v %v body=%v", a, err, lastBody)
	}

	// Legacy UpdateAgent never sends lead_id, so it cannot wipe the lead.
	if _, err := c.UpdateAgent(ctx, "dev", "dev", "t", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := lastBody["lead_id"]; ok {
		t.Errorf("UpdateAgent sent lead_id: %v", lastBody)
	}
	// nil leaves unchanged (omitted), "" clears (sent).
	if _, err := c.UpdateAgentWithInput(ctx, "dev", UpdateAgentInput{Name: "dev", TeamID: "t"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := lastBody["lead_id"]; ok {
		t.Errorf("nil LeadID sent lead_id: %v", lastBody)
	}
	empty := ""
	if _, err := c.UpdateAgentWithInput(ctx, "dev", UpdateAgentInput{Name: "dev", TeamID: "t", LeadID: &empty}); err != nil {
		t.Fatal(err)
	}
	if v, ok := lastBody["lead_id"]; !ok || v != "" {
		t.Errorf("empty LeadID body = %v", lastBody)
	}

	list, err := c.ListAgentsWithFilter(ctx, ListAgentsFilter{LeadID: "lead", TeamID: "t"})
	if err != nil || len(list) != 1 || list[0].LeadID != "lead" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if lastQuery != "lead_id=lead&team_id=t" {
		t.Errorf("query = %q", lastQuery)
	}
}
