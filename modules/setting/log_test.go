// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func initLoggersByConfig(t *testing.T, config string) (*log.LoggerManager, func()) {
	oldLogConfig := Log
	Log = LogGlobalConfig{}
	defer func() {
		Log = oldLogConfig
	}()

	cfg, err := NewConfigProviderFromData(config)
	assert.NoError(t, err)

	manager := log.NewManager()
	initManagedLoggers(manager, cfg)
	return manager, manager.Close
}

func toJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "\t")
	return string(b)
}

func TestLogConfigDefault(t *testing.T) {
	writerDump := `
{
	"console": {
		"BufferLen": 10000,
		"Colorize": false,
		"Expression": "",
		"Flags": "stdflags",
		"Level": "info",
		"Prefix": "",
		"StacktraceLevel": "none",
		"WriterOption": {
			"Stderr": false
		},
		"WriterType": "console"
	}
}
`

	for _, tt := range []struct {
		name, config, routerDump string
	}{
		{"Default", ``, writerDump},
		{"Disable", `
[log]
logger.router.MODE =
logger.xorm.MODE =
`, "{}"},
		{"LegacyDefault", `
[log]
MODE = console
`, writerDump},
	} {
		t.Run(tt.name, func(t *testing.T) {
			manager, managerClose := initLoggersByConfig(t, tt.config)
			defer managerClose()

			for _, logger := range []struct {
				name, expected string
			}{
				{log.DEFAULT, writerDump},
				{"access", "{}"},
				{"router", tt.routerDump},
				{"xorm", tt.routerDump},
			} {
				require.JSONEq(t, logger.expected, toJSON(manager.GetLogger(logger.name).DumpWriters()))
			}
		})
	}
}

func TestLogConfigLegacyMode(t *testing.T) {
	tempDir := t.TempDir()

	manager, managerClose := initLoggersByConfig(t, `
[log]
ROOT_PATH = `+tempDir+`
MODE = file
ROUTER = file
ACCESS = file
`)
	defer managerClose()

	writerDump := `
{
	"file": {
		"BufferLen": 10000,
		"Colorize": false,
		"Expression": "",
		"Flags": "stdflags",
		"Level": "info",
		"Prefix": "",
		"StacktraceLevel": "none",
		"WriterOption": {
			"Compress": true,
			"CompressionLevel": -1,
			"DailyRotate": true,
			"FileName": ` + toJSON(filepath.Join(tempDir, "gitea.log")) + `,
			"LogRotate": true,
			"MaxDays": 7,
			"MaxSize": 268435456
		},
		"WriterType": "file"
	}
}
`
	writerDumpAccess := `
{
	"file.access": {
		"BufferLen": 10000,
		"Colorize": false,
		"Expression": "",
		"Flags": "none",
		"Level": "info",
		"Prefix": "",
		"StacktraceLevel": "none",
		"WriterOption": {
			"Compress": true,
			"CompressionLevel": -1,
			"DailyRotate": true,
			"FileName": ` + toJSON(filepath.Join(tempDir, "access.log")) + `,
			"LogRotate": true,
			"MaxDays": 7,
			"MaxSize": 268435456
		},
		"WriterType": "file"
	}
}
`
	dump := manager.GetLogger(log.DEFAULT).DumpWriters()
	require.JSONEq(t, writerDump, toJSON(dump))

	dump = manager.GetLogger("access").DumpWriters()
	require.JSONEq(t, writerDumpAccess, toJSON(dump))

	dump = manager.GetLogger("router").DumpWriters()
	require.JSONEq(t, writerDump, toJSON(dump))
}

func TestLogConfigLoggerModes(t *testing.T) {
	for _, tt := range []struct {
		config                       string
		access, router, xorm, normal []string // names of the writers
	}{
		{"", nil, []string{"console"}, []string{"console"}, []string{"console"}},
		{"ENABLE_ACCESS_LOG = true\nDISABLE_ROUTER_LOG = false\nENABLE_XORM_LOG = true", nil, []string{"console"}, []string{"console"}, []string{"console"}},
		{"ENABLE_ACCESS_LOG = false\nDISABLE_ROUTER_LOG = true\nENABLE_XORM_LOG = false", nil, nil, nil, []string{"console"}},
		{"ACCESS = console\nROUTER = console\nXORM = console\nENABLE_ACCESS_LOG = false\nDISABLE_ROUTER_LOG = true\nENABLE_XORM_LOG = false", nil, nil, nil, []string{"console"}},
		{"ACCESS = console\nROUTER =\nXORM = c1\n[log.c1]\nMODE = console", []string{"console.access"}, []string{"console"}, []string{"c1"}, []string{"console"}},
		// the new option has precedence over the old mode unless it is empty, but not over the old switch
		{"ACCESS = c1\nlogger.access.MODE = console\nROUTER = c1\nlogger.router.MODE =\nENABLE_XORM_LOG = false\nlogger.xorm.MODE = console\n[log.c1]\nMODE = console", []string{"console.access"}, []string{"c1"}, nil, []string{"console"}},
		{"logger.access.MODE = ,\nlogger.router.MODE =\nlogger.xorm.MODE = ,\nlogger.default.MODE =", []string{"console.access"}, nil, []string{"console"}, nil},
	} {
		manager, managerClose := initLoggersByConfig(t, "[log]\n"+tt.config)
		for name, expected := range map[string][]string{"access": tt.access, "router": tt.router, "xorm": tt.xorm, log.DEFAULT: tt.normal} {
			assert.ElementsMatch(t, expected, slices.Collect(maps.Keys(manager.GetLogger(name).DumpWriters())), "logger %s with %s", name, tt.config)
		}
		managerClose()
	}
}

