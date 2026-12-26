// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

//go:build !bindata

package migration

import (
	"net/url"
	"os"
	"path"
	"path/filepath"

	"gitea.dev/modules/setting"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func openSchema(s string) (any, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	basename := path.Base(u.Path)
	filename := basename
	//
	// Schema reference each other within the schemas directory but
	// the tests run in the parent directory.
	//
	if _, err := os.Stat(filename); os.IsNotExist(err) {
		filename = filepath.Join("schemas", basename)
		if _, err := os.Stat(filename); os.IsNotExist(err) {
			filename = filepath.Join(setting.StaticRootPath, "modules/migration/schemas", basename)
		}
	}
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return jsonschema.UnmarshalJSON(f)
}
