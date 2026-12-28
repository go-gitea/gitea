// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"fmt"
	golog "log"
	"os"
	"path/filepath"
	"strings"

	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"
)

type LogGlobalConfig struct {
	// Root path for the log files - defaults to "{AppWorkPath}/log"
	RootPath string `example:""`

	// Either "console", "file" or "conn"
	// Use comma to separate multiple modes, e.g. "console, file"
	Mode string

	// Either "Trace", "Debug", "Info", "Warn", "Error" or "None"
	Level log.Level

	// Print Stacktrace with logs (rarely helpful, do not set) Either "Trace", "Debug", "Info", "Warn", "Error" or "None"
	StacktraceLogLevel log.Level `ini:"STACKTRACE_LEVEL"`

	// Buffer length of the channel, keep it as it is if you don't know what it is.
	BufferLen int

	// Collect SSH logs (Creates log from ssh git request)
	EnableSSHLog bool

	// Print request id which parsed from request headers in access log, when access log is enabled.
	// * E.g:
	// * In request Header:         X-Request-ID: test-id-123
	// * Configuration in app.ini:  REQUEST_ID_HEADERS = X-Request-ID
	// * Print in log:              127.0.0.1:58384 - - [14/Feb/2023:16:33:51 +0800] "test-id-123"
	//
	// If you configure more than one in the .ini file, it will match in the order of configuration,
	// and the first match will be finally printed in the log.
	// * E.g:
	// * In request Header:         X-Trace-ID: trace-id-1q2w3e4r
	// * Configuration in app.ini:  REQUEST_ID_HEADERS = X-Request-ID, X-Trace-ID, X-Req-ID
	// * Print in log:              127.0.0.1:58384 - - [14/Feb/2023:16:33:51 +0800] "trace-id-1q2w3e4r"
	RequestIDHeaders []string

	// Sets the template used to create the access log.
	AccessLogTemplate string
}

var Log LogGlobalConfig

const accessLogTemplateDefault = `{{.Ctx.RemoteHost}} - {{.Identity}} {{.Start.Format "[02/Jan/2006:15:04:05 -0700]" }} "{{.Ctx.Req.Method}} {{.Ctx.Req.URL.RequestURI}} {{.Ctx.Req.Proto}}" {{.ResponseWriter.Status}} {{.ResponseWriter.Size}} "{{.Ctx.Req.Referer}}" "{{.Ctx.Req.UserAgent}}"`

func loadLogGlobalFrom(rootCfg ConfigProvider) {
	Log = LogGlobalConfig{
		RootPath:           filepath.Join(AppWorkPath, "log"),
		Mode:               "console",
		Level:              log.INFO,
		StacktraceLogLevel: log.NONE,
		BufferLen:          10000,
		AccessLogTemplate:  accessLogTemplateDefault,
	}
	mustMapSetting(rootCfg, "log", &Log)
	if !filepath.IsAbs(Log.RootPath) {
		Log.RootPath = filepath.Join(AppWorkPath, Log.RootPath)
	}
	Log.RootPath = util.FilePathJoinAbs(Log.RootPath)
}

// loadLoggerMode returns the names of the writers, "," means those of [log].MODE, a disabled logger keeps its writers
func loadLoggerMode(rootCfg ConfigProvider, loggerName string) (mode string, disabled bool) {
	sec := rootCfg.Section("log")
	modeKey := "logger." + loggerName + ".MODE"
	mode, exists := sec.Key(modeKey).String(), sec.HasKey(modeKey)

	old, hasOld := map[string]struct {
		modeKey, switchKey string
		disabledValue      bool
	}{
		"access": {"ACCESS", "ENABLE_ACCESS_LOG", false},
		"router": {"ROUTER", "DISABLE_ROUTER_LOG", true},
		"xorm":   {"XORM", "ENABLE_XORM_LOG", false},
	}[loggerName]
	if hasOld {
		deprecatedSetting(rootCfg, "log", old.modeKey, "log", modeKey)
		deprecatedSetting(rootCfg, "log", old.switchKey, "log", modeKey)
		mode = util.IfZero(mode, sec.Key(old.modeKey).String())
		if sec.HasKey(old.switchKey) && sec.Key(old.switchKey).MustBool() == old.disabledValue {
			return "", true
		}
	}
	if mode == "" && !exists && loggerName != "access" {
		mode = ","
	}
	return mode, mode == "" && exists
}

