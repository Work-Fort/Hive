// SPDX-License-Identifier: Apache-2.0
//go:build race

package rollout_test

// raceOn is set when the tests run with the race detector, which makes them
// too slow for wall clock limits.
const raceOn = true
