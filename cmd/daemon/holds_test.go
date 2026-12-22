// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/viper"

	"github.com/Work-Fort/Hive/internal/infra/flow"
)

func TestNewHolds(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	if h, err := newHolds(); err != nil || h != nil {
		t.Fatalf("without --flow-url = %v, %v; want no hold checks", h, err)
	}

	viper.Set("flow-url", "ftp://flow")
	if _, err := newHolds(); err == nil {
		t.Fatal("a non-http flow url was accepted")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"active":false}`))
	}))
	defer srv.Close()
	viper.Set("flow-url", srv.URL)
	h, err := newHolds()
	if err != nil || h == nil {
		t.Fatalf("newHolds = %v, %v", h, err)
	}
	if got := h.ActiveHold(context.Background(), "a1"); got.State != flow.HoldClear {
		t.Fatalf("lookup = %+v", got)
	}

	// A half identity is refused, whichever flags it comes from.
	viper.Set("nexus-client-cert", "/nope.pem")
	if _, err := newHolds(); err == nil {
		t.Fatal("a client certificate without key was accepted")
	}
}
