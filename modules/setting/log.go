// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"fmt"
	golog "log"
	"os"
	"path/filepath"
	"strings"

	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"
)

type LogGlobalConfig struct {
	RootPath string

	Mode               string
	Level              log.Level
	StacktraceLogLevel log.Level `ini:"STACKTRACE_LEVEL"`
	BufferLen          int

	EnableSSHLog bool

	AccessLogTemplate string
	RequestIDHeaders  []string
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

// loadLoggerMode returns the names of the writers, "," means the writers of [log].MODE.
// The access logger has no writers by default, that's different from a disabled logger, which keeps its writers.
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
	for _, name := range loggerNames {
		loadLoggerMode(rootCfg, name)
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
	Level           log.Level
	StacktraceLevel log.Level
	Prefix          string
	Expression      string
	Flags           string

	// console
	Stderr   bool
	Colorize optional.Option[bool]

	// file
	FileName         string
	LogRotate        bool
	MaxSizeShift     int
	DailyRotate      bool
	MaxDays          int
	Compress         bool
	CompressionLevel int

	// conn
	ReconnectOnMsg bool
	Reconnect      bool
	Protocol       string `enum:"tcp,unix,udp"`
	Addr           string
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

	writerMode = log.WriterMode{}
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
		if writerMode.BufferLen == 0 {
			writerMode.BufferLen = Log.BufferLen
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
