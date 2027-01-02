// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migration

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gitea.dev/modules/json"
	"gitea.dev/modules/log"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v4"
)

// schemaLoader implements jsonschema.URLLoader
type schemaLoader struct{}

func (l *schemaLoader) Load(url string) (any, error) {
	return openSchema(url)
}

// FileDecoder reuses compiled schemas across files in one repository dump.
type FileDecoder struct {
	compiler *jsonschema.Compiler
}

func NewFileDecoder(validation bool) *FileDecoder {
	decoder := &FileDecoder{}
	if validation {
		decoder.compiler = jsonschema.NewCompiler()
		decoder.compiler.UseLoader(&schemaLoader{})
	}
	return decoder
}

// Load project data from file, with optional validation.
func Load(filename string, data any, validation bool) error {
	bs, err := os.ReadFile(filename)
	if err != nil {
		return err
	}
	return NewFileDecoder(validation).decode(bs, data, strings.HasSuffix(filename, ".json"))
}

func (d *FileDecoder) DecodeYAML(bs []byte, data any) error {
	return d.decode(bs, data, false)
}

func (d *FileDecoder) decode(bs []byte, data any, isJSON bool) error {
	if d.compiler != nil {
		if err := d.validate(bs, data, isJSON); err != nil {
			return err
		}
	}
	return unmarshal(bs, data, isJSON)
}

func unmarshal(bs []byte, data any, isJSON bool) error {
	if isJSON {
		return json.Unmarshal(bs, data)
	}
	return yaml.Unmarshal(bs, data)
}

func (d *FileDecoder) validate(bs []byte, datatype any, isJSON bool) error {
	var v any
	err := unmarshal(bs, &v, isJSON)
	if err != nil {
		return err
	}
	if !isJSON {
		v = toStringKeys(v)
	}

	var schemaFilename string
	switch datatype := datatype.(type) {
	case *map[string]string:
		schemaFilename = "metadata.json#/definitions/repository"
	case *Topics:
		schemaFilename = "metadata.json#/definitions/topics"
	case *[]*Label:
		schemaFilename = "metadata.json#/definitions/labels"
	case *[]*Release:
		schemaFilename = "metadata.json#/definitions/releases"
	case *[]*PullRequest:
		schemaFilename = "metadata.json#/definitions/pullRequests"
	case *[]*Comment:
		schemaFilename = "metadata.json#/definitions/comments"
	case *[]*Review:
		schemaFilename = "metadata.json#/definitions/reviews"
	case *[]*Issue:
		schemaFilename = "issue.json"
	case *[]*Milestone:
		schemaFilename = "milestone.json"
	default:
		return fmt.Errorf("no migration schema for %T", datatype)
	}

	sch, err := d.compiler.Compile(schemaFilename)
	if err != nil {
		return err
	}
	err = sch.Validate(v)
	if err != nil {
		log.Error("migration validation with %s failed:\n%#v", schemaFilename, err)
	}
	return err
}

func toStringKeys(val any) any {
	switch val := val.(type) {
	case map[string]any:
		m := make(map[string]any)
		for k, v := range val {
			m[k] = toStringKeys(v)
		}
		return m
	case []any:
		l := make([]any, len(val))
		for i, v := range val {
			l[i] = toStringKeys(v)
		}
		return l
	case time.Time:
		return val.Format(time.RFC3339)
	default:
		return val
	}
}
