// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package references

import (
	"bytes"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"gitea.dev/modules/log"
	"gitea.dev/modules/markup/mdstripper"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

var globalVars = sync.OnceValue(func() (ret struct {
	validNamePattern                  *regexp.Regexp
	mentionPattern                    *regexp.Regexp
	issueNumericPattern               *regexp.Regexp
	issueAlphanumericPattern          *regexp.Regexp
	crossReferenceIssueNumericPattern *regexp.Regexp
	crossReferenceCommitPattern       *regexp.Regexp
	timeLogPattern                    *regexp.Regexp
},
) {
	// validNamePattern performs only the most basic validation for user or repository names
	// Repository name should contain only alphanumeric, dash ('-'), underscore ('_') and dot ('.') characters.
	ret.validNamePattern = regexp.MustCompile(`^[a-z0-9_.-]+$`)

	// NOTE: All below regex matching do not perform any extra validation.

	// mentionPattern matches all mentions in the form of "@user" or "@org/team"
	ret.mentionPattern = regexp.MustCompile(`(?:\s|^|\(|\[)(@[-\w][-.\w]*?|@[-\w][-.\w]*?/[-\w][-.\w]*?)(?:\s|$|[:,;.?!](\s|$)|'|\)|\])`)
	// issueNumericPattern matches string that references to a numeric issue, e.g. #1287
	// TODO: REFERENCE-REGEXP-PATTERN: findValidReferenceIndex checks a non-ASCII trailing character
	ret.issueNumericPattern = regexp.MustCompile(`(?:\s|^|\(|\[|\'|\"|[^\x00-\x7f])([#!][0-9]+)(?:\s|$|\)|\]|\'|\"|[:;,.?!]\s|[:;,.?!]$|[^\x00-\x7f])`)
	// issueAlphanumericPattern matches string that references to an alphanumeric issue, e.g. ABC-1234
	ret.issueAlphanumericPattern = regexp.MustCompile(`(?:\s|^|\(|\[|\"|\')([A-Z]{1,10}-[1-9][0-9]*)(?:\s|$|\)|\]|:|\.(\s|$)|\"|\'|,)`)
	// crossReferenceIssueNumericPattern matches string that references a numeric issue in a different repository
	// e.g. org/repo#12345
	// TODO: REFERENCE-REGEXP-PATTERN: findValidReferenceIndex checks a non-ASCII trailing character
	ret.crossReferenceIssueNumericPattern = regexp.MustCompile(`(?:\s|^|\(|\[|[^\x00-\x7f])([0-9a-zA-Z-_\.]+/[0-9a-zA-Z-_\.]+[#!][0-9]+)(?:\s|$|\)|\]|[:;,.?!]\s|[:;,.?!]$|[^\x00-\x7f])`)
	// crossReferenceCommitPattern matches a string that references a commit in a different repository
	// e.g. go-gitea/gitea@d8a994ef, go-gitea/gitea@d8a994ef243349f321568f9e36d5c3f444b99cae (7-40 characters)
	ret.crossReferenceCommitPattern = regexp.MustCompile(`(?:\s|^|\(|\[)([0-9a-zA-Z-_\.]+)/([0-9a-zA-Z-_\.]+)@([0-9a-f]{7,64})(?:\s|$|\)|\]|[:;,.?!]\s|[:;,.?!]$)`)
	// timeLogPattern matches string for time tracking
	ret.timeLogPattern = regexp.MustCompile(`(?:\s|^|\(|\[)(@([0-9]+([\.,][0-9]+)?(w|d|m|h))+)(?:\s|$|\)|\]|[:;,.?!]\s|[:;,.?!]$)`)
	return ret
})

var (
	issueCloseKeywordsPat, issueReopenKeywordsPat *regexp.Regexp
	issueKeywordWindow                            int
	issueKeywordsOnce                             sync.Once

	giteaHostInit         sync.Once
	giteaHost             string
	giteaIssuePullPattern *regexp.Regexp

	actionStrings = []string{
		"none",
		"closes",
		"reopens",
		"neutered",
	}
)

const maxIssueReferences = 1000 // Allow a squash message of 50 commits with 20 references each.

// XRefAction represents the kind of effect a cross reference has once is resolved
type XRefAction int64

const (
	// XRefActionNone means the cross-reference is simply a comment
	XRefActionNone XRefAction = iota // 0
	// XRefActionCloses means the cross-reference should close an issue if it is resolved
	XRefActionCloses // 1
	// XRefActionReopens means the cross-reference should reopen an issue if it is resolved
	XRefActionReopens // 2
	// XRefActionNeutered means the cross-reference will no longer affect the source
	XRefActionNeutered // 3
)

func (a XRefAction) String() string {
	return actionStrings[a]
}

// IssueReference contains an unverified cross-reference to a local issue or pull request
type IssueReference struct {
	Index   int64
	Owner   string
	Name    string
	IsPull  bool
	Action  XRefAction
	TimeLog string
}

func (ref IssueReference) LookupKey() IssueReference {
	ref.TimeLog = ""
	return ref
}

func PrioritizeActions(refs []IssueReference) {
	slices.SortStableFunc(refs, func(a, b IssueReference) int {
		return util.Iif(a.Action == XRefActionNone, 1, 0) - util.Iif(b.Action == XRefActionNone, 1, 0)
	})
}

// RenderizableReference contains an unverified cross-reference to with rendering information
// The IsPull member means that a `!num` reference was used instead of `#num`.
// This kind of reference is used to make pulls available when an external issue tracker
// is used. Otherwise, `#` and `!` are completely interchangeable.
type RenderizableReference struct {
	Issue          string
	Index          int64
	Owner          string
	Name           string
	CommitSha      string
	IsPull         bool
	RefLocation    *RefSpan
	Action         XRefAction
	ActionLocation *RefSpan
}

type rawReference struct {
	index          int64
	owner          string
	name           string
	isPull         bool
	action         XRefAction
	issue          string
	refLocation    *RefSpan
	actionLocation *RefSpan
	timeLog        string
}

func rawToIssueReferenceList(reflist []*rawReference) []IssueReference {
	refarr := make([]IssueReference, len(reflist))
	for i, r := range reflist {
		refarr[i] = IssueReference{
			Index:   r.index,
			Owner:   r.owner,
			Name:    r.name,
			IsPull:  r.isPull,
			Action:  r.action,
			TimeLog: r.timeLog,
		}
	}
	return refarr
}

// RefSpan is the position where the reference was found within the parsed text
type RefSpan struct {
	Start int
	End   int
}

func makeKeywordsPat(words []string) *regexp.Regexp {
	acceptedWords := parseKeywords(words)
	if len(acceptedWords) == 0 {
		// Never match
		return nil
	}
	return regexp.MustCompile(`(?i)(?:\s|^|\(|\[)(` + strings.Join(acceptedWords, `|`) + `):? $`)
}

func parseKeywords(words []string) []string {
	acceptedWords := make([]string, 0, 5)
	wordPat := regexp.MustCompile(`^[\pL]+$`)
	for _, word := range words {
		word = strings.ToLower(strings.TrimSpace(word))
		// Accept Unicode letter class runes (a-z, á, à, ä, )
		if wordPat.MatchString(word) {
			acceptedWords = append(acceptedWords, word)
		} else {
			log.Info("Invalid keyword: %s", word)
		}
	}
	return acceptedWords
}

func newKeywords() {
	issueKeywordsOnce.Do(func() {
		// Delay initialization until after the settings module is initialized
		doNewKeywords(setting.Repository.PullRequest.CloseKeywords, setting.Repository.PullRequest.ReopenKeywords)
	})
}

func doNewKeywords(closeKeywords, reopenKeywords []string) {
	issueCloseKeywordsPat = makeKeywordsPat(closeKeywords)
	issueReopenKeywordsPat = makeKeywordsPat(reopenKeywords)
	issueKeywordWindow = 0
	for _, word := range slices.Concat(closeKeywords, reopenKeywords) {
		issueKeywordWindow = max(issueKeywordWindow, utf8.RuneCountInString(word)*utf8.UTFMax+3) // delimiter, keyword with (?i)-folded runes like ſ for s, ": "
	}
}

// getGiteaHostName returns a normalized string with the local host name, with no scheme or port information
func getGiteaHostName() string {
	giteaHostInit.Do(func() {
		if uapp, err := url.Parse(setting.AppURL); err == nil {
			giteaHost = strings.ToLower(uapp.Host)
			giteaIssuePullPattern = regexp.MustCompile(
				`(\s|^|\(|\[)` +
					regexp.QuoteMeta(strings.TrimSpace(setting.AppURL)) +
					`([0-9a-zA-Z-_\.]+/[0-9a-zA-Z-_\.]+)/` +
					`((?:issues)|(?:pulls))/([0-9]+)(?:\s|$|\)|\]|[:;,.?!]\s|[:;,.?!]$)`)
		} else {
			giteaHost = ""
			giteaIssuePullPattern = nil
		}
	})
	return giteaHost
}

// getGiteaIssuePullPattern
func getGiteaIssuePullPattern() *regexp.Regexp {
	getGiteaHostName()
	return giteaIssuePullPattern
}

// FindAllMentionsMarkdown matches mention patterns in given content and
// returns a list of found unvalidated user names **not including** the @ prefix.
func FindAllMentionsMarkdown(content string) []string {
	bcontent, _ := mdstripper.StripMarkdownBytes([]byte(content))
	locations := FindAllMentionsBytes(bcontent)
	mentions := make([]string, len(locations))
	for i, val := range locations {
		mentions[i] = string(bcontent[val.Start+1 : val.End])
	}
	return mentions
}

// FindAllMentionsBytes matches mention patterns in given content
// and returns a list of locations for the unvalidated user names, including the @ prefix.
func FindAllMentionsBytes(content []byte) []RefSpan {
	// Sadly we can't use FindAllSubmatchIndex because our pattern checks for starting and
	// trailing spaces (\s@mention,\s), so if we get two consecutive references, the space
	// from the second reference will be "eaten" by the first one:
	// ...\s@mention1\s@mention2\s...	--> ...`\s@mention1\s`, (not) `@mention2,\s...`
	ret := make([]RefSpan, 0, 5)
	pos := 0
	for {
		match := globalVars().mentionPattern.FindSubmatchIndex(content[pos:])
		if match == nil {
			break
		}
		ret = append(ret, RefSpan{Start: match[2] + pos, End: match[3] + pos})
		pos += match[3]
	}
	return ret
}

// FindFirstMentionBytes matches the first mention in then given content
// and returns the location of the unvalidated username, including the @ prefix.
func FindFirstMentionBytes(content []byte) (bool, RefSpan) {
	if bytes.IndexByte(content, '@') == -1 { // the regexp is slow, skip texts which can't match
		return false, RefSpan{}
	}
	mention := globalVars().mentionPattern.FindSubmatchIndex(content)
	if mention == nil {
		return false, RefSpan{}
	}
	return true, RefSpan{Start: mention[2], End: mention[3]}
}

// FindAllIssueReferencesMarkdown strips content from markdown markup
// and returns a list of unvalidated references found in it.
func FindAllIssueReferencesMarkdown(content string) []IssueReference {
	return rawToIssueReferenceList(findAllIssueReferencesMarkdown(content))
}

func findAllIssueReferencesMarkdown(content string) []*rawReference {
	bcontent, links := mdstripper.StripMarkdownBytes([]byte(content))
	return findAllIssueReferencesBytes(bcontent, links, []byte(content))
}

func convertFullHTMLReferencesToShortRefs(re *regexp.Regexp, contentBytes *[]byte) {
	// We will iterate through the content, rewrite and simplify full references.
	//
	// We want to transform something like:
	//
	// this is a https://ourgitea.com/git/owner/repo/issues/123456789, foo
	// https://ourgitea.com/git/owner/repo/pulls/123456789
	//
	// Into something like:
	//
	// this is a #123456789, foo
	// !123456789

	pos := 0
	for range maxIssueReferences + 1 { // Include the first omitted URL so the time log scan knows where to stop.
		// re looks for something like: (\s|^|\(|\[)https://ourgitea.com/git/(owner/repo)/(issues)/(123456789)(?:\s|$|\)|\]|[:;,.?!]\s|[:;,.?!]$)
		match := re.FindSubmatchIndex((*contentBytes)[pos:])
		if match == nil {
			break
		}
		// match is a bunch of indices into the content from pos onwards so
		// to simplify things let's just add pos to all of the indices in match
		for i := range match {
			match[i] += pos
		}

		// match[0]-match[1] is whole string
		// match[2]-match[3] is preamble

		// move the position to the end of the preamble
		pos = match[3]

		// match[4]-match[5] is owner/repo
		// now copy the owner/repo to end of the preamble
		endPos := pos + match[5] - match[4]
		copy((*contentBytes)[pos:endPos], (*contentBytes)[match[4]:match[5]])

		// move the current position to the end of the newly copied owner/repo
		pos = endPos

		// Now set the issue/pull marker:
		//
		// match[6]-match[7] == 'issues'
		(*contentBytes)[pos] = '#'
		if string((*contentBytes)[match[6]:match[7]]) == "pulls" {
			(*contentBytes)[pos] = '!'
		}
		pos++

		// Then add the issue/pull number
		//
		// match[8]-match[9] is the number
		endPos = pos + match[9] - match[8]
		copy((*contentBytes)[pos:endPos], (*contentBytes)[match[8]:match[9]])

		// Now copy what's left at the end of the string to the new end position
		copy((*contentBytes)[endPos:], (*contentBytes)[match[9]:])
		// now we reset the length

		// our new section has length endPos - match[3]
		// our old section has length match[9] - match[3]
		*contentBytes = (*contentBytes)[:len(*contentBytes)-match[9]+endPos]
		pos = endPos
	}
}

// FindAllIssueReferences returns a list of unvalidated references found in a string.
func FindAllIssueReferences(content string) []IssueReference {
	// Need to convert fully qualified html references to local system to #/! short codes
	contentBytes := []byte(content)
	if re := getGiteaIssuePullPattern(); re != nil {
		convertFullHTMLReferencesToShortRefs(re, &contentBytes)
	} else {
		log.Debug("No GiteaIssuePullPattern pattern")
	}
	return rawToIssueReferenceList(findAllIssueReferencesBytes(contentBytes, []string{}, nil))
}

func isReferencePostBoundary(r rune) bool {
	isWordChar := unicode.In(r, unicode.L, unicode.M, unicode.Nd, unicode.Nl, unicode.Pc, unicode.Other_Alphabetic, unicode.Join_Control)
	return !isWordChar
}

// findValidReferenceIndex returns the first match from pos that isn't followed by a word character
func findValidReferenceIndex(pattern *regexp.Regexp, content []byte, pos int) []int {
	for pos < len(content) {
		match := pattern.FindSubmatchIndex(content[pos:])
		if match == nil {
			return nil
		}
		for i := range match {
			match[i] += pos
		}
		// TODO: REFERENCE-REGEXP-PATTERN: it depends on the regex pattern: the target is in the second capture group.
		// It is very fragile because the pattern is passed in freely.
		remaining := content[match[3]:]
		if r, _ := utf8.DecodeRune(remaining); isReferencePostBoundary(r) {
			return match
		}
		pos = match[3]
	}
	return nil
}

// forwardMatch keeps the first match of one pattern until the search offset has passed it
type forwardMatch struct {
	searched bool
	match    []int // indexes into the whole content, nil if nothing matches anymore
}

func (m *forwardMatch) find(content string, start int, search func(string) []int) []int {
	if m.searched && (m.match == nil || m.match[0] >= start) {
		return m.match
	}
	m.searched = true
	m.match = search(content[start:])
	for i, index := range m.match {
		if index >= 0 { // it is -1 for a group that didn't take part in the match
			m.match[i] = start + index
		}
	}
	return m.match
}

// RenderizableReferenceFinder finds the first reference in content[start:], its locations are relative to start.
// It is for a caller that goes through one content reference by reference, so "start" never decreases:
// searching again from each offset is quadratic when a pattern matches nowhere or only far ahead.
// Example: in "see #1 and ABC-2" the numeric pattern matches "#1" at 4 and the alphanumeric one "ABC-2" at 11.
// Once "#1" is replaced the caller asks again with start=6, and "ABC-2" is returned at 11-6=5 without a new search.
// A found match is kept until start has passed it, so a pattern anchored with "^" is not tried again at each new start.
type RenderizableReferenceFinder struct {
	numeric, crossNumeric, alphanumeric, userRegexp forwardMatch
}

// FindNumeric returns the first unvalidated reference found in a string.
func (f *RenderizableReferenceFinder) FindNumeric(content string, start int, prOnly, crossLinkOnly bool) *RenderizableReference {
	find := func(cached *forwardMatch, pattern *regexp.Regexp, requiredChars string) []int {
		return cached.find(content, start, func(suffix string) []int {
			if !strings.ContainsAny(suffix, requiredChars) { // the regexp is slow, skip texts which can't match
				return nil
			}
			suffixBytes := util.UnsafeStringToBytes(suffix)
			match := findValidReferenceIndex(pattern, suffixBytes, 0)
			for prOnly && match != nil && !bytes.Contains(suffixBytes[match[2]:match[3]], []byte("!")) {
				match = findValidReferenceIndex(pattern, suffixBytes, match[3])
			}
			return match
		})
	}
	match := find(&f.crossNumeric, globalVars().crossReferenceIssueNumericPattern, "/")
	if !crossLinkOnly {
		if numeric := find(&f.numeric, globalVars().issueNumericPattern, "#!"); match == nil || numeric != nil && numeric[2] < match[2] {
			match = numeric
		}
	}
	if match == nil {
		return nil
	}
	r := getCrossReference(util.UnsafeStringToBytes(content[start:]), match[2]-start, match[3]-start, false)
	if r == nil {
		return nil
	}

	return &RenderizableReference{
		Issue:          r.issue,
		Index:          r.index,
		Owner:          r.owner,
		Name:           r.name,
		IsPull:         r.isPull,
		RefLocation:    r.refLocation,
		Action:         r.action,
		ActionLocation: r.actionLocation,
	}
}

func findFirstValidReference(pattern *regexp.Regexp, content []byte, prOnly bool) *rawReference {
	for match := findValidReferenceIndex(pattern, content, 0); match != nil; match = findValidReferenceIndex(pattern, content, match[3]) {
		if r := getCrossReference(content, match[2], match[3], false, prOnly); r != nil {
			return r
		}
	}
	return nil
}

// FindRenderizableReferenceNumeric returns the first unvalidated reference found in a string.
func FindRenderizableReferenceNumeric(content string, prOnly, crossLinkOnly bool) *RenderizableReference {
	contentBytes := util.UnsafeStringToBytes(content)
	if prOnly {
		if bytes.IndexByte(contentBytes, '!') == -1 {
			return nil
		}
	} else if bytes.IndexByte(contentBytes, '#') == -1 && bytes.IndexByte(contentBytes, '!') == -1 {
		return nil
	}

	var r *rawReference
	if !crossLinkOnly {
		r = findFirstValidReference(globalVars().issueNumericPattern, contentBytes, prOnly)
	}
	limit := len(contentBytes)
	if r != nil {
		limit = r.refLocation.Start
	}
	if bytes.IndexByte(contentBytes[:limit], '/') != -1 {
		if crossRef := findFirstValidReference(globalVars().crossReferenceIssueNumericPattern, contentBytes, prOnly); crossRef != nil && (r == nil || crossRef.refLocation.Start < r.refLocation.Start) {
			r = crossRef
		}
	}
	if r == nil {
		return nil
	}

	return &RenderizableReference{
		Issue:          r.issue,
		Owner:          r.owner,
		Name:           r.name,
		IsPull:         r.isPull,
		RefLocation:    r.refLocation,
		Action:         r.action,
		ActionLocation: r.actionLocation,
	}
}

// FindRenderizableCommitCrossReference returns the first unvalidated commit cross reference found in a string.
func FindRenderizableCommitCrossReference(content string) (bool, *RenderizableReference) {
	if !strings.Contains(content, "@") { // the regexp is slow, skip texts which can't match
		return false, nil
	}
	m := globalVars().crossReferenceCommitPattern.FindStringSubmatchIndex(content)
	if len(m) < 8 {
		return false, nil
	}

	return true, &RenderizableReference{
		Owner:       content[m[2]:m[3]],
		Name:        content[m[4]:m[5]],
		CommitSha:   content[m[6]:m[7]],
		RefLocation: &RefSpan{Start: m[2], End: m[7]},
	}
}

// FindRegexp returns the first regexp unvalidated references found in a string.
func (f *RenderizableReferenceFinder) FindRegexp(content string, start int, pattern *regexp.Regexp) *RenderizableReference {
	match := f.userRegexp.find(content, start, pattern.FindStringSubmatchIndex)
	if len(match) < 4 || match[0] == match[1] { // an empty match would leave the caller at the same position forever
		return nil
	}

	// The external tracker pattern can use alternatives with separate capture
	// groups. Pick the first group that participated in this match instead of
	// assuming the first group always did.
	issueStart, issueEnd := -1, -1
	for i := 2; i+1 < len(match); i += 2 {
		if match[i] >= 0 {
			issueStart, issueEnd = match[i], match[i+1]
			break
		}
	}
	if issueStart < 0 {
		return nil
	}

	// no action keyword: external issues can't be closed (see IsXrefActionable), and the pattern may match the keyword itself
	return &RenderizableReference{
		Issue:       content[issueStart:issueEnd],
		RefLocation: &RefSpan{Start: match[0] - start, End: match[1] - start},
	}
}

// FindAlphanumeric returns the first alphanumeric unvalidated references found in a string.
func (f *RenderizableReferenceFinder) FindAlphanumeric(content string, start int) *RenderizableReference {
	match := f.alphanumeric.find(content, start, globalVars().issueAlphanumericPattern.FindStringSubmatchIndex)
	if match == nil {
		return nil
	}

	// no action keyword: external issues can't be closed (see IsXrefActionable)
	return &RenderizableReference{
		Issue:       content[match[2]:match[3]],
		RefLocation: &RefSpan{Start: match[2] - start, End: match[3] - start},
	}
}

// FindAllIssueReferencesBytes returns a list of unvalidated references found in a byte slice.
// originalContent is optional and used to detect closing/reopening keywords for URL references.
func findAllIssueReferencesBytes(content []byte, links []string, originalContent []byte) []*rawReference {
	ret := make([]*rawReference, 0, 10)

	// Sadly we can't use FindAllSubmatchIndex because our pattern checks for starting and
	// trailing spaces (\s#ref,\s), so if we get two consecutive references, the space
	// from the second reference will be "eaten" by the first one:
	// ...\s#ref1\s#ref2\s...	--> ...`\s#ref1\s`, (not) `#ref2,\s...`
	for _, pattern := range []*regexp.Regexp{globalVars().issueNumericPattern, globalVars().crossReferenceIssueNumericPattern} {
		for match := findValidReferenceIndex(pattern, content, 0); match != nil; match = findValidReferenceIndex(pattern, content, match[3]) {
			if ref := getCrossReference(content, match[2], match[3], false); ref != nil {
				if len(ret) == maxIssueReferences {
					content = content[:match[2]] // An omitted issue's time must not go to an earlier issue.
					break
				}
				ret = append(ret, ref)
			}
		}
	}

	localhost := getGiteaHostName()
	for _, link := range links {
		if len(ret) == maxIssueReferences {
			break
		}
		if u, err := url.Parse(link); err == nil {
			// Note: we're not attempting to match the URL scheme (http/https)
			host := strings.ToLower(u.Host)
			if host != "" && host != localhost {
				continue
			}
			parts := strings.Split(u.EscapedPath(), "/")
			// /user/repo/issues/3
			if len(parts) != 5 || parts[0] != "" {
				continue
			}
			var sep string
			switch parts[3] {
			case "issues":
				sep = "#"
			case "pulls":
				sep = "!"
			default:
				continue
			}
			refBytes := []byte(parts[1] + "/" + parts[2] + sep + parts[4])
			if ref := getCrossReference(refBytes, 0, len(refBytes), true); ref != nil {
				ref.refLocation = nil
				// Detect closing/reopening keywords by finding the URL position in original content
				if originalContent != nil {
					if idx := bytes.Index(originalContent, []byte(link)); idx > 0 {
						// For markdown links [text](url), find the opening bracket before the URL
						// to properly detect keywords like "closes [text](url)"
						searchStart := idx
						if idx >= 2 && originalContent[idx-1] == '(' {
							// Find the matching '[' for this markdown link
							bracketIdx := bytes.LastIndex(originalContent[:idx-1], []byte{'['})
							if bracketIdx >= 0 {
								searchStart = bracketIdx
							}
						}
						action, location := findActionKeywords(originalContent, searchStart)
						ref.action = action
						ref.actionLocation = location
					}
				}
				ret = append(ret, ref)
			}
		}
	}

	if len(ret) == 0 {
		return ret
	}

	pos := 0

	for {
		match := globalVars().timeLogPattern.FindSubmatchIndex(content[pos:])
		if match == nil {
			break
		}

		timeLogEntry := string(content[match[2]+pos+1 : match[3]+pos])

		var f *rawReference
		for _, ref := range ret {
			if ref.refLocation != nil && ref.refLocation.End < match[2]+pos && (f == nil || f.refLocation.End < ref.refLocation.End) {
				f = ref
			}
		}

		pos = match[1] + pos

		if f == nil {
			f = ret[0]
		}

		if len(f.timeLog) == 0 {
			f.timeLog = timeLogEntry
		}
	}

	return ret
}

func getCrossReference(content []byte, start, end int, fromLink bool) *rawReference {
	sep := bytes.IndexAny(content[start:end], "#!")
	if sep < 0 {
		return nil
	}
	isPull := content[start+sep] == '!'
	repo := string(content[start : start+sep])
	issue := string(content[start+sep+1 : end])
	index, err := strconv.ParseInt(issue, 10, 64)
	if err != nil {
		return nil
	}
	if repo == "" {
		if fromLink {
			// Markdown links must specify owner/repo
			return nil
		}
		action, location := findActionKeywords(content, start)
		return &rawReference{
			index:          index,
			action:         action,
			issue:          issue,
			isPull:         isPull,
			refLocation:    &RefSpan{Start: start, End: end},
			actionLocation: location,
		}
	}
	parts := strings.Split(strings.ToLower(repo), "/")
	if len(parts) != 2 {
		return nil
	}
	owner, name := parts[0], parts[1]
	if !globalVars().validNamePattern.MatchString(owner) || !globalVars().validNamePattern.MatchString(name) {
		return nil
	}
	action, location := findActionKeywords(content, start)
	return &rawReference{
		index:          index,
		owner:          owner,
		name:           name,
		action:         action,
		issue:          issue,
		isPull:         isPull,
		refLocation:    &RefSpan{Start: start, End: end},
		actionLocation: location,
	}
}

func findActionKeywords(content []byte, start int) (XRefAction, *RefSpan) {
	newKeywords()
	windowStart := max(start-issueKeywordWindow, 0)
	prefix := content[windowStart:start]
	if issueCloseKeywordsPat != nil {
		if m := issueCloseKeywordsPat.FindSubmatchIndex(prefix); m != nil {
			return XRefActionCloses, &RefSpan{Start: windowStart + m[2], End: windowStart + m[3]}
		}
	}
	if issueReopenKeywordsPat != nil {
		if m := issueReopenKeywordsPat.FindSubmatchIndex(prefix); m != nil {
			return XRefActionReopens, &RefSpan{Start: windowStart + m[2], End: windowStart + m[3]}
		}
	}
	return XRefActionNone, nil
}

// IsXrefActionable returns true if the xref action is actionable (i.e. produces a result when resolved)
func IsXrefActionable(ref *RenderizableReference, extTracker bool) bool {
	if extTracker {
		// External issues cannot be automatically closed
		return false
	}
	return ref.Action == XRefActionCloses || ref.Action == XRefActionReopens
}
