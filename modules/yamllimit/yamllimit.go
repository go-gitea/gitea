// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package yamllimit

import (
	"bytes"
	"io"

	"gitea.dev/modules/util"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/aliasdata"
)

const MaxAliasExpansion = 1024 * 1024

var noAliases, _ = aliasdata.New(aliasdata.WithDisable(true))

// RefuseTagDirectives rejects %TAG because the parser copies prefixes into tagged nodes.
func RefuseTagDirectives(content []byte) error {
	loader, _ := yaml.NewLoader(bytes.NewReader(content), yaml.WithV3Defaults(), yaml.WithStreamNodes())
	return refuseTagDirectives(loader)
}

func refuseTagDirectives(loader *yaml.Loader) error {
	var stream yaml.Node
	if err := loader.Load(&stream); err != nil || len(stream.Stream.TagDirectives) == 0 {
		return err
	}
	return util.NewInvalidArgumentErrorf("yaml: %s directives are not supported", "%TAG")
}

// Unmarshal rejects tag directives and bounds alias expansion. A zero budget forbids aliases.
func Unmarshal(content []byte, maxAliasExpansion int, out any) error {
	options := []yaml.Option{yaml.WithV3Defaults(), yaml.WithStreamNodes()}
	if maxAliasExpansion == 0 {
		options = append(options, yaml.WithPlugin(noAliases))
	}
	loader, _ := yaml.NewLoader(bytes.NewReader(content), options...)
	if err := refuseTagDirectives(loader); err != nil {
		return err
	}
	var node yaml.Node
	if err := loader.Load(&node); err != nil && err != io.EOF {
		if maxAliasExpansion == 0 {
			return util.NewInvalidArgumentErrorf("%v", err)
		}
		return err
	}
	if maxAliasExpansion > 0 && !withinAliasBudget(&node, maxAliasExpansion) {
		return util.NewInvalidArgumentErrorf("yaml: aliases expand beyond the size limit: %d", maxAliasExpansion)
	}
	return node.Decode(out)
}

func withinAliasBudget(root *yaml.Node, remaining int) bool {
	active := map[*yaml.Node]bool{}
	var walk func(node, parent *yaml.Node, expanded bool) bool
	walk = func(node, parent *yaml.Node, expanded bool) bool {
		if node.Kind == yaml.AliasNode {
			if node.Alias == parent && parent.Kind == yaml.SequenceNode { // CFF permits self-referential license lists.
				return true
			}
			return !active[node.Alias] && walk(node.Alias, nil, true)
		}
		if expanded {
			remaining -= 1 + len(node.Value)
			if remaining < 0 {
				return false
			}
		}
		if node.Anchor != "" {
			active[node] = true
			defer delete(active, node)
		}
		for _, child := range node.Content {
			if !walk(child, node, expanded) {
				return false
			}
		}
		return true
	}
	return walk(root, nil, false)
}
