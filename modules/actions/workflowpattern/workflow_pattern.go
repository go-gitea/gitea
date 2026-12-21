// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package workflowpattern

import (
	"strings"
	"unicode/utf8"

	"gitea.dev/modules/glob"
)

type WorkflowPattern struct {
	negative      bool
	glob          glob.Glob
	literalPrefix string
	patternLength int
}

func CompilePatterns(patterns ...string) ([]*WorkflowPattern, error) {
	ret := make([]*WorkflowPattern, 0, len(patterns))
	for _, pattern := range patterns {
		cp, err := glob.CompileWorkflow(pattern)
		if err != nil {
			return nil, err
		}
		positive, negative := strings.CutPrefix(pattern, "!")
		ret = append(ret, &WorkflowPattern{glob: cp, negative: negative, literalPrefix: getLiteralPrefix(positive), patternLength: len(pattern)})
	}
	return ret, nil
}

// getLiteralPrefix returns the text that everything matched by the pattern starts with
func getLiteralPrefix(pattern string) string {
	end := strings.IndexAny(pattern, `*?+[{\`)
	if end == -1 {
		return pattern
	}
	if pattern[end] == '?' { // the character before it is optional
		_, size := utf8.DecodeLastRuneInString(pattern[:end])
		end -= size
	}
	return pattern[:end]
}

// match returns ok=false if the budget is used up
func (p *WorkflowPattern) match(input string, budget *glob.MatchBudget) (matched, ok bool) {
	if !strings.HasPrefix(input, p.literalPrefix) {
		return p.negative, budget.Charge(len(p.literalPrefix), 0) // most paths are rejected here, so charge only what it costs
	}
	if !budget.Charge(p.patternLength, len(input)) {
		return false, false
	}
	return p.glob.Match(input), true
}

// Skip returns true if the workflow should be skipped per paths/branches semantics.
func Skip(sequence []*WorkflowPattern, input []string, budget *glob.MatchBudget) bool {
	for _, file := range input {
		shouldSkip := true
		for _, item := range sequence {
			if item.negative == shouldSkip { // can't change the result, so only the loop step is charged
				if !budget.Charge(0, 0) {
					return false
				}
				continue
			}
			matched, ok := item.match(file, budget)
			if !ok {
				return false
			}
			if item.negative {
				// "!README.md" doesn't match "README.md", so "README.md" should be skipped
				// "!README.md" matches "help.md" but it shouldn't affect "skip or not", because "help.md" might have been skipped by other rules like "docs/*.md"
				if !matched {
					shouldSkip = true
				}
			} else if matched {
				// if "*.md" matches "help.md" so it shouldn't be skipped
				shouldSkip = false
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
			matched, ok := item.match(file, budget)
			if !ok {
				return false
			}
			if matched {
				anyMatched = true
				break
			}
		}
		if !anyMatched {
			return false
		}
	}
	return len(sequence) != 0
}
