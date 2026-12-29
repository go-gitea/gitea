// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package jobparser

import (
	"fmt"
	"strings"
	"testing"

	"gitea.dev/actionslib/pkg/model"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

func TestEvaluationBudget(t *testing.T) {
	inputs := map[string]any{"x": strings.Repeat("a", 40*1024)}
	parse := func(name, values, matrix string) error {
		_, err := Parse(fmt.Appendf(nil, `
on: push
jobs:
  build:
    name: %s
    runs-on: ubuntu-latest
    strategy: {matrix: {v: [%s], %s}}
`, name, values, matrix), WithGitContext(&model.GithubContext{Event: inputs}), WithInputs(inputs))
		return err
	}
	repeat := strings.Repeat

	var values, includes strings.Builder
	for i := range MaxJobNumPerRun {
		fmt.Fprintf(&values, "%d, ", i)
		fmt.Fprintf(&includes, "{v: %d, a: a%d, b: b%d, c: c%d}, ", i, i, i, i)
	}
	require.NoError(t, parse("name", values.String(), "include: ["+includes.String()+"]"))

	defer test.MockVariableValue(&maxEvaluatedSize, 1024*1024)()
	require.NoError(t, parse("${{ inputs.x }}", repeat("0, ", 25), ""))
	require.ErrorIs(t, parse("${{ inputs.x }}", repeat("0, ", 26), ""), util.ErrInvalidArgument)
	assert.ErrorIs(t, parse(repeat("a", 40*1024)+"${{ matrix.v }}", repeat("0, ", 26), ""), util.ErrInvalidArgument)
	assert.ErrorIs(t, parse("name", repeat("0, ", 256), "w: [["+repeat("0, ", 2000)+"]]"), util.ErrInvalidArgument)
	assert.ErrorIs(t, parse("name", "0", "w: [["+repeat("'${{ github }}', ", 26)+"]]"), util.ErrInvalidArgument)

	with, spec := map[string]string{}, &model.WorkflowCall{Inputs: map[string]model.WorkflowCallInput{}}
	for i := range 26 {
		name := fmt.Sprintf("v%d", i)
		with[name] = "${{ inputs.x }}"
		spec.Inputs[name] = model.WorkflowCallInput{Type: "string"}
	}
	var job Job
	require.NoError(t, job.With.Encode(with))
	_, err := ResolveCallerInputs("caller", &job, spec, nil, nil, nil, inputs)
	assert.ErrorIs(t, err, util.ErrInvalidArgument)

	_, err = EvaluateJobIfExpression("job", &Job{If: yaml.Node{Kind: yaml.ScalarNode, Value: repeat("${{ true }}", 20000)}}, nil, nil, nil, nil)
	assert.ErrorIs(t, err, util.ErrInvalidArgument)
}
