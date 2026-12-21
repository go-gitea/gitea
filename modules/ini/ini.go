// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// Package ini reads and edits INI files, saving a file only changes the lines of the edited keys.
// The syntax is compatible with the ini.v1 package which was used before, so existing app.ini files keep their meaning.
package ini

import (
	"errors"
	"fmt"
	"iter"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// DefaultSection is the name of the section for the keys before the first section header
const DefaultSection = "DEFAULT"

const maxExpandedSize = 64 * 1024

// line is one logical line, it has multiple physical lines if it contains a multi-line value
type line struct {
	text     string
	sec      *Section
	key      *Key
	isHeader bool
}

type File struct {
	lines    []*line
	sections []*Section
	newline  string
	defaults sync.Map // section and key name => *Key, reading options can happen concurrently
}

type Section struct {
	file *File
	name string
	keys []*Key
}

type Key struct {
	sec     *Section
	name    string
	value   string
	line    int
	prefix  string // everything before the value
	comment string // the comment after the value
	cutOff  bool
	changed bool
}

// Parse parses the content of an INI file
func Parse(content string) (*File, error) {
	f := &File{newline: "\n"}
	sec := f.addSection(DefaultSection)
	content = strings.TrimLeft(content, "\ufeff") // otherwise a key which is added at the top would move it into the file
	texts := strings.SplitAfter(content, "\n")
	if strings.HasSuffix(texts[0], "\r\n") {
		f.newline = "\r\n"
	}
	autoIncrement := 1
	for i := 0; i < len(texts); i++ {
		first, text := i, texts[i]
		trimmed := strings.TrimLeftFunc(text, unicode.IsSpace)
		if trimmed == "" || trimmed[0] == '#' || trimmed[0] == ';' {
			f.lines = append(f.lines, &line{text: texts[i], sec: sec})
			continue
		}

		if trimmed[0] == '[' {
			end := strings.LastIndexByte(trimmed, ']')
			if end <= 1 {
				return nil, fmt.Errorf("line %d: invalid section header %q", i+1, strings.TrimSpace(trimmed))
			}
			sec = f.addSection(trimmed[1:end])
			for j := len(f.lines) - 1; j >= 0 && f.lines[j].isComment(); j-- {
				f.lines[j].sec = sec // a comment directly above a header belongs to its section
			}
			f.lines = append(f.lines, &line{text: texts[i], sec: sec, isHeader: true})
			autoIncrement = 1
			continue
		}

		name, rest, err := cutKeyName(trimmed)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if name == "-" {
			name = "#" + strconv.Itoa(autoIncrement)
			autoIncrement++
		}
		value, comment, last, err := parseValue(rest, texts, i)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", first+1, err)
		}
		if name == "" {
			return nil, fmt.Errorf("line %d: empty key name", first+1)
		}
		i = last
		key := sec.Key(name)
		if key == nil {
			key = &Key{sec: sec, name: name}
			sec.keys = append(sec.keys, key)
		}
		key.value, key.comment, key.line = value, comment, first+1
		key.prefix = texts[first][:len(texts[first])-len(strings.TrimLeft(rest, " \t"))]
		if strings.HasSuffix(key.prefix, " =") {
			key.prefix += " " // an empty value has no space which could be kept
		}
		beforeComment, _ := strings.CutSuffix(strings.TrimSpace(texts[first]), comment)
		key.cutOff = comment != "" && value != "" && strings.HasSuffix(beforeComment, value)
		f.lines = append(f.lines, &line{text: strings.Join(texts[first:last+1], ""), sec: sec, key: key})
	}
	return f, nil
}

func (l *line) isComment() bool {
	return l.key == nil && !l.isHeader && strings.TrimSpace(l.text) != ""
}

