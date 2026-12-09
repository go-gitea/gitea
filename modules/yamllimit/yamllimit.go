// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package yamllimit

import (
	"bytes"

	"gitea.dev/modules/util"

	"go.yaml.in/yaml/v4"
)

// MaxAliasExpansion suits values that are stored or rendered, which copy every alias
const MaxAliasExpansion = 1024 * 1024

// RefuseTagDirectives returns an error if the first document declares %TAG directives, whose prefix the parser copies into every tagged node
func RefuseTagDirectives(content []byte) error {
	loader, err := yaml.NewLoader(bytes.NewReader(content), yaml.WithV3Defaults(), yaml.WithStreamNodes())
	if err != nil {
		return err
	}
	var stream yaml.Node
	if err = loader.Load(&stream); err != nil || len(stream.Stream.TagDirectives) == 0 {
		return err
	}
	return util.NewInvalidArgumentErrorf("yaml: %s directives are not supported", "%TAG")
}

// Unmarshal is yaml.Unmarshal that refuses %TAG directives and aliases adding more than maxAliasExpansion
func Unmarshal(content []byte, maxAliasExpansion int, out any) error {
	if err := RefuseTagDirectives(content); err != nil {
		return err
	}
	var node yaml.Node
	if err := yaml.Unmarshal(content, &node); err != nil {
		return err
	}
	if aliasExpansion(&node, maxAliasExpansion) > maxAliasExpansion {
		return util.NewInvalidArgumentErrorf("yaml: aliases expand beyond the size limit: %d", maxAliasExpansion)
	}
	return node.Decode(out)
}

// aliasExpansion returns the number of nodes plus value bytes the aliases below root add when decoded, capped at limit+1
func aliasExpansion(root *yaml.Node, limit int) int {
	anchors := map[*yaml.Node]int{}
	added := 0
	var expandedSize func(node, parent *yaml.Node) int
	expandedSize = func(node, parent *yaml.Node) int {
		if node.Kind == yaml.AliasNode {
			size, walked := anchors[node.Alias]
			if !walked && (node.Alias != parent || parent.Kind != yaml.SequenceNode) { // decoders never expand a sequence listing itself
				size = limit + 1
			}
			added = min(added+size, limit+1)
			return size
		}
		size := 1 + len(node.Value)
		for _, child := range node.Content {
			size = min(size+expandedSize(child, node), limit+1)
		}
		if node.Anchor != "" {
			anchors[node] = size
		}
		return size
	}
	expandedSize(root, nil)
	return added
}
