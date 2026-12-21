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
	StacktraceLogLevel log.Level
	BufferLen          int

	EnableSSHLog bool

	AccessLogTemplate string
	RequestIDHeaders  []string
}

var Log LogGlobalConfig

const accessLogTemplateDefault = `{{.Ctx.RemoteHost}} - {{.Identity}} {{.Start.Format "[02/Jan/2006:15:04:05 -0700]" }} "{{.Ctx.Req.Method}} {{.Ctx.Req.URL.RequestURI}} {{.Ctx.Req.Proto}}" {{.ResponseWriter.Status}} {{.ResponseWriter.Size}} "{{.Ctx.Req.Referer}}" "{{.Ctx.Req.UserAgent}}"`

func loadLogGlobalFrom(rootCfg ConfigProvider) {
	opts := struct {
		RootPath          string
		Mode              string
		Level             string
		StacktraceLevel   string
		BufferLen         int
		EnableSSHLog      bool `ini:"ENABLE_SSH_LOG"`
		AccessLogTemplate string
		RequestIDHeaders  []string `ini:"REQUEST_ID_HEADERS"`
	}{
		RootPath:          filepath.Join(AppWorkPath, "log"),
		Mode:              "console",
		Level:             log.INFO.String(),
		StacktraceLevel:   log.NONE.String(),
		BufferLen:         10000,
		AccessLogTemplate: accessLogTemplateDefault,
	}
	mustMapSetting(rootCfg, "log", &opts)

	if !filepath.IsAbs(opts.RootPath) {
		opts.RootPath = filepath.Join(AppWorkPath, opts.RootPath)
	}
	Log = LogGlobalConfig{
		RootPath:           util.FilePathJoinAbs(opts.RootPath),
		Mode:               opts.Mode,
		Level:              log.LevelFromString(opts.Level),
		StacktraceLogLevel: log.LevelFromString(opts.StacktraceLevel),
		BufferLen:          opts.BufferLen,
		EnableSSHLog:       opts.EnableSSHLog,
		AccessLogTemplate:  opts.AccessLogTemplate,
		RequestIDHeaders:   opts.RequestIDHeaders,
	}
}

func prepareLoggerConfig(rootCfg ConfigProvider) {
	sec := rootCfg.Section("log")

	if !sec.HasKey("logger.default.MODE") {
		setKeyDefault(sec, "logger.default.MODE", ",")
	}

	deprecatedSetting(rootCfg, "log", "ACCESS", "log", "logger.access.MODE")
	deprecatedSetting(rootCfg, "log", "ENABLE_ACCESS_LOG", "log", "logger.access.MODE")
	if val := sec.Key("ACCESS").String(); val != "" {
		setKeyDefault(sec, "logger.access.MODE", val)
	}
	if sec.HasKey("ENABLE_ACCESS_LOG") && !sec.Key("ENABLE_ACCESS_LOG").MustBool() {
		sec.Key("logger.access.MODE").SetValue("")
	}

	deprecatedSetting(rootCfg, "log", "ROUTER", "log", "logger.router.MODE")
	deprecatedSetting(rootCfg, "log", "DISABLE_ROUTER_LOG", "log", "logger.router.MODE")
	if val := sec.Key("ROUTER").String(); val != "" {
		setKeyDefault(sec, "logger.router.MODE", val)
	}
	if !sec.HasKey("logger.router.MODE") {
		// Use the default logger.
		setKeyDefault(sec, "logger.router.MODE", ",")
	}
	if sec.HasKey("DISABLE_ROUTER_LOG") && sec.Key("DISABLE_ROUTER_LOG").MustBool() {
		sec.Key("logger.router.MODE").SetValue("")
	}

	deprecatedSetting(rootCfg, "log", "XORM", "log", "logger.xorm.MODE")
	deprecatedSetting(rootCfg, "log", "ENABLE_XORM_LOG", "log", "logger.xorm.MODE")
	if val := sec.Key("XORM").String(); val != "" {
		setKeyDefault(sec, "logger.xorm.MODE", val)
	}
	if !sec.HasKey("logger.xorm.MODE") {
		// Use the default logger.
		setKeyDefault(sec, "logger.xorm.MODE", ",")
	}
	if sec.HasKey("ENABLE_XORM_LOG") && !sec.Key("ENABLE_XORM_LOG").MustBool() {
		sec.Key("logger.xorm.MODE").SetValue("")
	}
}

func LogPrepareFilenameForWriter(fileName, defaultFileName string) string {
	if fileName == "" {
		fileName = defaultFileName
	}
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
	Level           string
	StacktraceLevel string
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
		Level:            Log.Level.String(),
		StacktraceLevel:  Log.StacktraceLogLevel.String(),
		Flags:            "stdflags",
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
	defaultFilaName := "gitea.log"
	if loggerName == "access" {
		// "access" logger is special, by default it doesn't have output flags, so it also needs a new writer name to avoid conflicting with other writers.
		// so "access" logger's writer name is usually "file.access" or "console.access"
		writerName += ".access"
		opts.Flags = "none"
		defaultFilaName = "access.log"
	}

	if err := sec.MapTo(&opts); err != nil {
		return "", "", writerMode, err
	}
	writerMode.Level = log.LevelFromString(opts.Level)
	writerMode.StacktraceLevel = log.LevelFromString(opts.StacktraceLevel)
	writerMode.Prefix = opts.Prefix
	writerMode.Expression = opts.Expression
	writerMode.Flags = log.FlagsFromString(opts.Flags)

	switch writerType {
	case "console":
		writerMode.Colorize = opts.Colorize.ValueOrDefault(util.Iif(opts.Stderr, log.CanColorStderr, log.CanColorStdout))
		writerMode.WriterOption = log.WriterConsoleOption{Stderr: opts.Stderr}
	case "file":
		fileName := LogPrepareFilenameForWriter(opts.FileName, defaultFilaName)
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
	prepareLoggerConfig(cfg)

	initLoggerByName(manager, cfg, log.DEFAULT) // default
	initLoggerByName(manager, cfg, "access")
	initLoggerByName(manager, cfg, "router")
	initLoggerByName(manager, cfg, "xorm")
}

func initLoggerByName(manager *log.LoggerManager, rootCfg ConfigProvider, loggerName string) {
	sec := rootCfg.Section("log")
	keyPrefix := "logger." + loggerName

	disabled := sec.HasKey(keyPrefix+".MODE") && sec.Key(keyPrefix+".MODE").String() == ""
	if disabled {
		return
	}

	modeVal := sec.Key(keyPrefix + ".MODE").String()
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