func cutKeyName(text string) (name, rest string, err error) {
	quote := ""
	if len(text) > 6 && strings.HasPrefix(text, `"""`) {
		quote = `"""`
	} else if text[0] == '"' || text[0] == '`' {
		quote = text[:1]
	}
	nameEnd := 0
	if quote != "" {
		text = text[len(quote):]
		if nameEnd = strings.Index(text, quote); nameEnd < 0 {
			return "", "", errors.New("missing closing quote of the key name")
		}
	}
	delimiter := strings.IndexAny(text[nameEnd:], "=:")
	if delimiter < 0 {
		return "", "", fmt.Errorf("%q has no \"=\"", strings.TrimSpace(text))
	}
	delimiter += nameEnd
	if quote == "" {
		nameEnd = delimiter
		if nameEnd == 0 {
			return "", "", errors.New("empty key name")
		}
	}
	return strings.TrimSpace(text[:nameEnd]), text[delimiter+1:], nil
}

func parseValue(rest string, texts []string, i int) (value, comment string, last int, err error) {
	text := strings.TrimLeftFunc(rest, unicode.IsSpace)
	if text == "" {
		return "", "", i, nil
	}

	quote := ""
	if len(text) > 3 && strings.HasPrefix(text, `"""`) {
		quote = `"""`
	} else if text[0] == '`' {
		quote = "`"
	}
	if quote != "" {
		value = text[len(quote):]
		if end := strings.LastIndex(value, quote); end >= 0 {
			return value[:end], "", i, nil
		}
		for i++; i < len(texts); i++ {
			if end := strings.LastIndex(texts[i], quote); end >= 0 {
				return value + texts[i][:end], "", i, nil
			}
			value += texts[i]
		}
		return "", "", i, errors.New("missing closing quote of the value")
	}

	text = strings.TrimSpace(text)
	if start := inlineCommentIndex(text); start >= 0 {
		text, comment = strings.TrimSpace(text[:start]), text[start:]
	}
	if len(text) >= 2 && (text[0] == '\'' || text[0] == '"') && strings.IndexByte(text[1:], text[0]) == len(text)-2 {
		text = text[1 : len(text)-1]
	}
	return text, comment, i, nil
}

func inlineCommentIndex(text string) int {
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote != 0:
			if quote == '"' && c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case i == 0 && (c == '\'' || c == '"'):
			quote = c
		case c == '#' || c == ';':
			return i
		}
	}
	return -1
}

func (f *File) addSection(name string) *Section {
	if sec := f.Section(name); sec != nil {
		return sec
	}
	sec := &Section{file: f, name: name}
	f.sections = append(f.sections, sec)
	return sec
}

// Section returns nil if the section doesn't exist, an empty name means DefaultSection
func (f *File) Section(name string) *Section {
	if name == "" {
		name = DefaultSection
	}
	for _, sec := range f.sections {
		if sec.name == name {
			return sec
		}
	}
	return nil
}

// Sections returns all sections in the order of the file
func (f *File) Sections() []*Section {
	return slices.Clone(f.sections)
}

// AddSection returns the section and creates it if necessary, a section without keys isn't saved
func (f *File) AddSection(name string) (*Section, error) {
	if sec := f.Section(name); sec != nil {
		return sec, nil
	}
	if parsed, err := Parse("[" + name + "]\n"); err != nil || parsed.Section(name) == nil {
		return nil, fmt.Errorf("invalid section name %q", name)
	}
	return f.addSection(name), nil
}

func (f *File) DeleteSection(name string) {
	sec := f.Section(name)
	if sec != nil && sec.name == DefaultSection { // it always exists and its lines include the comments at the top of the file
		for _, k := range sec.Keys() {
			sec.DeleteKey(k.name)
		}
		return
	}
	f.lines = slices.DeleteFunc(f.lines, func(l *line) bool { return l.sec == sec })
	f.sections = slices.DeleteFunc(f.sections, func(s *Section) bool { return s == sec })
}

// SectionAndParents yields "a.b.c", "a.b" and "a"
func SectionAndParents(name string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for yield(name) {
			parentEnd := strings.LastIndexByte(name, '.')
			if parentEnd < 0 {
				return
			}
			name = name[:parentEnd]
		}
	}
}

// Lookup finds the key in the section or in the nearest parent section ("a" is the parent of "a.b"), it returns nil if there is none.
// The section doesn't need to exist.
func (f *File) Lookup(section, key string) *Key {
	for name := range SectionAndParents(section) {
		if sec := f.Section(name); sec != nil {
			if k := sec.Key(key); k != nil {
				return k
			}
		}
	}
	return nil
}

