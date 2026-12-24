// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package db

import (
	"strings"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// toDatabaseLower lowercases a value the same way as the database's LOWER function
// * SQLite: only cast ASCII chars because it doesn't handle complete Unicode case folding
// * Other databases: use database's string function, assuming that they are able to handle complete Unicode case folding correctly
func toDatabaseLower(value string) string {
	// ToLowerASCII is about 7% faster than ToUpperASCII (according to Golang's benchmark)
	if setting.Database.Type.IsSQLite3() {
		return util.ToLowerASCII(value)
	}
	return strings.ToLower(value)
}

// BuildCaseInsensitiveLike returns a case-insensitive LIKE condition for the given key and value.
// Cast the search value and the database column value to the same case for case-insensitive matching.
func BuildCaseInsensitiveLike(key, value string) builder.Cond {
	return builder.Like{"LOWER(" + key + ")", toDatabaseLower(value)}
}

func BuildCaseInsensitiveWildcardLike(key, pattern string) builder.Cond {
	return BuildWildcardLike("LOWER("+key+")", toDatabaseLower(pattern))
}

// BuildWildcardLike builds a LIKE condition where only "*" is a wildcard, a pattern without "*" matches substrings
func BuildWildcardLike(key, pattern string) builder.Cond {
	if !strings.Contains(pattern, "*") {
		pattern = "*" + pattern + "*"
	}
	return builder.Expr(key+" LIKE ? ESCAPE '!'", strings.NewReplacer("!", "!!", "%", "!%", "_", "!_", "*", "%").Replace(pattern))
}

// BuildCaseInsensitiveIn returns a condition to check if the given value is in the given values case-insensitively.
// See BuildCaseInsensitiveLike for more details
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
