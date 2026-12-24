// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"gitea.dev/models/db"
	org_model "gitea.dev/models/organization"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/glob"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"

	"github.com/dlclark/regexp2/v2"
)

// These limits bound the work to parse a CODEOWNERS file, far above what real files use.
const (
	maxCodeOwnerRules       = 20000
	maxCodeOwnerPatternCost = 1 << 30 // sum of the squared pattern lengths, regexp2 needs up to 2ns for each to compile nested groups
	maxCodeOwnerNames       = 10000   // distinct users and organizations
	maxCodeOwnerReferences  = 100000  // summed over all rules, because the owners of a section are repeated for each of its rules
	maxCodeOwnerWarnings    = 100
)

// GetCodeOwnersFromContent returns the code owners configuration
// Return empty slice if files missing
// Return warning messages on parsing errors
// We're trying to do the best we can when parsing a file.
// Invalid lines are skipped. Non-existent users and teams too.
// A file exceeding a limit is an error, because skipping its rules would silently drop required reviews.
func GetCodeOwnersFromContent(ctx context.Context, data string) (rules []*CodeOwnerRule, warnings []string, err error) {
	lines, err := parseCodeOwnerLines(data)
	if err != nil {
		return nil, nil, err
	}
	lookup, err := loadCodeOwners(ctx, lines)
	if err != nil {
		return nil, nil, err
	}
	for _, line := range lines {
		lineWarnings := line.warnings
		if len(line.tokens) > 0 {
			rule, ruleWarnings := parseCodeOwnersLine(line.tokens, lookup)
			lineWarnings = append(lineWarnings, ruleWarnings...)
			if rule != nil {
				rule.LineNum, rule.Section, rule.ReviewRequest = line.num, line.section, line.reviewRequest
				rules = append(rules, rule)
			}
		}
		for _, warning := range lineWarnings[:min(len(lineWarnings), maxCodeOwnerWarnings-len(warnings))] {
			warnings = append(warnings, fmt.Sprintf("Line: %d: %s", line.num, util.EllipsisDisplayString(warning, 1024)))
		}
	}
	return rules, warnings, nil
}

type codeOwnerLine struct {
	num           int
	section       string
	reviewRequest optional.Option[bool]
	tokens        []string // the pattern and its owners, empty if the line has no rule
	warnings      []string
}

func parseCodeOwnerLines(data string) (lines []*codeOwnerLine, err error) {
	globalReview := optional.None[bool]()
	sectionReview := optional.None[bool]()
	section := ""
	var owners []string

	ruleCount, referenceCount := 0, 0
	var patternCost int64 // 64-bit, the squared pattern length overflows int on 32-bit builds
	lineNum := 0
	for text := range strings.SplitSeq(data, "\n") {
		lineNum++
		text, reviewRequest, warnings := parseCodeOwnerAnnotation(text)
		line := &codeOwnerLine{num: lineNum, warnings: warnings}
		if len(warnings) > 0 {
			lines = append(lines, line)
		}
		text = strings.TrimSpace(text)
		if text == "" {
			if reviewRequest.Has() {
				globalReview = reviewRequest
			}
			continue
		}

		// To support section headers, there could be an edge case for end users:
		// `[a-z] @user` now becomes a section header instead of a rule, but it is really rare to happen.
		// A workaround is to use `/[a-z] @user` to make it a rule.
		if strings.HasPrefix(text, "[") {
			if end := strings.IndexByte(text, ']'); end > 1 && (end == len(text)-1 || text[end+1] == ' ' || text[end+1] == '\t') {
				section = text[1:end]
				owners = TokenizeCodeOwnersLine(text[end+1:])
				sectionReview = reviewRequest
				continue
			}
		}
		tokens := TokenizeCodeOwnersLine(text)
		if len(tokens) == 0 {
			continue
		}
		if len(warnings) == 0 {
			lines = append(lines, line)
		}
		if len(tokens) == 1 {
			tokens = append(tokens, owners...)
		}
		if len(tokens) == 1 {
			line.warnings = append(line.warnings, "incorrect format")
			continue
		}

		ruleCount++
		patternCost += int64(len(tokens[0])) * int64(len(tokens[0]))
		referenceCount += len(tokens) - 1
		switch {
		case ruleCount > maxCodeOwnerRules:
			return nil, util.ErrorWrap(util.ErrUnprocessableContent, "CODEOWNERS file exceeds the maximum of %d rules in line %d", maxCodeOwnerRules, lineNum)
		case patternCost > maxCodeOwnerPatternCost:
			return nil, util.ErrorWrap(util.ErrUnprocessableContent, "CODEOWNERS file has too many long patterns up to line %d", lineNum)
		case referenceCount > maxCodeOwnerReferences:
			return nil, util.ErrorWrap(util.ErrUnprocessableContent, "CODEOWNERS file exceeds the maximum of %d owners for all rules in line %d", maxCodeOwnerReferences, lineNum)
		}

		line.section, line.tokens, line.reviewRequest = section, tokens, reviewRequest
		if !line.reviewRequest.Has() {
			line.reviewRequest = sectionReview
		}
		if !line.reviewRequest.Has() {
			line.reviewRequest = globalReview
		}
	}
	return lines, nil
}

