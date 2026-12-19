// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gitea.dev/modules/charset"
	"gitea.dev/modules/util"
)

// CoAuthoredByTrailer is the canonical token for the `Co-authored-by:` git trailer.
const CoAuthoredByTrailer = "Co-authored-by"

const (
	commitIdentityRoleAuthor    = 1
	commitIdentityRoleCommitter = 2
	commitIdentityRoleCoAuthor  = 3
)

type CommitIdentity struct {
	Name  string
	Email string
	role  int
}

// CommitMessageTrailerValues keys are all in lower-case
type CommitMessageTrailerValues map[string][]string

type CommitMessage struct {
	MessageRaw   string
	messageUTF8  *string
	messageTitle *string
	messageBody  *string

	trailerValues CommitMessageTrailerValues

	allAuthors []*CommitIdentity
}

func (c *CommitMessage) MessageUTF8() string {
	if c.messageUTF8 == nil {
		bs := charset.ToUTF8(util.UnsafeStringToBytes(c.MessageRaw), charset.ConvertOpts{ErrorReplacement: []byte{'?'}})
		c.messageUTF8 = new(util.UnsafeBytesToString(bs))
	}
	return *c.messageUTF8
}

func (c *CommitMessage) MessageTitle() string {
	if c.messageTitle == nil {
		s, _, _ := strings.Cut(strings.TrimSpace(c.MessageUTF8()), "\n")
		c.messageTitle = new(strings.TrimSpace(s))
	}
	return *c.messageTitle
}

func (c *CommitMessage) MessageBody() string {
	if c.messageBody == nil {
		_, s, _ := strings.Cut(strings.TrimSpace(c.MessageUTF8()), "\n")
		c.messageBody = new(strings.TrimSpace(s))
	}
	return *c.messageBody
}

// AutosquashParts splits a "git commit --fixup" like message to its action ("fixup!"), the title of the target commit and the first line of the body.
// It returns ok=false if there is no target or if the body doesn't describe the change.
func (c *CommitMessage) AutosquashParts() (action, targetTitle, description string, ok bool) {
	m := globalVars().autosquashTitle.FindStringSubmatch(c.MessageTitle())
	if m == nil {
		return "", "", "", false
	}
	description, _, _ = strings.Cut(c.MessageBody(), "\n")
	description = strings.TrimSpace(description)
	if description == "" || globalVars().hyphenatedTrailer.MatchString(description) {
		return "", "", "", false
	}
	return m[1], m[2], description, true
}

func (c *CommitMessage) MessageTrailer() CommitMessageTrailerValues {
	if c.trailerValues == nil {
		_, _, trailer := CommitMessageSplitTrailer(c.MessageUTF8())
		c.trailerValues = CommitMessageParseTrailer(trailer)
	}
	return c.trailerValues
}

var globalVars = sync.OnceValue(func() (ret struct {
	commitMessageTrailerSplit *regexp.Regexp
	hunkRegex                 *regexp.Regexp
	refNamePatternInvalid     *regexp.Regexp
	patchCommits              *regexp.Regexp
	autosquashTitle           *regexp.Regexp
	hyphenatedTrailer         *regexp.Regexp
},
) {
	// ref: https://git-scm.com/docs/git-interpret-trailers
	// TODO: the regexp is not able to perfectly parse the all kinds of trailers
	// It was just copied from legacy code, it is not exactly the same as how Git parses the trailer and not quite right in some cases.
	// For the key characters: it follows RFC 822 field name syntax (or RFC 2822/RFC 5322): printable ASCII characters between 33 and 126 except the colon (:),
	// but maybe we don't want to make it that complicated, so here we only support some common "symbol-like" characters.
	ret.commitMessageTrailerSplit = regexp.MustCompile(`(?s)^(?P<content>.*?)(?P<sep>^|^\n|^-{3,}\n+|\n+-{3,}\n+|\n{2,})(?P<trailer>(?:[A-Za-z0-9][-\w]*:[^\n]*(\n[ \t]+[^\n]*)*\n?)*\n*)$`)
	// Example: @@ -1,8 +1,9 @@ => [..., 1, 8, 1, 9]
	ret.hunkRegex = regexp.MustCompile(`^@@ -(?P<beginOld>[0-9]+)(,(?P<endOld>[0-9]+))? \+(?P<beginNew>[0-9]+)(,(?P<endNew>[0-9]+))? @@`)
	// refNamePatternInvalid is regular expression with unallowed characters in git reference name
	// They cannot have ASCII control characters (i.e. bytes whose values are lower than \040, or \177 DEL), space, tilde ~, caret ^, or colon : anywhere.
	// They cannot have question-mark ?, asterisk *, or open bracket [ anywhere
	ret.refNamePatternInvalid = regexp.MustCompile(
		`[\000-\037\177 \\~^:?*[]|` + // No absolutely invalid characters
			`(?:^[/.])|` + // Not HasPrefix("/") or "."
			`(?:/\.)|` + // no "/."
			`(?:\.lock$)|(?:\.lock/)|` + // No ".lock/"" or ".lock" at the end
			`(?:\.\.)|` + // no ".." anywhere
			`(?://)|` + // no "//" anywhere
			`(?:@{)|` + // no "@{"
			`(?:[/.]$)|` + // no terminal '/' or '.'
			`(?:^@$)`) // Not "@"
	ret.patchCommits = regexp.MustCompile(`^From\s(\w+)\s`)
	// Git ignores nested prefixes: "fixup! fixup! title" targets "title"
	ret.autosquashTitle = regexp.MustCompile(`^(fixup!|squash!|amend!) (?:(?:fixup!|squash!|amend!) )*(.+)$`)
	// Only keys like "Signed-off-by", because "Area: description" is a usual description
	ret.hyphenatedTrailer = regexp.MustCompile(`^[A-Za-z0-9]+(-[A-Za-z0-9]+)+:`)
	return ret
})

