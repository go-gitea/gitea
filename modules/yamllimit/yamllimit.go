// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package yamllimit

import (
	"bytes"
	"io"

	"gitea.dev/modules/container"
	"gitea.dev/modules/util"

	"go.yaml.in/yaml/v4"
)

// MaxAliasExpansion uses the 1 MiB issue template read limit as the budget for extra nodes and value bytes.
const MaxAliasExpansion = 1024 * 1024

// RefuseTagDirectives rejects %TAG because the parser copies prefixes into tagged nodes.
func RefuseTagDirectives(content []byte) error {
	if bytes.IndexByte(content, '%') < 0 {
		return nil
	}
	_, err := newLoader(bytes.NewReader(content))
	return err
}

func newLoader(r io.Reader) (*yaml.Loader, error) {
	loader, err := yaml.NewLoader(r, yaml.WithV3Defaults(), yaml.WithStreamNodes())
	if err != nil {
		return nil, err
	}
	var stream yaml.Node // The first stream node carries the first document's directives.
	if err := loader.Load(&stream); err != nil {
		return nil, err
	}
	if len(stream.Stream.TagDirectives) > 0 {
		return nil, util.NewInvalidArgumentErrorf("yaml: %s directives are not supported", "%TAG")
	}
	return loader, nil
}

// Unmarshal rejects %TAG directives and limits alias expansion. A zero budget forbids aliases.
func Unmarshal(content []byte, maxAliasExpansion int, out any) error {
	return Decode(bytes.NewReader(content), maxAliasExpansion, out)
}

// Decode reads the first document and drains r so the reader's size limit applies to the whole input.
func Decode(r io.Reader, maxAliasExpansion int, out any) error {
	loader, err := newLoader(r)
	if err != nil {
		return err
	}
	var node yaml.Node
	if err := loader.Load(&node); err == io.EOF {
		return nil
	} else if err != nil {
		return err
	}
	if !withinAliasBudget(&node, maxAliasExpansion) {
		return util.NewInvalidArgumentErrorf("yaml: aliases expand beyond the size limit: %d", maxAliasExpansion)
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return err
	}
	if err := RefuseRepeatedKeys(&node); err != nil {
		return err
	}
	return node.Decode(out)
}

// RefuseRepeatedKeys rejects more than a few repeated keys, the decoder's error would list every pair of them.
func RefuseRepeatedKeys(root *yaml.Node) error {
	const maxRepeatedKeys = 10
	if count := countRepeatedKeys(root); count > maxRepeatedKeys {
		return util.NewInvalidArgumentErrorf("yaml: %d mapping keys are already defined", count)
	}
	return nil
}

func countRepeatedKeys(node *yaml.Node) (count int) {
	keys := make(container.Set[string])
	for i, child := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 && !keys.Add(child.Value) {
			count++
		}
		count += countRepeatedKeys(child)
	}
	return count
}

func withinAliasBudget(root *yaml.Node, limit int) bool {
	anchors := map[*yaml.Node]int{}
	added := 0
	var expandedSize func(node, parent *yaml.Node) int
	expandedSize = func(node, parent *yaml.Node) int {
		if node.Kind == yaml.AliasNode {
			size, walked := anchors[node.Alias]
			if !walked && (limit == 0 || node.Alias != parent || parent.Kind != yaml.SequenceNode) { // CFF ignores a license list's reference to itself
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
	return added <= limit
}
