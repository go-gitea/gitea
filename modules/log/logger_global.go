// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package log

import (
	"fmt"
	"os"
)

// FallbackErrorf is the last chance to show an error if the logger has internal errors
func FallbackErrorf(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, format+"\n", args...)
}

func GetLevel() Level {
	return GetLogger(DEFAULT).GetLevel()
}

func Log(skip int, level Level, format string, v ...any) {
	// codeql[disable-next-line=go/clear-text-logging]
	GetLogger(DEFAULT).Log(skip+1, &Event{Level: level}, format, v...)
}

func Trace(format string, v ...any) {
	Log(1, TRACE, format, v...)
}

func IsTrace() bool {
	return GetLevel() <= TRACE
}

func Debug(format string, v ...any) {
	Log(1, DEBUG, format, v...)
}

func Info(format string, v ...any) {
	Log(1, INFO, format, v...)
}

func Warn(format string, v ...any) {
	Log(1, WARN, format, v...)
}

func Error(format string, v ...any) {
	Log(1, ERROR, format, v...)
}

func ErrorWithSkip(skip int, format string, v ...any) {
	Log(skip+1, ERROR, format, v...)
}

var OsExiter = os.Exit

// Fatal records fatal log and exit process
func Fatal(format string, v ...any) {
	Log(1, FATAL, format, v...)
	GetManager().Close()
	OsExiter(1)
}

func GetLogger(name string) Logger {
	return GetManager().GetLogger(name)
}

func IsLoggerEnabled(name string) bool {
	return GetManager().GetLogger(name).IsEnabled()
}

// SetupStderrLogger makes a logger print plain messages directly to stderr.
// All commands start with it, only the web server replaces it by the loggers from config.
func SetupStderrLogger(loggerName, writerName string, level Level) {
	setupDirectLogger(loggerName, writerName, WriterMode{
		Level:    level,
		Colorize: CanColorStderr,

		// Not Stdout, because it is for the result of a command (e.g. "gitea dump --file -").
		// The web server's loggers from config use Stdout by default,
		// many existing users depend on such behavior to collect web logs (e.g. fail2ban).
		WriterOption: WriterConsoleOption{Stderr: true},
	})
}

// SetupStdoutLogger is like SetupStderrLogger, but for a user who explicitly asks for the log on stdout
func SetupStdoutLogger(loggerName, writerName string, level Level, colorize bool) {
	setupDirectLogger(loggerName, writerName, WriterMode{Level: level, Colorize: colorize, WriterOption: WriterConsoleOption{}})
}

func setupDirectLogger(loggerName, writerName string, mode WriterMode) {
	writer := NewEventWriterConsole(writerName, mode)
	writer.Base().direct = true
	writer.Base().FormatMessage = eventFormatCliMessage
	GetManager().GetLogger(loggerName).ReplaceAllWriters(writer)
}
