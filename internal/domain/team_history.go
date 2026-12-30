// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// TeamCreationCheckpoint is the team creation history at one number, with the
// tip of the history from the same snapshot.
type TeamCreationCheckpoint struct {
	// Epoch identifies the database that the history belongs to.
	Epoch string
	// Watermark is the number of the last team ever created, deleted ones
	// included; 0 when there was none.
	Watermark int64
	// WatermarkDigest is the history digest at Watermark.
	WatermarkDigest string
	// Seq is the number asked for and Digest the history digest there.
	Seq    int64
	Digest string
}

// TeamHistoryGenesis is the history digest before the first team. Migration 071
// computes the same.
func TeamHistoryGenesis(epoch string) string {
	return sha256Hex("workfort-hive-team-history-v1:" + epoch + ":0")
}

// NextTeamHistoryDigest is the history digest of the team created as number seq,
// where prev is the digest at seq-1. Migration 071 computes the same.
func NextTeamHistoryDigest(prev string, seq int64, teamID string) string {
	return sha256Hex(prev + ":" + strconv.FormatInt(seq, 10) + ":" + teamID)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
