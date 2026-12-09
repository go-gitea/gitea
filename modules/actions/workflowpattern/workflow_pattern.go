// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package workflowpattern

import (
	"fmt"
	"strings"
	"time"

	"gitea.dev/modules/glob"
)

// the pusher controls patterns and inputs, one match costs up to "pattern length * input length"
const (
	maxPatternLength = 1024
	maxInputLength   = 4096 // PATH_MAX, no path that can be checked out is longer
	maxMatchDuration = time.Second
)

type WorkflowPattern struct {
	negative bool
	glob     glob.Glob
}

func CompilePatterns(patterns ...string) ([]*WorkflowPattern, error) {
	ret := make([]*WorkflowPattern, 0, len(patterns))
	for _, pattern := range patterns {
		if len(pattern) > maxPatternLength {
			return nil, fmt.Errorf("workflow pattern is longer than %d bytes", maxPatternLength)
		}
		cp, err := glob.CompileWorkflow(pattern)
		if err != nil {
			return nil, err
		}
		ret = append(ret, &WorkflowPattern{glob: cp, negative: strings.HasPrefix(pattern, "!")})
	}
	return ret, nil
}

// Matcher bounds the matching time summed over its calls, once exceeded nothing is skipped as skipped workflows pass required checks
type Matcher struct {
	spent time.Duration
}

func (m *Matcher) Exceeded() bool {
	return m.spent > maxMatchDuration
}

func (m *Matcher) match(item *WorkflowPattern, input string) bool {
	start := time.Now()
	defer func() { m.spent += time.Since(start) }()
	return item.glob.Match(input)
}

// Skip returns true if the workflow should be skipped per paths/branches semantics.
func (m *Matcher) Skip(sequence []*WorkflowPattern, input []string) bool {
	allSkipped := true
	for _, file := range input {
		shouldSkip := true
		for _, item := range sequence {
			if len(file) > maxInputLength || m.Exceeded() {
				return false
			}
			if item.negative {
				// "!README.md" doesn't match "README.md", so "README.md" should be skipped
				// "!README.md" matches "help.md" but it shouldn't affect "skip or not", because "help.md" might have been skipped by other rules like "docs/*.md"
				if !m.match(item, file) {
					shouldSkip = true
				}
			} else if m.match(item, file) {
				// if "*.md" matches "help.md" so it shouldn't be skipped
				shouldSkip = false
			}
		}
		allSkipped = allSkipped && shouldSkip
	}
	return len(sequence) > 0 && allSkipped
}

// Filter returns true if the workflow should be skipped per paths-ignore/branches-ignore semantics.
func (m *Matcher) Filter(sequence []*WorkflowPattern, input []string) bool {
	for _, file := range input {
		anyMatched := false
		for _, item := range sequence {
			if len(file) > maxInputLength || m.Exceeded() {
				return false
			}
			if anyMatched = m.match(item, file); anyMatched {
				break
			}
		}
		if !anyMatched {
			return false
		}
	}
	return len(sequence) != 0
}
