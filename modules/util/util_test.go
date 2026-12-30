// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package util

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_NormalizeEOL(t *testing.T) {
	data1 := []string{
		"",
		"This text starts with empty lines",
		"another",
		"",
		"",
		"",
		"Some other empty lines in the middle",
		"more.",
		"And more.",
		"Ends with empty lines too.",
		"",
		"",
		"",
	}

	data2 := []string{
		"This text does not start with empty lines",
		"another",
		"",
		"",
		"",
		"Some other empty lines in the middle",
		"more.",
		"And more.",
		"Ends without EOLtoo.",
	}

	for _, data := range [][]string{data1, data2} {
		unix := []byte(strings.Join(data, "\n"))
		for _, input := range [][]byte{[]byte(strings.Join(data, "\r\n")), []byte(strings.Join(data, "\r")), unix} {
			assert.Equal(t, unix, NormalizeEOL(input))
		}
	}

	assert.Equal(t, []byte("one liner"), NormalizeEOL([]byte("one liner")))
	assert.Equal(t, []byte("\n"), NormalizeEOL([]byte("\n")))
	assert.Equal(t, []byte("\ntwo liner"), NormalizeEOL([]byte("\ntwo liner")))
	assert.Equal(t, []byte("two liner\n"), NormalizeEOL([]byte("two liner\n")))
	assert.Equal(t, []byte{}, NormalizeEOL([]byte{}))

	assert.Equal(t, []byte("mix\nand\nmatch\n."), NormalizeEOL([]byte("mix\r\nand\rmatch\n.")))
}

func Test_RandomInt(t *testing.T) {
	randInt := CryptoRandomInt(255)
	assert.GreaterOrEqual(t, randInt, int64(0))
	assert.LessOrEqual(t, randInt, int64(255))
}

func Test_RandomString(t *testing.T) {
	str1 := CryptoRandomString(32)
	var err error
	matches, err := regexp.MatchString(`^[a-zA-Z0-9]{32}$`, str1)
	assert.NoError(t, err)
	assert.True(t, matches)

	str2 := CryptoRandomString(32)
	matches, err = regexp.MatchString(`^[a-zA-Z0-9]{32}$`, str1)
	assert.NoError(t, err)
	assert.True(t, matches)

	assert.NotEqual(t, str1, str2)

	str3 := CryptoRandomString(256)
	matches, err = regexp.MatchString(`^[a-zA-Z0-9]{256}$`, str3)
	assert.NoError(t, err)
	assert.True(t, matches)

	str4 := CryptoRandomString(256)
	matches, err = regexp.MatchString(`^[a-zA-Z0-9]{256}$`, str4)
	assert.NoError(t, err)
	assert.True(t, matches)

	assert.NotEqual(t, str3, str4)
}

func Test_RandomBytes(t *testing.T) {
	for _, length := range []int64{32, 256} {
		bytes1 := CryptoRandomBytes(length)
		bytes2 := CryptoRandomBytes(length)
		assert.NotEqual(t, bytes1, bytes2)
	}
}

// Test case for any function which accepts and returns a single string.
type StringTest struct {
	in, out string
}

var lowerTests = []StringTest{
	{"", ""},
	{"ABC", "abc"},
	{"AbC123_", "abc123_"},
	{"LONG\u0250string\u0250WITH\u0250non-ascii\u2C6FCHARS\u0080\uFFFF", "long\u0250string\u0250with\u0250non-ascii\u2C6Fchars\u0080\uFFFF"},
	{"lél", "lél"},
	{"LÉL", "lÉl"},
}

func TestToLowerASCII(t *testing.T) {
	for _, tc := range lowerTests {
		assert.Equal(t, ToLowerASCII(tc.in), tc.out)
	}
}

func BenchmarkToLower(b *testing.B) {
	for _, tc := range lowerTests {
		b.Run(tc.in, func(b *testing.B) {
			for b.Loop() {
				ToLowerASCII(tc.in)
			}
		})
	}
}

func TestToTitleCase(t *testing.T) {
	assert.Equal(t, `Foo Bar Baz`, ToTitleCase(`foo bar baz`))
	assert.Equal(t, `Foo Bar Baz`, ToTitleCase(`FOO BAR BAZ`))
}

func TestNormalizeStringEOL(t *testing.T) {
	assert.Equal(t, "test\ndata", NormalizeStringEOL("test\r\ndata"))
	assert.Equal(t, " test\ndata\n ", NormalizeStringEOL(" test\rdata\r "))
}

func TestOptionalArg(t *testing.T) {
	foo := func(_ any, optArg ...int) int {
		return OptionalArg(optArg)
	}
	bar := func(_ any, optArg ...int) int {
		return OptionalArg(optArg, 42)
	}
	assert.Equal(t, 0, foo(nil))
	assert.Equal(t, 100, foo(nil, 100))
	assert.Equal(t, 42, bar(nil))
	assert.Equal(t, 100, bar(nil, 100))
}

func TestToInt64UintOverflow(t *testing.T) {
	v, err := ToInt64(uint64(math.MaxInt64))
	assert.NoError(t, err)
	assert.Equal(t, int64(math.MaxInt64), v)

	_, err = ToInt64(uint64(math.MaxInt64) + 1)
	assert.Error(t, err)

	_, err = ToInt64(^uint64(0))
	assert.Error(t, err)

	if strconv.IntSize == 64 {
		_, err = ToInt64(uint(uint64(math.MaxInt64) + 1))
		assert.Error(t, err)
	}

	v, err = ToInt64(uint32(math.MaxUint32))
	assert.NoError(t, err)
	assert.Equal(t, int64(math.MaxUint32), v)
}

func TestPathEscapeSegments(t *testing.T) {
	assert.Equal(t, "a", PathEscapeSegments("a"))
	assert.Equal(t, "a/b", PathEscapeSegments("a/b"))
	assert.Equal(t, "a/b%20c", PathEscapeSegments("a/b c"))
	assert.Equal(t, "a/b+c", PathEscapeSegments("a/b+c"))
}
