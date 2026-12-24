// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package jobparser

import (
	"reflect"

	"gitea.dev/actionslib/pkg/expreval"
	"gitea.dev/actionslib/pkg/exprparser"
	"gitea.dev/actionslib/pkg/model"
	"gitea.dev/modules/util"

	"go.yaml.in/yaml/v4"
)

// maxEvaluatedSize is what one budget may charge together: Parse shares one budget across all expressions of a workflow,
// the evaluators for stored jobs (if, concurrency, workflow_call outputs) get one per call. GitHub also limits the outputs of a job to 1 MiB.
const maxEvaluatedSize = 1024 * 1024

type evaluationBudget struct {
	used int
}

func (b *evaluationBudget) spend(size int) error {
	if b.used += size; b.used > maxEvaluatedSize {
		return util.NewInvalidArgumentErrorf("the evaluated expressions and matrices exceed the maximum total size of %d bytes", maxEvaluatedSize)
	}
	return nil
}

func (b *evaluationBudget) newEvaluator(interpreter exprparser.Interpreter) expreval.Evaluator {
	return expreval.New(func(input string, defaultStatusCheck exprparser.DefaultStatusCheck) (any, error) {
		if err := b.spend(len(input)); err != nil { // a matrix evaluates the same expressions for each combination
			return nil, err
		}
		value, err := interpreter.Evaluate(input, defaultStatusCheck)
		if err != nil {
			return nil, err
		}
		return value, b.spendValue(reflect.ValueOf(value))
	})
}

func (b *evaluationBudget) spendValue(value reflect.Value) error {
	switch value.Kind() {
	case reflect.String:
		return b.spend(value.Len())
	case reflect.Interface, reflect.Pointer:
		return b.spendValue(value.Elem())
	case reflect.Slice, reflect.Array:
		for i := range value.Len() {
			if err := b.spendValue(value.Index(i)); err != nil {
				return err
			}
		}
	case reflect.Map:
		for key, item := range value.Seq2() {
			if err := b.spendValue(key); err != nil {
				return err
			}
			if err := b.spendValue(item); err != nil {
				return err
			}
		}
	case reflect.Struct:
		for _, field := range value.Fields() {
			if err := b.spendValue(field); err != nil {
				return err
			}
		}
	}
	return b.spend(8)
}

// expandMatrix first charges the values that are copied for each combination.
func (b *evaluationBudget) expandMatrix(strategy *Strategy) ([]model.MatrixCombination, error) {
	size, combinations := 0, 1
	for i := 1; i < len(strategy.RawMatrix.Content); i += 2 {
		key, values := strategy.RawMatrix.Content[i-1].Value, strategy.RawMatrix.Content[i]
		if key == "include" || key == "exclude" {
			size += countNodes(values) / 2 // each value is only compared, not copied
			continue
		}
		valueCount := max(len(values.Content), 1)
		combinations = min(combinations*valueCount, model.MaxMatrixCombinations)
		size += 8 * countNodes(values) / valueCount
	}
	if err := b.spend(size * combinations); err != nil {
		return nil, err
	}
	return (&model.Job{Strategy: strategy.actStrategy()}).MatrixCombinations()
}

func countNodes(node *yaml.Node) int {
	count := 1
	for _, child := range node.Content {
		count += countNodes(child)
	}
	return count
}

func NewEvaluator(interpreter exprparser.Interpreter) expreval.Evaluator {
	return new(evaluationBudget).newEvaluator(interpreter)
}
