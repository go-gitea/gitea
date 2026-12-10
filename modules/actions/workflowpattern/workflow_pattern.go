// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package workflowpattern

import (
	"strings"

	"gitea.dev/modules/glob"
)

type WorkflowPattern struct {
	negative      bool
	glob          glob.Glob
	patternLength int
}

func CompilePatterns(patterns ...string) ([]*WorkflowPattern, error) {
	ret := make([]*WorkflowPattern, 0, len(patterns))
	for _, pattern := range patterns {
		cp, err := glob.CompileWorkflow(pattern)
		if err != nil {
			return nil, err
		}
		ret = append(ret, &WorkflowPattern{glob: cp, negative: strings.HasPrefix(pattern, "!"), patternLength: len(pattern)})
	}
	return ret, nil
}

// Skip returns true if the workflow should be skipped per paths/branches semantics.
func Skip(sequence []*WorkflowPattern, input []string, budget *glob.MatchBudget) bool {
	for _, file := range input {
		shouldSkip := true
		for _, item := range sequence {
			if budget != nil && !budget.Charge(item.patternLength, len(file)) {
				return false
			}
			if item.glob.Match(file) != item.negative {
				shouldSkip = item.negative
			}
		}
		if !shouldSkip {
			return false
		}
	}
	return len(sequence) > 0
}

// Filter returns true if the workflow should be skipped per paths-ignore/branches-ignore semantics.
func Filter(sequence []*WorkflowPattern, input []string, budget *glob.MatchBudget) bool {
	for _, file := range input {
		anyMatched := false
		for _, item := range sequence {
			if budget != nil && !budget.Charge(item.patternLength, len(file)) {
				return false
			}
			if anyMatched = item.glob.Match(file); anyMatched {
				break
			}
		}
		if !anyMatched {
			return false
		}
	}
	return len(sequence) != 0
}
