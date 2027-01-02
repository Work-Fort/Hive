// SPDX-License-Identifier: Apache-2.0
package embed

import "time"

// SetJWKSRefresh makes a module fetch the signing keys every d.
func (cfg *Config) SetJWKSRefresh(d time.Duration) { cfg.jwksRefresh = d }
