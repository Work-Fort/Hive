// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"math"
	"testing"
)

func TestSmallCountBucketOf(t *testing.T) {
	for n, want := range map[int]SmallCountBucket{
		0: SmallCountZero,
		1: SmallCountOneToFive, 5: SmallCountOneToFive,
		6: SmallCountSixToTwenty, 20: SmallCountSixToTwenty,
		21: SmallCountTwentyOnePlus, 1000: SmallCountTwentyOnePlus, math.MaxInt: SmallCountTwentyOnePlus,
	} {
		if got := SmallCountBucketOf(n); got != want {
			t.Errorf("SmallCountBucketOf(%d) = %d, want %d", n, got, want)
		}
	}
}
