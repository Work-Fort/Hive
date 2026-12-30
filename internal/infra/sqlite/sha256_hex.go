// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"fmt"

	"modernc.org/sqlite"
)

// sha256_hex(text) is the SHA-256 of text in lowercase hex. Migration 071 needs
// it. It is registered for every connection of the driver.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("sha256_hex", 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			text, ok := args[0].(string)
			if !ok {
				return nil, fmt.Errorf("sha256_hex: want text, got %T", args[0])
			}
			sum := sha256.Sum256([]byte(text))
			return hex.EncodeToString(sum[:]), nil
		})
}
