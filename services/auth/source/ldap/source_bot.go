// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ldap

import (
	"fmt"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"

	"github.com/go-ldap/ldap/v3"
)

func (source *Source) hasBotSettings() bool {
	return source.BotFilter != "" || source.BotSearchBase != ""
}

// ValidateBotSettings rejects values that can never be evaluated, sign-in and synchronization fail on them
func (source *Source) ValidateBotSettings() error {
	if source.BotFilter != "" {
		if _, err := ldap.CompileFilter(source.BotFilter); err != nil {
			return util.NewInvalidArgumentErrorf("invalid bot filter: %v", err)
		}
	}
	if source.BotSearchBase != "" {
		if _, err := ldap.ParseDN(source.BotSearchBase); err != nil {
			return util.NewInvalidArgumentErrorf("invalid bot search base: %v", err)
		}
	}
	return nil
}

func isDNBelow(dn, baseDN string) bool {
	entry, err := ldap.ParseDN(dn)
	if err != nil {
		return false
	}
	base, err := ldap.ParseDN(baseDN)
	return err == nil && base.AncestorOfFold(entry)
}

// isBot returns an error instead of "no" if unsure, so an LDAP failure never turns a bot into a user
func (source *Source) isBot(l *ldap.Conn, userDN string) (bool, error) {
	if source.BotSearchBase != "" && isDNBelow(userDN, source.BotSearchBase) {
		return true, nil
	}
	if source.BotFilter == "" {
		return false, nil
	}
	sr, err := l.Search(ldap.NewSearchRequest(
		userDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 0, 0, false, source.BotFilter,
		[]string{source.AttributeName}, nil))
	if err != nil {
		return false, fmt.Errorf("isBot: search %s with filter %s: %w", userDN, source.BotFilter, err)
	}
	return len(sr.Entries) > 0, nil
}

func (source *Source) checkRoles(l *ldap.Conn, userDN string) (isAdmin, isRestricted, isBot bool, err error) {
	if isBot, err = source.isBot(l, userDN); err != nil {
		return false, false, false, err
	}
	isAdmin = checkAdmin(l, source, userDN)
	if isAdmin && isBot {
		log.Warn("LDAP source %s: %s is a bot account and does not become administrator", source.Name, userDN)
		isAdmin = false
	}
	if !isAdmin {
		isRestricted = checkRestricted(l, source, userDN)
	}
	return isAdmin, isRestricted, isBot, nil
}

func (sr *SearchResult) userType() user_model.UserType {
	return util.Iif(sr.IsBot, user_model.UserTypeBot, user_model.UserTypeIndividual)
}
