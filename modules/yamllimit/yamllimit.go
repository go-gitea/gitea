// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package yamllimit

import (
	"bytes"
	"io"

	"gitea.dev/modules/util"

	"go.yaml.in/yaml/v4"
)

// MaxAliasExpansion is the default alias budget for Unmarshal
const MaxAliasExpansion = 1024 * 1024

// RefuseTagDirectives rejects %TAG because the parser copies prefixes into tagged nodes.
func RefuseTagDirectives(content []byte) error {
	_, err := newLoader(content)
	return err
}

// newLoader returns a loader for the first document of content, which must not have %TAG directives
func newLoader(content []byte) (*yaml.Loader, error) {
	loader, err := yaml.NewLoader(bytes.NewReader(content), yaml.WithV3Defaults(), yaml.WithStreamNodes())
	if err != nil {
		return nil, err
	}
	var stream yaml.Node // with WithStreamNodes, the first node holds the directives of the first document
	if err := loader.Load(&stream); err != nil {
		return nil, err
	}
	if len(stream.Stream.TagDirectives) > 0 {
		return nil, util.NewInvalidArgumentErrorf("yaml: %s directives are not supported", "%TAG")
	}
	return loader, nil
}

// Unmarshal is yaml.Unmarshal without %TAG directives and with at most maxAliasExpansion
// nodes plus value bytes added by aliases, so a zero budget forbids aliases.
func Unmarshal(content []byte, maxAliasExpansion int, out any) error {
	loader, err := newLoader(content)
	if err != nil {
		return err
	}
	var node yaml.Node
	if err := loader.Load(&node); err != nil && err != io.EOF {
		return err
	}
	if !withinAliasBudget(&node, maxAliasExpansion) {
		return util.NewInvalidArgumentErrorf("yaml: aliases expand beyond the size limit: %d", maxAliasExpansion)
	}
	return node.Decode(out)
}

func withinAliasBudget(root *yaml.Node, remaining int) bool {
	active := map[*yaml.Node]bool{}
	var walk func(node, parent *yaml.Node, expanded bool) bool
	walk = func(node, parent *yaml.Node, expanded bool) bool {
		if node.Kind == yaml.AliasNode {
			if node.Alias == parent && parent.Kind == yaml.SequenceNode { // decoders never expand a sequence listing itself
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
