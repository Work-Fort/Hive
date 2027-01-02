// SPDX-License-Identifier: Apache-2.0
package transfer_test

// errOf drops the document that a write returns, where a test only needs its
// error.
func errOf[T any](_ T, err error) error { return err }
