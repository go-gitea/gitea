// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ldap

import (
	"regexp"
	"strings"
	"sync"

	user_model "gitea.dev/models/user"
)

var consecutiveSeparators = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[-._]{2,}`) })

// composeFullName composes a firstname surname or username
func composeFullName(firstname, surname, username string) string {
	switch {
	case firstname == "" && surname == "":
		return username
	case firstname == "":
		return surname
	case surname == "":
		return firstname
	default:
		return firstname + " " + surname
	}
}

func normalizeUsername(username string) string {
	return strings.Trim(consecutiveSeparators().ReplaceAllLiteralString(username, "-"), "-._")
}

// directoryUsername returns the lowercase LDAP username, LoginName alone can also be an alias like the email
func directoryUsername(user *user_model.User) string {
	if strings.EqualFold(normalizeUsername(user.LoginName), user.Name) {
		return strings.ToLower(user.LoginName)
	}
	return user.LowerName
}
