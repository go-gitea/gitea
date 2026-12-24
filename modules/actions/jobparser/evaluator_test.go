// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package jobparser

import (
	"fmt"
	"strings"
	"testing"

	"gitea.dev/actionslib/pkg/model"
	"gitea.dev/modules/util"

	"go.yaml.in/yaml/v4"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvaluationBudget(t *testing.T) {
	inputs := map[string]any{"x": strings.Repeat("a", 100*1024)}

	resolve := func(count int) error {
		with, spec := map[string]string{}, &model.WorkflowCall{Inputs: map[string]model.WorkflowCallInput{}}
		for i := range count {
			name := fmt.Sprintf("v%d", i)
			with[name] = "${{ inputs.x }}"
			spec.Inputs[name] = model.WorkflowCallInput{Type: "string"}
		}
		var job Job
		require.NoError(t, job.With.Encode(with))
		_, err := ResolveCallerInputs("caller", &job, spec, nil, nil, nil, inputs)
		return err
	}
	require.NoError(t, resolve(10))
	require.ErrorIs(t, resolve(11), util.ErrInvalidArgument)

	parse := func(name, matrix string, combinations int) error {
		_, err := Parse(fmt.Appendf(nil, `
on: push
jobs:
  build:
    name: %s
    runs-on: ubuntu-latest
    strategy: {matrix: {v: [0%s], %s}}
`, name, strings.Repeat(", 0", combinations-1), matrix), WithGitContext(&model.GithubContext{Event: inputs}), WithInputs(inputs))
		return err
	}
	require.NoError(t, parse("${{ inputs.x }}", "", 10))
	require.ErrorIs(t, parse("${{ inputs.x }}", "", 11), util.ErrInvalidArgument)
	assert.ErrorIs(t, parse(strings.Repeat("a", 100*1024)+"${{ matrix.v }}", "", 11), util.ErrInvalidArgument)
	assert.ErrorIs(t, parse("name", "w: [["+strings.Repeat("0, ", 2000)+"]]", 256), util.ErrInvalidArgument)
	assert.ErrorIs(t, parse("name", "include: ["+strings.Repeat("{w: 0}, ", 3000)+"]", 256), util.ErrInvalidArgument)
	assert.ErrorIs(t, parse("name", "w: [["+strings.Repeat("'${{ github }}', ", 11)+"]]", 1), util.ErrInvalidArgument)

	parseIncludes := func(jobs, values int) error {
		workflow := []byte("on: push\njobs:\n")
		for job := range jobs {
			workflow = fmt.Appendf(workflow, "  job%d:\n    runs-on: x\n    strategy:\n      matrix:\n        v: [0", job)
			for value := range values - 1 {
				workflow = fmt.Appendf(workflow, ", %d", value+1)
			}
			workflow = append(workflow, "]\n        include:\n"...)
			for value := range values {
				workflow = fmt.Appendf(workflow, "          - {v: %d, a: a%d, b: b%d, c: c%d}\n", value, value, value, value)
			}
		}
		_, err := Parse(workflow, WithGitContext(&model.GithubContext{}))
		return err
	}
	require.NoError(t, parseIncludes(1, 200))
	require.NoError(t, parseIncludes(4, 64))
	require.NoError(t, parseIncludes(1, MaxJobNumPerRun))

	// a stored job's if: is evaluated within the budget too; the sub-expressions of one if: share it,
	// while actionslib's own memory budget only applies per Evaluate call
	jobIf := func(value string) error {
		job := &Job{If: yaml.Node{Kind: yaml.ScalarNode, Value: value}}
		_, err := EvaluateJobIfExpression("job", job, nil, nil, nil, nil)
		return err
	}
	require.NoError(t, jobIf("${{ true }}"))
	require.ErrorIs(t, jobIf(strings.Repeat("${{ true }}", 200000)), util.ErrInvalidArgument)
}
