// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues

import (
	"context"
	"fmt"
	"strings"
	"time"

	org_model "gitea.dev/models/organization"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/glob"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"

	"github.com/dlclark/regexp2/v2"
)

// GetCodeOwnersFromContent returns the code owners configuration
// Return empty slice if files missing
// Return warning messages on parsing errors
// We're trying to do the best we can when parsing a file.
// Invalid lines are skipped. Non-existent users and teams too.
func GetCodeOwnersFromContent(ctx context.Context, data string) (rules []*CodeOwnerRule, warnings []string, err error) {
	globalReview := optional.None[bool]()
	sectionReview := optional.None[bool]()
	section := ""
	var sectionOwners *CodeOwnerRule
	owners := map[string]*codeOwner{}

	lineNum := 0
	for line := range strings.SplitSeq(data, "\n") {
		lineNum++
		line, reviewRequest, annotationWarnings := parseCodeOwnerAnnotation(line)
		for _, warning := range annotationWarnings {
			warnings = append(warnings, fmt.Sprintf("Line: %d: %s", lineNum, warning))
		}
		line = strings.TrimSpace(line)
		if line == "" {
			if reviewRequest.Has() {
				globalReview = reviewRequest
			}
			continue
		}

		// To support section headers, there could be an edge case for end users:
		// `[a-z] @user` now becomes a section header instead of a rule, but it is really rare to happen.
		// A workaround is to use `/[a-z] @user` to make it a rule.
		if heading := line; strings.HasPrefix(heading, "[") {
			if end := strings.IndexByte(heading, ']'); end > 1 && (end == len(heading)-1 || heading[end+1] == ' ' || heading[end+1] == '\t') {
				section = heading[1:end]
				sectionOwners = nil
				if names := TokenizeCodeOwnersLine(heading[end+1:]); len(names) > 0 {
					sectionOwners = &CodeOwnerRule{}
					for _, w := range sectionOwners.loadOwners(ctx, names, owners) {
						warnings = append(warnings, fmt.Sprintf("Line: %d: %s", lineNum, w))
					}
				}
				sectionReview = reviewRequest
				continue
			}
		}
		tokens := TokenizeCodeOwnersLine(line)
		if len(tokens) == 0 {
			continue
		}
		if len(tokens) == 1 && sectionOwners == nil {
			warnings = append(warnings, fmt.Sprintf("Line: %d: incorrect format", lineNum))
			continue
		}
		rule, wr := parseCodeOwnersLine(ctx, tokens, sectionOwners, owners)
		for _, w := range wr {
			warnings = append(warnings, fmt.Sprintf("Line: %d: %s", lineNum, w))
		}
		if rule == nil {
			continue
		}
		rule.LineNum = lineNum

		rule.Section = section
		rule.ReviewRequest = reviewRequest
		if !rule.ReviewRequest.Has() {
			rule.ReviewRequest = sectionReview
		}
		if !rule.ReviewRequest.Has() {
			rule.ReviewRequest = globalReview
		}
		rules = append(rules, rule)
	}

	if len(owners) > MaxCodeOwnerNames {
		return nil, nil, util.ErrorWrap(util.ErrUnprocessableContent, "CODEOWNERS file has more than %d distinct owners", MaxCodeOwnerNames)
	}
	return rules, warnings, nil
}

// codeOwnerMatchTimeout bounds a single pattern match so a crafted pattern
// cannot stall via catastrophic backtracking. See also the aggregate budget
// enforced by the caller across the whole rules×files match loop.
const codeOwnerMatchTimeout = 150 * time.Millisecond

const codeOwnerMaxPatternLength = 1024 // bounds compiling, which the match timeout doesn't cover and is quadratic in lookaround nesting

// MaxCodeOwnerNames bounds the owner lookups of a CODEOWNERS file, the largest public ones have about 6000 distinct owners
var MaxCodeOwnerNames = 10000

type CodeOwnerRule struct {
	LineNum       int
	Section       string
	ReviewRequest optional.Option[bool]

	Rule     *regexp2.Regexp // it supports negative lookahead, does better for end users
	Negative bool

	// TODO: these objects should not be loaded here, but rather lazily when needed.
	// The parsed rule should only contain the user/team names.
	Users []*user_model.User
	Teams []*org_model.Team
}

