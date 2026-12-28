// SPDX-License-Identifier: Apache-2.0
package daemon

import "github.com/Work-Fort/Hive/internal/id"

// NewID generates a prefixed random ID (see id.New).
func NewID(prefix string) string { return id.New(prefix) }
