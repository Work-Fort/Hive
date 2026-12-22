// SPDX-License-Identifier: Apache-2.0
package sqlite

import "testing"

func openPolicyTestStore(t *testing.T) *Store {
	t.Helper()
	return openTestCopy(t)
}
