// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cvss

import (
	"strings"

	"gitea.dev/modules/util"

	gocvss31 "github.com/pandatix/go-cvss/31"
	gocvss40 "github.com/pandatix/go-cvss/40"
)

type Version string

const (
	Version31 Version = "3.1"
	Version40 Version = "4.0"
)

type Result struct {
	Version Version
	Vector  string
	Score   float64
	Rating  string
}

func DetectVersion(vector string) Version {
	switch {
	case strings.HasPrefix(vector, "CVSS:3.1/"):
		return Version31
	case strings.HasPrefix(vector, "CVSS:4.0/"):
		return Version40
	}
	return ""
}

// Parse uses the base score for 3.1, which defines several scores.
func Parse(vector string) (*Result, error) {
	vector = strings.TrimSpace(vector)
	result := &Result{Version: DetectVersion(vector), Vector: vector}
	var err error
	switch result.Version {
	case Version31:
		var parsed *gocvss31.CVSS31
		if parsed, err = gocvss31.ParseVector(vector); err == nil {
			result.Score = parsed.BaseScore()
			result.Rating, err = gocvss31.Rating(result.Score)
		}
	case Version40:
		var parsed *gocvss40.CVSS40
		if parsed, err = gocvss40.ParseVector(vector); err == nil {
			result.Score = parsed.Score()
			result.Rating, err = gocvss40.Rating(result.Score)
		}
	default:
		return nil, util.NewInvalidArgumentErrorf("unsupported CVSS vector, only 3.1 and 4.0 are supported")
	}
	if err != nil {
		return nil, util.NewInvalidArgumentErrorf("invalid CVSS %s vector: %v", result.Version, err)
	}
	result.Rating = strings.ToLower(result.Rating)
	return result, nil
}

type Metric struct {
	Key     string
	NameKey string // locale key
	Values  []MetricValue
}

type MetricValue struct {
	Key     string
	NameKey string // locale key
}

func metric(key string, values ...MetricValue) Metric {
	return Metric{Key: key, NameKey: "repo.security_advisories.cvss.metric." + key, Values: values}
}

func value(key, name string) MetricValue {
	return MetricValue{Key: key, NameKey: "repo.security_advisories.cvss.value." + name}
}

var (
	none, low, high    = value("N", "none"), value("L", "low"), value("H", "high")
	attackVector       = metric("AV", value("N", "network"), value("A", "adjacent"), value("L", "local"), value("P", "physical"))
	attackComplexity   = metric("AC", low, high)
	privilegesRequired = metric("PR", none, low, high)
)

var baseMetrics = map[Version][]Metric{
	Version31: {
		attackVector,
		attackComplexity,
		privilegesRequired,
		metric("UI", none, value("R", "required")),
		metric("S", value("U", "unchanged"), value("C", "changed")),
		metric("C", none, low, high),
		metric("I", none, low, high),
		metric("A", none, low, high),
	},
	Version40: {
		attackVector,
		attackComplexity,
		metric("AT", none, value("P", "present")),
		privilegesRequired,
		metric("UI", none, value("P", "passive"), value("A", "active")),
		metric("VC", none, low, high),
		metric("VI", none, low, high),
		metric("VA", none, low, high),
		metric("SC", none, low, high),
		metric("SI", none, low, high),
		metric("SA", none, low, high),
	},
}

// BaseMetrics returns the base metrics in vector order
func BaseMetrics(version Version) []Metric {
	return baseMetrics[version]
}