// SetReferenceDefault sets the value for references to a key without a usable value, for example "http://localhost:%(HTTP_PORT)s/".
// It doesn't add the key to the section.
func (f *File) SetReferenceDefault(section, key, value string) {
	f.defaults.Store([2]string{section, key}, &Key{sec: &Section{file: f, name: section}, name: key, value: value})
}

func (f *File) lookupReference(section, key string) *Key {
	for name := range SectionAndParents(section) {
		v, _ := f.defaults.Load([2]string{name, key})
		if k, ok := v.(*Key); ok {
			return k
		}
		if sec := f.Section(name); sec != nil && sec.Key(key) != nil {
			return sec.Key(key)
		}
	}
	return nil
}

// Encode returns the content of the file, everything except the changed keys is the same as in the parsed content
func (f *File) Encode() (string, error) {
	var sb strings.Builder
	for _, l := range f.lines {
		text := l.text
		if l.key != nil && l.key.changed {
			if l != f.lastLineOf(l.key) {
				continue // an overridden duplicate
			}
			var err error
			if text, err = l.key.encode(); err != nil {
				return "", err
			}
		}
		if sb.Len() > 0 && text != "" && !strings.HasSuffix(sb.String(), "\n") {
			sb.WriteString(f.newline)
		}
		sb.WriteString(text)
	}
	return sb.String(), nil
}

func (f *File) lastLineOf(key *Key) *line {
	for _, l := range slices.Backward(f.lines) {
		if l.key == key {
			return l
		}
	}
	return nil
}

func (s *Section) Name() string {
	return s.name
}

// Key returns nil if the section itself doesn't have the key
func (s *Section) Key(name string) *Key {
	for _, k := range s.keys {
		if k.name == name {
			return k
		}
	}
	return nil
}

// Keys returns the keys of the section itself in the order of the file
func (s *Section) Keys() []*Key {
	return slices.Clone(s.keys)
}

// SetKey changes the value of a key and creates the key if necessary
func (s *Section) SetKey(name, value string) error {
	s.file.defaults.Delete([2]string{s.name, name})
	if k := s.Key(name); k != nil {
		if k.value != value {
			k.value, k.changed = value, true
		}
		return nil
	}

	prefix := ""
	for _, quoted := range []string{name, "`" + name + "`", `"""` + name + `"""`} {
		if parsed, err := Parse(quoted + " = "); err == nil && parsed.sections[0].Key(name) != nil {
			prefix = quoted + " = "
			break
		}
	}
	if prefix == "" {
		return fmt.Errorf("invalid key name %q", name)
	}
	k := &Key{sec: s, name: name, value: value, prefix: prefix, changed: true}
	s.keys = append(s.keys, k)
	s.file.insertKeyLine(k)
	return nil
}

func (f *File) insertKeyLine(k *Key) {
	keyLine := &line{sec: k.sec, key: k}
	for i, l := range slices.Backward(f.lines) {
		if l.sec == k.sec && (l.key != nil || l.isHeader) {
			f.lines = slices.Insert(f.lines, i+1, keyLine)
			return
		}
	}

	isBlank := func(l *line) bool { return strings.TrimSpace(l.text) == "" && l.key == nil }
	blankLine := &line{text: f.newline, sec: k.sec}
	if k.sec.name == DefaultSection {
		inserted := []*line{keyLine}
		if len(f.lines) > 0 && !isBlank(f.lines[0]) {
			inserted = append(inserted, blankLine)
		}
		f.lines = slices.Insert(f.lines, 0, inserted...)
		return
	}
	if n := len(f.lines); n > 0 && f.lines[n-1].text == "" && f.lines[n-1].key == nil {
		f.lines = f.lines[:n-1] // the empty rest after the last line break
	}
	if n := len(f.lines); n > 0 && !isBlank(f.lines[n-1]) {
		f.lines = append(f.lines, blankLine)
	}
	f.lines = append(f.lines, &line{text: "[" + k.sec.name + "]" + f.newline, sec: k.sec, isHeader: true}, keyLine)
}

