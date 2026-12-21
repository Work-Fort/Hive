// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"fmt"
	"sort"
	"time"
	"unicode/utf8"
)

// ModelTier says how much structure and memory a model needs: frontier models
// do best with lean context, weaker ones need more loaded up front.
type ModelTier string

const (
	// ModelTierFrontier models get scaffold documents as reference.
	ModelTierFrontier ModelTier = "frontier"
	// ModelTierStandard is the default for models without a tier.
	ModelTierStandard ModelTier = "standard"
	// ModelTierBasic models get scaffold documents loaded, within the budget.
	ModelTierBasic ModelTier = "basic"
)

// ParseModelTier validates a tier; empty means not set and is returned as "".
func ParseModelTier(s string) (ModelTier, error) {
	switch t := ModelTier(s); t {
	case "", ModelTierFrontier, ModelTierStandard, ModelTierBasic:
		return t, nil
	}
	return "", fmt.Errorf("%w: tier %q must be frontier, standard or basic", ErrInvalidProfile, s)
}

// Effective returns the tier, or standard when it is not set.
func (t ModelTier) Effective() ModelTier {
	if t == "" {
		return ModelTierStandard
	}
	return t
}

// DefaultMemoryShare is the share of a model's context window that the memory
// loaded at start may take.
const DefaultMemoryShare = 0.25

// EstimateTokens estimates the tokens of text (characters / 4, rounded up).
func EstimateTokens(text string) int64 {
	return int64((utf8.RuneCountInString(text) + 3) / 4)
}

// DocumentTokens estimates the tokens a document takes in provisioning.
func DocumentTokens(d *Document) int64 {
	return EstimateTokens(d.Title) + EstimateTokens(d.Content)
}

// MemoryBudget returns the most estimated tokens of memory that may load at
// start: floor(window * share). 0 means no budget (unknown window).
func MemoryBudget(contextWindow int64, share float64) int64 {
	if contextWindow <= 0 || share <= 0 {
		return 0
	}
	return int64(float64(contextWindow) * share)
}

// MemoryLevelRank orders the memory levels by priority when scaffold documents
// must be dropped: the most specific level matters most.
type MemoryLevelRank int

const (
	MemoryLevelOrg MemoryLevelRank = iota
	MemoryLevelTeam
	MemoryLevelProject
	MemoryLevelAgent
)

// ScaffoldCandidate is a scaffold document considered for loading.
type ScaffoldCandidate struct {
	ID        string
	Level     MemoryLevelRank
	UpdatedAt time.Time
	Tokens    int64
}

// SelectScaffold decides which scaffold documents load. alwaysTokens is the
// size of the memory that loads regardless (never dropped); budget 0 means no
// budget. Frontier models load none of them: keep and dropped are empty and
// the caller lists them as reference. Otherwise documents are dropped, lowest
// priority first (org, team, project, agent level; oldest first within a
// level), until alwaysTokens plus the kept ones fit the budget. It returns
// the IDs kept, those dropped for the budget, and the estimated tokens loaded.
func SelectScaffold(tier ModelTier, alwaysTokens, budget int64, cands []ScaffoldCandidate) (keep, dropped map[string]bool, tokens int64) {
	keep, dropped = map[string]bool{}, map[string]bool{}
	tokens = alwaysTokens
	if tier.Effective() == ModelTierFrontier {
		return keep, dropped, tokens
	}
	order := append([]ScaffoldCandidate(nil), cands...)
	// Highest priority first: most specific level, then most recently updated.
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Level != order[j].Level {
			return order[i].Level > order[j].Level
		}
		if !order[i].UpdatedAt.Equal(order[j].UpdatedAt) {
			return order[i].UpdatedAt.After(order[j].UpdatedAt)
		}
		return order[i].ID < order[j].ID
	})
	over := false
	for _, c := range order {
		// Once one document does not fit, every lower-priority one is dropped
		// with it, so a bigger, more important document is never dropped for a
		// smaller, less important one.
		if over || (budget > 0 && tokens+c.Tokens > budget) {
			over = true
			dropped[c.ID] = true
			continue
		}
		keep[c.ID] = true
		tokens += c.Tokens
	}
	return keep, dropped, tokens
}