type codeOwnerLookup struct {
	users map[string]*user_model.User          // by lower name, including organizations
	teams map[int64]map[string]*org_model.Team // by organization ID and exact name
}

func loadCodeOwners(ctx context.Context, lines []*codeOwnerLine) (*codeOwnerLookup, error) {
	userNames, orgNames := make(container.Set[string]), make(container.Set[string])
	for _, line := range lines {
		for _, name := range line.tokens[min(len(line.tokens), 1):] {
			if strings.ContainsRune(name, 0) {
				continue // PostgreSQL refuses the query
			}
			userName, _, isTeam := strings.Cut(strings.ToLower(strings.TrimPrefix(name, "@")), "/")
			userNames.Add(userName)
			if isTeam {
				orgNames.Add(userName)
			}
		}
		if len(userNames) > maxCodeOwnerNames {
			return nil, util.ErrorWrap(util.ErrUnprocessableContent, "CODEOWNERS file exceeds the maximum of %d different owners", maxCodeOwnerNames)
		}
	}
	lookup := &codeOwnerLookup{
		users: make(map[string]*user_model.User, len(userNames)),
		teams: make(map[int64]map[string]*org_model.Team),
	}
	var orgIDs []int64
	for chunk := range slices.Chunk(userNames.Values(), db.DefaultMaxInSize) {
		var users []*user_model.User
		if err := db.GetEngine(ctx).In("lower_name", chunk).Find(&users); err != nil {
			return nil, fmt.Errorf("loadCodeOwners: %w", err)
		}
		for _, user := range users {
			lookup.users[user.LowerName] = user
			if user.IsOrganization() && orgNames.Contains(user.LowerName) {
				orgIDs = append(orgIDs, user.ID)
				lookup.teams[user.ID] = make(map[string]*org_model.Team)
			}
		}
	}
	for chunk := range slices.Chunk(orgIDs, db.DefaultMaxInSize) {
		teams, err := org_model.GetTeamsByOrgIDs(ctx, chunk)
		if err != nil {
			return nil, fmt.Errorf("loadCodeOwners: %w", err)
		}
		for _, team := range teams {
			lookup.teams[team.OrgID][team.Name] = team
		}
	}
	return lookup, nil
}

// codeOwnerMatchTimeout bounds a single pattern match so a crafted pattern
// cannot stall via catastrophic backtracking. See also the aggregate budget
// enforced by the caller across the whole rules×files match loop.
const codeOwnerMatchTimeout = 150 * time.Millisecond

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

func parseCodeOwnersLine(tokens []string, lookup *codeOwnerLookup) (rule *CodeOwnerRule, warnings []string) {
	rule = &CodeOwnerRule{Negative: strings.HasPrefix(tokens[0], "!")}

	// Strip leading "!" for negative rules, then strip leading "/" since
	// git returns relative paths (e.g. "docs/foo.md" not "/docs/foo.md")
	// and the regex is already anchored with ^...$, so the "/" is redundant.
	pattern := strings.TrimPrefix(tokens[0], "!")
	pattern = strings.TrimPrefix(pattern, "/")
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

	for _, user := range tokens[1:] {
		user = strings.TrimPrefix(user, "@")

		// Only @org/team can contain slashes
		if strings.Contains(user, "/") {
			s := strings.Split(user, "/")
			if len(s) != 2 {
				warnings = append(warnings, "incorrect codeowner group: "+user)
				continue
			}
			orgName := s[0]
			teamName := s[1]

			org := lookup.users[strings.ToLower(orgName)]
			if org == nil || !org.IsOrganization() {
				warnings = append(warnings, "incorrect codeowner organization: "+user)
				continue
			}

			if team := lookup.teams[org.ID][teamName]; team != nil {
				rule.Teams = append(rule.Teams, team)
			}
		} else {
			u := lookup.users[strings.ToLower(user)]
			if u == nil {
				warnings = append(warnings, "incorrect codeowner user: "+user)
				continue
			}
			rule.Users = append(rule.Users, u)
		}
	}

	if len(rule.Users) == 0 && len(rule.Teams) == 0 {
		warnings = append(warnings, "no users/groups matched")
		return nil, warnings
	}

	return rule, warnings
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