func (s *Section) DeleteKey(name string) {
	k := s.Key(name)
	if k == nil {
		return
	}
	s.keys = slices.DeleteFunc(s.keys, func(o *Key) bool { return o == k })
	s.file.lines = slices.DeleteFunc(s.file.lines, func(l *line) bool { return l.key == k })
}

func (k *Key) Name() string {
	return k.name
}

// Section is the section which contains the key, it differs from the requested one if the key was found by File.Lookup in a parent
func (k *Key) Section() *Section {
	return k.sec
}

// IsCutOff returns whether a comment starts directly after the value, for example the value of "PASSWD = ab#cd" is only "ab"
func (k *Key) IsCutOff() bool { return k.cutOff }

// Line is the line number of the key in the parsed content, or 0 if the key was added later
func (k *Key) Line() int {
	return k.line
}

// Value returns the value as it is in the file, without expanding references to other keys
func (k *Key) Value() string {
	return k.value
}

// String returns the value with all "%(OTHER_KEY)s" references expanded
func (k *Key) String() string {
	value, err := k.Expand()
	if err != nil {
		return k.value
	}
	return value
}

// Expand returns an error if the references in the value expand to an endless value
func (k *Key) Expand() (string, error) {
	value, _, err := k.expand(nil)
	return value, err
}

var referencePattern = regexp.MustCompile(`%\(([^)]+)\)s`)

func (k *Key) expand(visited []*Key) (value string, isCycle bool, err error) {
	value = k.value
	visited = append(visited, k)
	for range 99 { // the same limit as ini.v1
		reference := referencePattern.FindStringSubmatch(value)
		if reference == nil {
			break
		}
		target := k.sec.file.lookupReference(k.sec.name, reference[1])
		if target == nil || target == k {
			target = k.sec.file.lookupReference(DefaultSection, reference[1])
		}
		if target == nil {
			break
		}
		if slices.Contains(visited, target) {
			return value, true, nil
		}
		targetValue, isCycle, err := target.expand(visited)
		if isCycle || err != nil {
			return value, isCycle, err
		}
		value = strings.ReplaceAll(value, reference[0], targetValue)
		if len(value) > maxExpandedSize {
			return "", false, fmt.Errorf("the references in the value of %q expand to more than %d bytes", k.name, maxExpandedSize)
		}
	}
	return value, false, nil
}

// Strings splits the expanded value, a delimiter after a backslash doesn't split.
// Like in ini.v1, a delimiter at the end doesn't add an empty item.
func (k *Key) Strings(delimiter string) []string {
	items := []string{}
	var item strings.Builder
	rest := k.String()
	for rest != "" {
		if after, ok := strings.CutPrefix(rest, delimiter); ok {
			items = append(items, strings.TrimSpace(item.String()))
			item.Reset()
			rest = after
			continue
		}
		if rest[0] == '\\' {
			rest = rest[1:]
			if rest == "" {
				break
			}
			if rest[0] != '\\' && !strings.HasPrefix(rest, delimiter) {
				item.WriteByte('\\')
			}
		}
		r, size := utf8.DecodeRuneInString(rest)
		item.WriteRune(r)
		rest = rest[size:]
	}
	if item.Len() > 0 {
		items = append(items, strings.TrimSpace(item.String()))
	}
	return items
}

func (k *Key) encode() (string, error) {
	tryEncode := func(comment string) (string, bool) {
		for _, quote := range []string{"", "`", `"""`} {
			text := quote + k.value + quote + comment
			parsed, err := Parse("k = " + text + "\nnext = 1\n")
			if err == nil && len(parsed.sections) == 1 && len(parsed.sections[0].keys) == 2 && parsed.sections[0].keys[0].value == k.value {
				return k.prefix + text + k.sec.file.newline, true
			}
		}
		return "", false
	}
	if k.comment != "" {
		if text, ok := tryEncode(" " + k.comment); ok {
			return text, nil
		}
	}
	text, ok := tryEncode("")
	if !ok {
		return "", fmt.Errorf("the value of [%s] %s can't be written to an INI file", k.sec.name, k.name)
	}
	if k.comment != "" {
		text = k.comment + k.sec.file.newline + text // the comment can't stay behind the value
	}
	return text, nil
}
