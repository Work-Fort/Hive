// SPDX-License-Identifier: Apache-2.0

// Package id generates the IDs of Hive's records.
package id

import (
	"crypto/rand"
	"fmt"
)

// New generates a prefixed random ID: "<prefix>_<16 hex chars>".
// Prefixes: tm (team), rl (role), ag (agent), doc (document), tk (task).
func New(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return fmt.Sprintf("%s_%x", prefix, b)
}
