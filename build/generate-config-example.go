// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// generate-config-example generates app.example.ini from the structs which declare the options:
// the name, the default value and the comment of a field become the documentation of the option.
// The template only has the order of the sections, their introductions and examples of sections with custom names.
//
// The value in the "example" tag of a field is shown instead of the default value.

//go:build ignore

package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	gitea_log "gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/services/cron"
)

const (
	templatePath = "build/app.example.ini.tmpl"
	outputPath   = "custom/conf/app.example.ini"
	workPath     = "/gitea-work-path" // defaults inside of it are shown as relative paths
)

var sourceDirs = []string{"modules/setting", "services/cron"}

// fieldName identifies the struct by the names and tags of its fields, because many structs have no type name
type fieldName struct{ structFields, name string }

type generator struct {
	comments map[fieldName]string
	options  map[string][]*setting.DeclaredOption // by section
	rendered map[fieldName]bool
}

func (g *generator) parseComments(dir string) error {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return err
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		for n := range ast.Preorder(file) {
			if st, ok := n.(*ast.StructType); ok {
				err = errors.Join(err, g.addComments(st))
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func (g *generator) addComments(st *ast.StructType) error {
	var fields string
	comments := map[string]string{}
	for _, field := range st.Fields.List {
		tag := ""
		if field.Tag != nil {
			tag = strings.Trim(field.Tag.Value, "`")
		}
		if len(field.Names) == 0 { // embedded
			fields += " " + tag + "\n"
		}
		for i, ident := range field.Names {
			fields += ident.Name + " " + tag + "\n"
			if i == 0 {
				comments[ident.Name] = field.Doc.Text()
			}
		}
	}
	for name, comment := range comments {
		id := fieldName{fields, name}
		if old, ok := g.comments[id]; ok && old != comment {
			return fmt.Errorf("the field %s has different comments in structs with the same fields", name)
		}
		g.comments[id] = comment
	}
	return nil
}

func fieldNameOf(opt *setting.DeclaredOption) fieldName {
	var fields string
	for field := range opt.Struct.Fields() {
		if !field.Anonymous {
			fields += field.Name
		}
		fields += " " + string(field.Tag) + "\n"
	}
	return fieldName{fields, opt.Field.Name}
}

// loadOptions loads the settings from a config which only has the empty sections
func (g *generator) loadOptions(sections []string) (err error) {
	setting.AppWorkPath, setting.CustomPath = workPath, filepath.Join(workPath, "custom")
	setting.CfgProvider, err = setting.NewConfigProviderFromData("[" + strings.Join(sections, "]\n[") + "]\n")
	if err != nil {
		return err
	}
	gitea_log.SetupStderrLogger(gitea_log.DEFAULT, "console", gitea_log.FATAL) // the empty sections are not always valid
	setting.ValidateSettings()

	// some tasks are only registered if the feature is enabled
	setting.LFS.StartServer = true
	setting.Audit.RecordOutput = setting.AuditRecordOutputDatabase
	cron.CheckConfig()

	for _, opt := range setting.DeclaredOptions() {
		g.options[opt.Section] = append(g.options[opt.Section], opt)
	}
	return nil
}

// renderOptions renders the options of a section in the order of the struct fields, or only the given ones
func (g *generator) renderOptions(section string, keys ...string) (string, error) {
	options := slices.Clone(g.options[section])
	if len(keys) > 0 {
		options = slices.DeleteFunc(options, func(opt *setting.DeclaredOption) bool { return !slices.Contains(keys, opt.Key) })
	}
	if len(options) == 0 || len(keys) > 0 && len(options) != len(keys) {
		return "", fmt.Errorf("section [%s] doesn't declare the options %q", section, keys)
	}
	var sb strings.Builder
	for i, opt := range options {
		id := fieldNameOf(opt)
		g.rendered[id] = true
		comment := strings.TrimSpace(g.comments[id])
		if enum := opt.Field.Tag.Get("enum"); enum != "" {
			for val := range strings.SplitSeq(enum, ",") {
				if !strings.Contains(comment, val) {
					return "", fmt.Errorf("the comment of [%s].%s doesn't mention the valid value %q", section, opt.Key, val)
				}
			}
		}
		if comment != "" {
			if i > 0 {
				sb.WriteString(";;\n")
			}
			for line := range strings.SplitSeq(comment, "\n") {
				sb.WriteString(strings.TrimRight(";; "+line, " ") + "\n")
			}
		}
		value, ok := opt.Field.Tag.Lookup("example")
		if !ok {
			value = strings.TrimPrefix(filepath.ToSlash(opt.Default), workPath+"/")
		}
		sb.WriteString(strings.TrimRight(";"+opt.Key+" = "+value, " ") + "\n")
	}
	return strings.TrimSuffix(sb.String(), "\n"), nil
}

// uncomment activates options which have to be set by the user
func uncomment(args ...string) string {
	keys, content := args[:len(args)-1], "\n"+args[len(args)-1]
	for _, key := range keys {
		content = strings.Replace(content, "\n;"+key+" =", "\n"+key+" =", 1)
	}
	return content[1:]
}

func (g *generator) checkUndocumented(sections []string) error {
	undocumented := map[string]bool{}
	for section, options := range g.options {
		for _, opt := range options {
			// the cron tasks share their options, but every task needs its section
			if !g.rendered[fieldNameOf(opt)] || strings.HasPrefix(section, "cron.") && !slices.Contains(sections, section) {
				undocumented["["+section+"]."+opt.Key] = true
			}
		}
	}
	if len(undocumented) > 0 {
		return fmt.Errorf("%s doesn't contain these options:\n%s", templatePath, strings.Join(slices.Sorted(maps.Keys(undocumented)), "\n"))
	}
	return nil
}

func (g *generator) run() error {
	for _, dir := range sourceDirs {
		if err := g.parseComments(dir); err != nil {
			return err
		}
	}

	var sections []string
	collectSections := func(section string, _ ...string) string {
		sections = append(sections, section)
		return ""
	}
	tmpl, err := template.New(filepath.Base(templatePath)).Funcs(template.FuncMap{"options": collectSections, "uncomment": uncomment}).ParseFiles(templatePath)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, nil); err != nil {
		return err
	}
	if err := g.loadOptions(sections); err != nil {
		return err
	}

	buf.Reset()
	if err := tmpl.Funcs(template.FuncMap{"options": g.renderOptions}).Execute(&buf, nil); err != nil {
		return err
	}
	if err := g.checkUndocumented(sections); err != nil {
		return err
	}
	return os.WriteFile(outputPath, buf.Bytes(), 0o644)
}

func main() {
	_ = os.Setenv("GITEA_I_AM_BEING_UNSAFE_RUNNING_AS_ROOT", "true") // it only reads the defaults
	g := &generator{comments: map[fieldName]string{}, options: map[string][]*setting.DeclaredOption{}, rendered: map[fieldName]bool{}}
	if err := g.run(); err != nil {
		log.Fatal(err)
	}
}
