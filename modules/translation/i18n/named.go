// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package i18n

import (
	"fmt"
	"html/template"
	"slices"
	"strings"

	"gitea.dev/modules/htmlutil"
)

// formatNamed replaces each `{name}` in the message with the argument of that name.
// An htmlutil.HTMLWrapper named "link" fills the pair `{linkStart}` and `{linkEnd}`.
// Braces which match no argument are literal text.
func formatNamed(message string, args map[string]any, encode func(any) any) (string, error) {
	message, _ = encode(message).(string)
	var sb strings.Builder
	sb.Grow(2 * len(message))
	used := make([]string, 0, 8)
	openWrapper := ""
	for {
		text, rest, found := strings.Cut(message, "{")
		sb.WriteString(text)
		if !found {
			break
		}
		placeholder, after, _ := strings.Cut(rest, "}")
		arg, ok := args[placeholder]
		if _, isWrapper := arg.(htmlutil.HTMLWrapper); isWrapper {
			return "", fmt.Errorf("formatNamed: {%s} must be a pair", placeholder)
		}
		if ok {
			switch value := encode(arg).(type) {
			case string:
				sb.WriteString(value)
			case template.HTML:
				sb.WriteString(string(value))
			default:
				_, _ = fmt.Fprint(&sb, value)
			}
			used = append(used, placeholder)
			message = after
			continue
		}
		name, isStart := strings.CutSuffix(placeholder, "Start")
		if !isStart {
			name = strings.TrimSuffix(placeholder, "End")
		}
		wrapper, ok := args[name].(htmlutil.HTMLWrapper)
		if !ok {
			sb.WriteByte('{')
			message = rest
			continue
		}
		if isStart && openWrapper != "" || !isStart && openWrapper != name {
			return "", fmt.Errorf("formatNamed: misplaced {%s}", placeholder)
		}
		if isStart {
			sb.WriteString(string(wrapper.Start))
			openWrapper = name
		} else {
			sb.WriteString(string(wrapper.End))
			openWrapper = ""
			used = append(used, name)
		}
		message = after
	}
	if openWrapper != "" {
		return "", fmt.Errorf("formatNamed: missing {%sEnd}", openWrapper)
	}
	for name := range args {
		if !slices.Contains(used, name) {
			return "", fmt.Errorf("formatNamed: missing {%s}", name)
		}
	}
	return sb.String(), nil
}
