// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package arch

import (
	"cmp"
	"strings"
)

// https://gitlab.archlinux.org/pacman/pacman/-/blob/d55b47e5512808b67bc944feb20c2bcc6c1a4c45/lib/libalpm/version.c

func parseEVR(evr string) (epoch, version, release string) {
	if before, after, f := strings.Cut(evr, ":"); f {
		epoch = before
		evr = after
	} else {
		epoch = "0"
	}

	if before, after, f := strings.Cut(evr, "-"); f {
		version = before
		release = after
	} else {
		version = evr
		release = "1"
	}
	return epoch, version, release
}

func compareSegments(a, b []string) int {
	for i := range min(len(a), len(b)) {
		if r := compare(a[i], b[i]); r != 0 {
			return r
		}
	}
	return cmp.Compare(len(a), len(b))
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// splitRuns splits a segment into alternating numeric and non-numeric runs,
// e.g. "0rc10" into "0", "rc", "10".
func splitRuns(s string) []string {
	var runs []string
	start := 0
	for i := 1; i < len(s); i++ {
		if isDigit(s[i]) != isDigit(s[start]) {
			runs = append(runs, s[start:i])
			start = i
		}
	}
	return append(runs, s[start:])
}

func compare(a, b string) int {
	if a == b {
		return 0
	}

	aRuns := splitRuns(a)
	bRuns := splitRuns(b)
	for i := range min(len(aRuns), len(bRuns)) {
		aRun, bRun := aRuns[i], bRuns[i]
		aNumeric := aRun == "" || isDigit(aRun[0])
		bNumeric := bRun == "" || isDigit(bRun[0])

		switch {
		case aNumeric && bNumeric:
			// Compare by value without converting, so long runs cannot overflow.
			aTrimmed := strings.TrimLeft(aRun, "0")
			bTrimmed := strings.TrimLeft(bRun, "0")
			if r := cmp.Compare(len(aTrimmed), len(bTrimmed)); r != 0 {
				return r
			}
			if r := strings.Compare(aTrimmed, bTrimmed); r != 0 {
				return r
			}
		case aNumeric:
			return 1
		case bNumeric:
			return -1
		default:
			if r := strings.Compare(aRun, bRun); r != 0 {
				return r
			}
		}
	}

	// A trailing non-numeric run sorts before the bare segment, e.g. "0rc" < "0".
	switch {
	case len(aRuns) > len(bRuns):
		if extra := aRuns[len(bRuns)]; extra != "" && isDigit(extra[0]) {
			return 1
		}
		return -1
	case len(bRuns) > len(aRuns):
		if extra := bRuns[len(aRuns)]; extra != "" && isDigit(extra[0]) {
			return -1
		}
		return 1
	default:
		return 0
	}
}

func compareVersions(a, b string) int {
	if a == b {
		return 0
	}

	epochA, versionA, releaseA := parseEVR(a)
	epochB, versionB, releaseB := parseEVR(b)

	if res := compareSegments([]string{epochA}, []string{epochB}); res != 0 {
		return res
	}

	if res := compareSegments(strings.Split(versionA, "."), strings.Split(versionB, ".")); res != 0 {
		return res
	}

	return compareSegments([]string{releaseA}, []string{releaseB})
}
