// SPDX-License-Identifier: Apache-2.0
package domain

import "context"

// SmallCountBucket is the range of a count of people or agents. Usage reads
// answer with a range so that the exact count never leaves Hive.
type SmallCountBucket int

// The limits of a bucket never change. The zero value is no bucket at all.
const (
	SmallCountZero          SmallCountBucket = iota + 1 // exactly 0
	SmallCountOneToFive                                 // 1 to 5
	SmallCountSixToTwenty                               // 6 to 20
	SmallCountTwentyOnePlus                             // 21 or more
)

// SmallCountBucketOf returns the bucket of the count n.
func SmallCountBucketOf(n int) SmallCountBucket {
	switch {
	case n <= 0:
		return SmallCountZero
	case n <= 5:
		return SmallCountOneToFive
	case n <= 20:
		return SmallCountSixToTwenty
	default:
		return SmallCountTwentyOnePlus
	}
}

// UsageStore counts what the usage snapshot reports.
type UsageStore interface {
	// CountAgents counts all agents, also disabled ones and ones without a
	// team.
	CountAgents(ctx context.Context) (int, error)
}