// CommitMessageSplitTrailer tries to split the message by the trailer separator
// content + sep + trailer will reconstruct the original message
func CommitMessageSplitTrailer(s string) (content, sep, trailer string) {
	s = util.NormalizeStringEOL(s)
	re := globalVars().commitMessageTrailerSplit
	v := re.FindStringSubmatch(s)
	if v == nil {
		return s, "", ""
	}
	return v[re.SubexpIndex("content")], v[re.SubexpIndex("sep")], v[re.SubexpIndex("trailer")]
}

// CommitMessageMerge merges two commit messages with their trailers
func CommitMessageMerge(m1, m2 string) string {
	c1, s1, t1 := CommitMessageSplitTrailer(m1)
	c2, s2, t2 := CommitMessageSplitTrailer(m2)
	c1, t1 = strings.TrimSpace(c1), strings.TrimSpace(t1)
	c2, t2 = strings.TrimSpace(c2), strings.TrimSpace(t2)
	out := strings.Builder{}
	if c1 != "" && c2 != "" {
		out.WriteString(c1)
		out.WriteString("\n\n")
		out.WriteString(c2)
	} else if c1 != "" {
		out.WriteString(c1)
	} else if c2 != "" {
		out.WriteString(c2)
	}
	if t1 != "" || t2 != "" {
		sep := util.Iif(t1 == "", s2, s1)
		sep = util.IfZero(sep, "\n\n")
		if c1 != "" || c2 != "" {
			out.WriteString(sep)
		}
		if t1 != "" {
			out.WriteString(t1)
		}
		if t1 != "" && t2 != "" {
			out.WriteString("\n")
		}
		if t2 != "" {
			out.WriteString(t2)
		}
	}
	return out.String()
}

func CommitMessageAddTrailer(message, key, value string) string {
	line := key + ": " + value
	content, _, trailer := CommitMessageSplitTrailer(message)
	if content == "" && strings.TrimSpace(message) != "" {
		return strings.TrimSpace(message) + "\n\n" + line // the subject is never a trailer, even if it looks like one
	} else if slices.Contains(strings.Split(trailer, "\n"), line) {
		return message
	}
	return CommitMessageMerge(message, line)
}

func CommitMessageParseTrailer(s string) CommitMessageTrailerValues {
	ret := CommitMessageTrailerValues{}
	for line := range strings.SplitSeq(util.NormalizeStringEOL(s), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		kLower := strings.ToLower(k)
		ret[kLower] = append(ret[kLower], v)
	}
	return ret
}

// AllAuthorIdentities returns all the author and co-authors in the commit. Committer is not included:
// * Author & Co-author: they changed the code (attribution)
// * Committer: they submitted the commit but didn't change the code (e.g.: maintainer signed a commit)
func (c *Commit) AllAuthorIdentities() []*CommitIdentity {
	if c.allAuthors != nil {
		return c.allAuthors
	}
	trailerCoAuthors := c.MessageTrailer()["co-authored-by"]
	c.allAuthors = make([]*CommitIdentity, 0, 1+len(trailerCoAuthors))
	exclude := map[string]int{}
	addAuthor := func(name, email string, role int) {
		if name == "" && email == "" {
			return
		}
		key := strings.ToLower(email)
		if key == "" {
			key = strings.ToLower(name)
		}
		if existingRole := exclude[key]; key != "" && existingRole != 0 {
			return
		}
		c.allAuthors = append(c.allAuthors, &CommitIdentity{Name: name, Email: email, role: role})
		exclude[key] = role
	}

	addAuthor(c.Author.Name, c.Author.Email, commitIdentityRoleAuthor)
	for _, coAuthorValue := range trailerCoAuthors {
		coAuthorName, coAuthorEmail := parseCommitIdentityValue(coAuthorValue)
		addAuthor(coAuthorName, coAuthorEmail, commitIdentityRoleCoAuthor)
	}
	return c.allAuthors
}

func (c *Commit) CommitterIsAuthor() bool {
	return c.Committer.Name == c.Author.Name && c.Committer.Email == c.Author.Email
}

// Git identities are not RFC 5322 addresses: net/mail rejects names like "dependabot[bot]", so fall back to the angle-addr.
func parseCommitIdentityValue(value string) (name, email string) {
	if addr, err := mail.ParseAddress(value); err == nil {
		return addr.Name, addr.Address
	}
	begin, end := strings.LastIndex(value, "<"), strings.LastIndex(value, ">")
	if begin == -1 || end < begin {
		return value, ""
	}
	return strings.TrimSpace(value[:begin]), strings.TrimSpace(value[begin+1 : end])
}