func parseCodeOwnersLine(ctx context.Context, tokens []string, sectionOwners *CodeOwnerRule, owners map[string]*codeOwner) (rule *CodeOwnerRule, warnings []string) {
	rule = &CodeOwnerRule{Negative: strings.HasPrefix(tokens[0], "!")}

	// Strip leading "!" for negative rules, then strip leading "/" since
	// git returns relative paths (e.g. "docs/foo.md" not "/docs/foo.md")
	// and the regex is already anchored with ^...$, so the "/" is redundant.
	pattern := strings.TrimPrefix(tokens[0], "!")
	pattern = strings.TrimPrefix(pattern, "/")
	if len(pattern) > codeOwnerMaxPatternLength {
		return nil, []string{fmt.Sprintf("incorrect codeowner pattern: longer than %d bytes", codeOwnerMaxPatternLength)}
	}
	expr := fmt.Sprintf("^%s$", pattern)

	// To make life easier, we support glob expressions if the pattern contains a "*" or "/*" (e.g. "*.md" or "docs/*.md")
	// However, "src/test\\..*\\.js" is still the only way because "src/test.*.js" can't be used as a glob at the moment.
	// TODO: In the future, maybe it's better to introduce a new annotation to specify the pattern type, e.g.: "pattern-syntax=glob" or "pattern-syntax=regexp"
	if strings.HasPrefix(pattern, "*") || strings.Contains(pattern, "/*") {
		compiled, compileErr := glob.CompileToRegexp(pattern)
		if compileErr != nil {
			return nil, []string{fmt.Sprintf("incorrect codeowner glob: %s", compileErr)}
		}
		expr = compiled.String()
	}

	var err error
	rule.Rule, err = regexp2.Compile(expr, regexp2.None)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("incorrect codeowner regexp: %s", err))
		return nil, warnings
	}

	// Bound matching time so user-supplied patterns cannot stall PR creation via catastrophic backtracking.
	rule.Rule.MatchTimeout = codeOwnerMatchTimeout

	if len(tokens) == 1 {
		rule.Users, rule.Teams = sectionOwners.Users, sectionOwners.Teams
	} else {
		warnings = rule.loadOwners(ctx, tokens[1:], owners)
	}

	if len(rule.Users) == 0 && len(rule.Teams) == 0 {
		warnings = append(warnings, "no users/groups matched")
		return nil, warnings
	}

	return rule, warnings
}

type codeOwner struct {
	user    *user_model.User
	team    *org_model.Team
	warning string
}

func (rule *CodeOwnerRule) loadOwners(ctx context.Context, names []string, owners map[string]*codeOwner) (warnings []string) {
	for _, name := range names {
		name = strings.TrimPrefix(name, "@")
		owner, ok := owners[name]
		if !ok {
			owner = &codeOwner{}
			if len(owners) < MaxCodeOwnerNames { // past it the whole file fails, so skip the lookups
				owner = loadCodeOwner(ctx, name)
			}
			owners[name] = owner
		}
		if owner.warning != "" {
			warnings = append(warnings, owner.warning)
		}
		if owner.user != nil {
			rule.Users = append(rule.Users, owner.user)
		}
		if owner.team != nil {
			rule.Teams = append(rule.Teams, owner.team)
		}
	}
	return warnings
}

func loadCodeOwner(ctx context.Context, name string) *codeOwner {
	orgName, teamName, isTeam := strings.Cut(name, "/") // only @org/team can contain slashes
	if !isTeam {
		u, err := user_model.GetUserByName(ctx, name)
		if err != nil {
			return &codeOwner{warning: "incorrect codeowner user: " + name}
		}
		return &codeOwner{user: u}
	}
	if strings.Contains(teamName, "/") {
		return &codeOwner{warning: "incorrect codeowner group: " + name}
	}
	org, err := org_model.GetOrgByName(ctx, orgName)
	if err != nil {
		return &codeOwner{warning: "incorrect codeowner organization: " + name}
	}
	team, err := org.GetTeam(ctx, teamName)
	if org_model.IsErrTeamNotExist(err) {
		return &codeOwner{}
	} else if err != nil {
		return &codeOwner{warning: "incorrect codeowner team: " + name}
	} else if team.Name != teamName { // team names match case-sensitively, the lookup doesn't
		return &codeOwner{}
	}
	return &codeOwner{team: team}
}

func TokenizeCodeOwnersLine(line string) (tokens []string) {
	line = strings.TrimSpace(line)
	line = strings.ReplaceAll(line, "\t", " ")
	if line == "" {
		return nil
	}

	escape := false
	var token strings.Builder
	for _, char := range line {
		if escape {
			token.WriteRune(char)
			escape = false
		} else if char == '\\' {
			escape = true
		} else if char == '#' {
			break
		} else if char == ' ' {
			if token.Len() > 0 {
				tokens = append(tokens, token.String())
				token.Reset()
			}
		} else {
			token.WriteRune(char)
		}
	}

	if token.Len() > 0 {
		tokens = append(tokens, token.String())
	}

	return tokens
}

func parseCodeOwnerAnnotation(line string) (string, optional.Option[bool], []string) {
	escape := false
	for i := 0; i < len(line); i++ {
		if escape {
			escape = false
			continue
		}
		if line[i] == '\\' {
			escape = true
			continue
		}
		if line[i] != '#' {
			continue
		}
		review := optional.None[bool]()
		var warnings []string
		if strings.HasPrefix(line[i:], "##") {
			annotation, _, _ := strings.Cut(line[i+2:], "#")
			for field := range strings.FieldsSeq(annotation) {
				key, value, ok := strings.Cut(field, "=")
				if key != "review-request" {
					warnings = append(warnings, "unknown codeowner annotation: "+key)
					continue
				}
				if !ok || (value != "true" && value != "false") {
					warnings = append(warnings, "incorrect review-request annotation: "+field)
					continue
				}
				review = optional.Some(value == "true")
			}
		}
		return line[:i], review, warnings
	}
	return line, optional.None[bool](), nil
}
