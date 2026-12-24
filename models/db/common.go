// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package db

import (
	"strings"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// toDatabaseLower lowercases like the database's LOWER function, which only handles ASCII on SQLite
func toDatabaseLower(value string) string {
	if setting.Database.Type.IsSQLite3() {
		return util.ToLowerASCII(value)
	}
	return strings.ToLower(value)
}

func BuildCaseInsensitiveLike(key, value string) builder.Cond {
	return builder.Like{"LOWER(" + key + ")", toDatabaseLower(value)}
}

func BuildCaseInsensitiveWildcardLike(key, pattern string) builder.Cond {
	return BuildWildcardLike("LOWER("+key+")", toDatabaseLower(pattern))
}

// BuildWildcardLike matches a pattern where only "*" is a wildcard, without "*" it matches exactly
func BuildWildcardLike(key, pattern string) builder.Cond {
	if !strings.Contains(pattern, "*") {
		return builder.Eq{key: pattern}
	}
	return builder.Expr(key+" LIKE ? ESCAPE '!'", strings.NewReplacer("!", "!!", "%", "!%", "_", "!_", "[", "![", "*", "%").Replace(pattern))
}

func BuildCaseInsensitiveIn(key string, values []string) builder.Cond {
	incaseValues := make([]string, len(values))
	for i, value := range values {
		incaseValues[i] = toDatabaseLower(value)
	}
	return builder.In("LOWER("+key+")", incaseValues)
}

// BuilderDialect returns the xorm.Builder dialect of the engine
func BuilderDialect() string {
	switch {
	case setting.Database.Type.IsMySQL():
		return builder.MYSQL
	case setting.Database.Type.IsSQLite3():
		return builder.SQLITE
	case setting.Database.Type.IsPostgreSQL():
		return builder.POSTGRES
	case setting.Database.Type.IsMSSQL():
		return builder.MSSQL
	default:
		return ""
	}
}