var loggerNames = []string{log.DEFAULT, "access", "router", "xorm"}

// validateLogSettings reports the problems of all loggers and writers without creating them
func validateLogSettings(rootCfg ConfigProvider) {
	loadLogGlobalFrom(rootCfg)
	modes := container.Set[string]{}
	for _, name := range loggerNames {
		mode, _ := loadLoggerMode(rootCfg, name)
		modes.AddMultiple(strings.Split(util.Iif(mode == ",", Log.Mode, mode), ",")...)
	}
	for mode := range modes {
		if mode = strings.TrimSpace(mode); mode == "" {
			continue
		}
		if writerType := ConfigSectionKeyString(rootCfg.Section("log."+mode), "MODE", mode); !log.HasEventWriter(writerType) {
			LogStartupProblem(1, log.ERROR, "Invalid log writer type %q, maybe it needs something like `MODE = file` in `[log.%s]`", writerType, mode)
		}
	}
	for _, sec := range rootCfg.Section("log").ChildSections() {
		opts := defaultLogWriterOptions()
		sec.MapTo(&opts)
	}
}

func LogPrepareFilenameForWriter(fileName string) string {
	if !filepath.IsAbs(fileName) {
		fileName = filepath.Join(Log.RootPath, fileName)
	} else {
		fileName = filepath.Clean(fileName)
	}
	if err := os.MkdirAll(filepath.Dir(fileName), os.ModePerm); err != nil {
		panic(fmt.Sprintf("unable to create directory for log %q: %v", fileName, err.Error()))
	}
	return fileName
}

type logWriterOptions struct {
	// Defaults to the LEVEL of [log]
	Level log.Level `example:""`

	// Defaults to the STACKTRACE_LEVEL of [log]
	StacktraceLevel log.Level `example:""`
	Prefix          string

	// Only write messages which match this regular expression
	Expression string
	Flags      string
	Stderr     bool
	Colorize   optional.Option[bool]

	// Set the file_name for the logger. If this is a relative path this will be relative to ROOT_PATH
	FileName string `example:""`

	// This enables automated log rotate(switch of following options)
	LogRotate bool

	// Max size shift of a single file, 28 means 1 << 28, 256MB
	MaxSizeShift int

	// Segment log daily
	DailyRotate bool

	// delete the log file after n days
	MaxDays int

	// compress logs with gzip
	Compress bool

	// compression level see godoc for compress/gzip
	CompressionLevel int

	// Reconnect host for every single message
	ReconnectOnMsg bool

	// Try to reconnect when connection is lost
	Reconnect bool

	// Either "tcp", "unix" or "udp"
	Protocol string `enum:"tcp,unix,udp"`

	// Host address
	Addr string
}

func defaultLogWriterOptions() logWriterOptions {
	return logWriterOptions{
		Level:            Log.Level,
		StacktraceLevel:  Log.StacktraceLogLevel,
		Flags:            "stdflags",
		FileName:         "gitea.log",
		LogRotate:        true,
		MaxSizeShift:     28,
		DailyRotate:      true,
		MaxDays:          7,
		Compress:         true,
		CompressionLevel: -1,
		Protocol:         "tcp",
		Addr:             ":7020",
	}
}

