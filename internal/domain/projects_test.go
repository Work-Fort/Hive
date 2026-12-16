// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateProjectName(t *testing.T) {
	for _, name := range []string{"sharkfin", "hive", "a", "web-ui", "x2"} {
		if err := ValidateProjectName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"", "Shark", "-a", "a-", "a b", strings.Repeat("a", 65)} {
		if err := ValidateProjectName(name); !errors.Is(err, ErrInvalidProject) {
			t.Errorf("%q: err = %v, want ErrInvalidProject", name, err)
		}
	}
	err := ValidateProjectName("me")
	if !errors.Is(err, ErrInvalidProject) || !strings.Contains(err.Error(), "reserved") {
		t.Errorf("me: err = %v, want reserved", err)
	}
}

func TestProjectPrefix(t *testing.T) {
	for name, want := range map[string]string{
		"sharkfin-dev": "sharkfin", "agent-hive-claude": "hive", "workfort": "", "me-dev": "",
	} {
		if got := ProjectPrefix(name); got != want {
			t.Errorf("ProjectPrefix(%q) = %q, want %q", name, got, want)
		}
	}
}
