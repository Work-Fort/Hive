// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

func TestPolicySetupGrantsCLI(t *testing.T) {
	const (
		preview = "provisioning:delegate_preview"
		create  = "provisioning:delegate_project_create"
		rule    = `{"service_principal":"service-flow","operation":"provisioning:delegate_preview","state":"SETUP_GRANT_RULE_STATE_SUSPENDED","cutoff":{"opt_in_after_seq":"4"},"suspension_reason":"SETUP_GRANT_SUSPENSION_REASON_EPOCH_CHANGED","active_grant_count":2}`
		grant   = `{"service_principal":"service-flow","operation":"provisioning:delegate_preview","team_id":"team_1","state":"SETUP_GRANT_STATE_REVOKED","issued_at":"2026-01-01T00:00:00Z","revoked_at":"2026-01-02T00:00:00Z"}`
	)
	const base = "/v1/policy/setup-grants/"
	answers := map[string]string{
		"GET " + base + "rules":                `{"rules":[` + rule + `],"operations":["` + preview + `","` + create + `"],"revision":"7"}`,
		"POST " + base + "rules/enable":        `{"rules":[` + rule + `],"revision":"8"}`,
		"POST " + base + "rules/disable":       `{"rules":[` + rule + `],"revision":"9"}`,
		"GET " + base + "grants":               `{"grants":[` + grant + `],"next_page_token":"p2"}`,
		"GET " + base + "grants?page_token=p2": `{"grants":[` + strings.Replace(grant, "team_1", "team_2", 1) + `]}`,
		"GET " + base + "grants?include_revoked=true&operation=provisioning%3Adelegate_preview&service_principal=service-flow&team_id=team_1": `{"grants":[` + grant + `]}`,
		"POST " + base + "grants/revoke":      `{"grant":` + grant + `}`,
		"POST " + base + "grants/bulk-revoke": `{"revoked_count":3}`,
	}
	var requests []string
	var body map[string]any
	var stale bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.RequestURI()
		requests = append(requests, key)
		if r.Method == http.MethodPost {
			body = nil
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("%s: %v", key, err)
			}
		}
		if stale && strings.HasSuffix(key, "enable") {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"code":"PROVISIONING_ERROR_CODE_POLICY_REVISION_STALE","message":"The rules changed. Load them again."}`)
			return
		}
		answer, ok := answers[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()

	run := func(args string) (string, error) {
		requests, body = nil, nil
		var opts cliclient.Options
		parent := &cobra.Command{Use: "policy", SilenceUsage: true, SilenceErrors: true}
		parent.PersistentFlags().String("db", "", "")
		cliclient.RegisterPersistentFlags(parent, &opts)
		parent.AddCommand(NewPolicySetupGrantsCmd(&opts))
		var out bytes.Buffer
		parent.SetOut(&out)
		parent.SetErr(io.Discard)
		parent.SetArgs(append([]string{"--url", srv.URL, "setup-grants"}, strings.Fields(args)...))
		err := parent.Execute()
		return out.String(), err
	}

	const change = "--service service-flow --operation " + preview
	ops := func(names ...any) []any { return names }
	for _, c := range []struct {
		args     string
		requests []string
		body     map[string]any
		out      string
	}{
		{"rules", []string{"GET " + base + "rules"}, nil, "suspended\tafter_seq=4\tactive_grants=2\treason=epoch_changed\n"},
		{"rules", []string{"GET " + base + "rules"}, nil, "available operations (2):\n  " + preview + "\n  " + create + "\n"},
		{"rules --json", []string{"GET " + base + "rules"}, nil, `"state": "SETUP_GRANT_RULE_STATE_SUSPENDED"`},
		{"enable " + change + " --operation " + create + " --note why", []string{"GET " + base + "rules", "POST " + base + "rules/enable"},
			map[string]any{"service_principal": "service-flow", "operations": ops(preview, create), "base_revision": "7", "note": "why"}, "revision: 8\n"},
		{"enable " + change + " --base-revision 0 --json", []string{"POST " + base + "rules/enable"},
			map[string]any{"service_principal": "service-flow", "operations": ops(preview), "base_revision": "0"}, `"revision": "8"`},
		{"disable " + change + " --note why", []string{"POST " + base + "rules/disable"},
			map[string]any{"service_principal": "service-flow", "operations": ops(preview), "note": "why"}, "revision: 9\n"},
		{"disable " + change + " --json", []string{"POST " + base + "rules/disable"},
			map[string]any{"service_principal": "service-flow", "operations": ops(preview)}, `"revision": "9"`},
		{"list", []string{"GET " + base + "grants", "GET " + base + "grants?page_token=p2"}, nil, "grants (2):\n"},
		{"list --json", []string{"GET " + base + "grants", "GET " + base + "grants?page_token=p2"}, nil, `"team_id": "team_2"`},
		{"list --service service-flow --team team_1 --include-revoked --operation " + preview,
			[]string{"GET " + base + "grants?include_revoked=true&operation=provisioning%3Adelegate_preview&service_principal=service-flow&team_id=team_1"}, nil,
			"revoked\tissued=2026-01-01T00:00:00Z\trevoked=2026-01-02T00:00:00Z\n"},
		{"revoke --team team_1 --note why " + change, []string{"POST " + base + "grants/revoke"},
			map[string]any{"service_principal": "service-flow", "operation": preview, "team_id": "team_1", "note": "why"}, "team_1\t" + preview + "\trevoked"},
		{"revoke --team team_1 --json " + change, []string{"POST " + base + "grants/revoke"},
			map[string]any{"service_principal": "service-flow", "operation": preview, "team_id": "team_1"}, `"state": "SETUP_GRANT_STATE_REVOKED"`},
		{"bulk-revoke --team team_1 --team team_2 " + change, []string{"POST " + base + "grants/bulk-revoke"},
			map[string]any{"service_principal": "service-flow", "operations": ops(preview), "team_ids": ops("team_1", "team_2")}, "Revoked 3 grants of service-flow\n"},
		{"bulk-revoke --all-teams --json --note why " + change, []string{"POST " + base + "grants/bulk-revoke"},
			map[string]any{"service_principal": "service-flow", "operations": ops(preview), "all_teams": true, "note": "why"}, `"revoked_count": 3`},
	} {
		out, err := run(c.args)
		if err != nil || !slices.Equal(requests, c.requests) || !strings.Contains(out, c.out) {
			t.Errorf("%s: requests %q, output %q, %v", c.args, requests, out, err)
		}
		got := maps.Clone(body)
		if key, ok := got["idempotency_key"].(string); ok != strings.Contains(c.requests[len(c.requests)-1], "/rules/") || ok && key == "" {
			t.Errorf("%s: idempotency_key %q", c.args, key)
		}
		delete(got, "idempotency_key")
		if len(got)+len(c.body) > 0 && !reflect.DeepEqual(got, c.body) {
			t.Errorf("%s: body %v, want %v", c.args, got, c.body)
		}
		if strings.Contains(c.args, "--json") && !json.Valid([]byte(out)) {
			t.Errorf("%s: not JSON: %q", c.args, out)
		}
	}

	// Refused before anything is sent.
	for _, args := range []string{
		"enable --service service-flow", "enable --operation " + preview, "disable --service service-flow",
		"revoke " + change, "bulk-revoke " + change, "bulk-revoke --all-teams=false " + change,
		"bulk-revoke --all-teams --team team_1 " + change, "bulk-revoke --team= " + change, "rules --db x.db",
	} {
		if _, err := run(args); err == nil || len(requests) > 0 {
			t.Errorf("%s: requests %q, %v", args, requests, err)
		}
	}

	stale = true
	if _, err := run("enable " + change); err == nil || !strings.Contains(err.Error(), "The rules changed") {
		t.Errorf("stale revision: %v", err)
	}
}