func TestValidateLogSettings(t *testing.T) {
	defer test.MockVariableValue(&StartupProblems, nil)()
	defer test.MockVariableValue(&Log)()

	cfg, err := NewConfigProviderFromData("[log]\nLEVEL = Warning\nSTACKTRACE_LEVEL = eror\n[log.file]\nLEVEL = wran\n[log.unused]\nLEVEL = Trace\nLOG_ROTATE = x\n")
	require.NoError(t, err)
	validateLogSettings(cfg)
	assert.Equal(t, log.WARN, Log.Level)
	assert.Equal(t, []StartupProblem{
		{log.ERROR, "Invalid config option `[log].STACKTRACE_LEVEL`: \"eror\" is not a valid log level, using \"none\" instead"},
		{log.ERROR, "Invalid config option `[log.file].LEVEL`: \"wran\" is not a valid log level, using \"warn\" instead"},
		{log.ERROR, "Invalid config option `[log.unused].LOG_ROTATE`: \"x\" is not a valid bool, using \"true\" instead"},
	}, StartupProblems)
}

func TestLogConfigNewConfig(t *testing.T) {
	manager, managerClose := initLoggersByConfig(t, `
[log]
logger.access.MODE = console
logger.xorm.MODE = console, console-1

[log.console]
LEVEL = warn

[log.console-1]
MODE = console
LEVEL = error
STDERR = true
`)
	defer managerClose()

	writerDump := `
{
	"console": {
		"BufferLen": 10000,
		"Colorize": false,
		"Expression": "",
		"Flags": "stdflags",
		"Level": "warn",
		"Prefix": "",
		"StacktraceLevel": "none",
		"WriterOption": {
			"Stderr": false
		},
		"WriterType": "console"
	},
	"console-1": {
		"BufferLen": 10000,
		"Colorize": false,
		"Expression": "",
		"Flags": "stdflags",
		"Level": "error",
		"Prefix": "",
		"StacktraceLevel": "none",
		"WriterOption": {
			"Stderr": true
		},
		"WriterType": "console"
	}
}
`
	writerDumpAccess := `
{
	"console.access": {
		"BufferLen": 10000,
		"Colorize": false,
		"Expression": "",
		"Flags": "none",
		"Level": "warn",
		"Prefix": "",
		"StacktraceLevel": "none",
		"WriterOption": {
			"Stderr": false
		},
		"WriterType": "console"
	}
}
`
	dump := manager.GetLogger("xorm").DumpWriters()
	require.JSONEq(t, writerDump, toJSON(dump))

	dump = manager.GetLogger("access").DumpWriters()
	require.JSONEq(t, writerDumpAccess, toJSON(dump))
}

func TestLogConfigModeFile(t *testing.T) {
	tempDir := t.TempDir()

	manager, managerClose := initLoggersByConfig(t, `
[log]
ROOT_PATH = `+tempDir+`
BUFFER_LEN = 10
MODE = file, file1

[log.file1]
MODE = file
LEVEL = error
STACKTRACE_LEVEL = fatal
EXPRESSION = filter
FLAGS = medfile
PREFIX = "[Prefix] "
FILE_NAME = file-xxx.log
LOG_ROTATE = false
MAX_SIZE_SHIFT = 1
DAILY_ROTATE = false
MAX_DAYS = 90
COMPRESS = false
COMPRESSION_LEVEL = 4
`)
	defer managerClose()

	writerDump := `
{
	"file": {
		"BufferLen": 10,
		"Colorize": false,
		"Expression": "",
		"Flags": "stdflags",
		"Level": "info",
		"Prefix": "",
		"StacktraceLevel": "none",
		"WriterOption": {
			"Compress": true,
			"CompressionLevel": -1,
			"DailyRotate": true,
			"FileName": ` + toJSON(filepath.Join(tempDir, "gitea.log")) + `,
			"LogRotate": true,
			"MaxDays": 7,
			"MaxSize": 268435456
		},
		"WriterType": "file"
	},
	"file1": {
		"BufferLen": 10,
		"Colorize": false,
		"Expression": "filter",
		"Flags": "medfile",
		"Level": "error",
		"Prefix": "[Prefix] ",
		"StacktraceLevel": "fatal",
		"WriterOption": {
			"Compress": false,
			"CompressionLevel": 4,
			"DailyRotate": false,
			"FileName": ` + toJSON(filepath.Join(tempDir, "file-xxx.log")) + `,
			"LogRotate": false,
			"MaxDays": 90,
			"MaxSize": 2
		},
		"WriterType": "file"
	}
}
`

	dump := manager.GetLogger(log.DEFAULT).DumpWriters()
	require.JSONEq(t, writerDump, toJSON(dump))
}