func loadLogModeByName(rootCfg ConfigProvider, loggerName, modeName string) (writerName, writerType string, writerMode log.WriterMode, err error) {
	sec := rootCfg.Section("log." + modeName)

	writerMode = log.WriterMode{BufferLen: Log.BufferLen}
	writerType = ConfigSectionKeyString(sec, "MODE")
	if writerType == "" {
		writerType = modeName
	}

	writerName = modeName
	opts := defaultLogWriterOptions()
	if loggerName == "access" {
		// "access" logger is special, by default it doesn't have output flags, so it also needs a new writer name to avoid conflicting with other writers.
		// so "access" logger's writer name is usually "file.access" or "console.access"
		writerName += ".access"
		opts.Flags = "none"
		opts.FileName = "access.log"
	}

	sec.MapTo(&opts)
	writerMode.Level = opts.Level
	writerMode.StacktraceLevel = opts.StacktraceLevel
	writerMode.Prefix = opts.Prefix
	writerMode.Expression = opts.Expression
	writerMode.Flags = log.FlagsFromString(opts.Flags)

	switch writerType {
	case "console":
		writerMode.Colorize = opts.Colorize.ValueOrDefault(util.Iif(opts.Stderr, log.CanColorStderr, log.CanColorStdout))
		writerMode.WriterOption = log.WriterConsoleOption{Stderr: opts.Stderr}
	case "file":
		fileName := LogPrepareFilenameForWriter(opts.FileName)
		writerOption := log.WriterFileOption{}
		writerOption.FileName = fileName + filenameSuffix // FIXME: the suffix doesn't seem right, see its related comments
		writerOption.LogRotate = opts.LogRotate
		writerOption.MaxSize = 1 << uint(opts.MaxSizeShift)
		writerOption.DailyRotate = opts.DailyRotate
		writerOption.MaxDays = opts.MaxDays
		writerOption.Compress = opts.Compress
		writerOption.CompressionLevel = opts.CompressionLevel
		writerMode.WriterOption = writerOption
	case "conn":
		writerMode.WriterOption = log.WriterConnOption{
			ReconnectOnMsg: opts.ReconnectOnMsg,
			Reconnect:      opts.Reconnect,
			Protocol:       opts.Protocol,
			Addr:           opts.Addr,
		}
	default:
		if !log.HasEventWriter(writerType) {
			return "", "", writerMode, fmt.Errorf("invalid log writer type (mode): %s, maybe it needs something like 'MODE=file' in [log.%s] section", writerType, modeName)
		}
	}

	return writerName, writerType, writerMode, nil
}

var filenameSuffix = ""

// RestartLogsWithPIDSuffix restarts the logs with a PID suffix on files
// FIXME: it seems not right, it breaks log rotating or log collectors
func RestartLogsWithPIDSuffix() {
	filenameSuffix = fmt.Sprintf(".%d", os.Getpid())
	initAllLoggers() // when forking, before restarting, rename logger file and re-init all loggers
}

func InitLoggersForTest() {
	initAllLoggers()
}

var initLoggerDisabled bool

// initAllLoggers creates all the log services
func initAllLoggers() {
	if initLoggerDisabled {
		return
	}
	initManagedLoggers(log.GetManager(), CfgProvider)

	golog.SetFlags(0)
	golog.SetPrefix("")
	golog.SetOutput(log.LoggerToWriter(log.GetLogger(log.DEFAULT).Info))
}

func DisableLoggerInit() {
	initLoggerDisabled = true
}

func initManagedLoggers(manager *log.LoggerManager, cfg ConfigProvider) {
	loadLogGlobalFrom(cfg)
	for _, name := range loggerNames {
		initLoggerByName(manager, cfg, name)
	}
}

func initLoggerByName(manager *log.LoggerManager, rootCfg ConfigProvider, loggerName string) {
	modeVal, disabled := loadLoggerMode(rootCfg, loggerName)
	if disabled {
		return
	}
	if modeVal == "," {
		modeVal = Log.Mode
	}

	var eventWriters []log.EventWriter
	modes := strings.SplitSeq(modeVal, ",")
	for modeName := range modes {
		modeName = strings.TrimSpace(modeName)
		if modeName == "" {
			continue
		}
		writerName, writerType, writerMode, err := loadLogModeByName(rootCfg, loggerName, modeName)
		if err != nil {
			log.FallbackErrorf("Failed to load writer mode %q for logger %s: %v", modeName, loggerName, err)
			continue
		}
		eventWriter := manager.GetSharedWriter(writerName)
		if eventWriter == nil {
			eventWriter, err = manager.NewSharedWriter(writerName, writerType, writerMode)
			if err != nil {
				log.FallbackErrorf("Failed to create event writer for logger %s: %v", loggerName, err)
				continue
			}
		}
		eventWriters = append(eventWriters, eventWriter)
	}

	manager.GetLogger(loggerName).ReplaceAllWriters(eventWriters...)
}

func InitSQLLoggersForCli(level log.Level) {
	log.SetupStderrLogger("xorm", "console-stderr", level)
}

func IsAccessLogEnabled() bool {
	return log.IsLoggerEnabled("access")
}

func IsRouteLogEnabled() bool {
	return log.IsLoggerEnabled("router")
}
