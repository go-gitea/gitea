// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"gitea.dev/models/db"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"

	"github.com/urfave/cli/v3"
)

// argsSet checks that all the required arguments are set.
// args is a list of arguments that must be set in the command context.
func argsSet(c *cli.Command, args ...string) error {
	for _, a := range args {
		if !c.IsSet(a) {
			return errors.New(a + " is not set")
		}

		if c.Value(a) == nil {
			return errors.New(a + " is required")
		}
	}
	return nil
}

// confirm waits for user input which confirms an action
func confirm(stdin io.Reader, stdout io.Writer, msg string, args ...any) bool {
	var response string
	_, _ = fmt.Fprintf(stdout, msg, args...)
	_, _ = fmt.Fscanln(stdin, &response)
	switch strings.ToLower(response) {
	case "y", "yes":
		return true
	}
	return false
}

func initDB(ctx context.Context) error {
	setting.MustInstalled()
	setting.LoadDBSetting()
	setting.InitSQLLoggersForCli(log.INFO)

	if setting.Database.Type == "" {
		log.Fatal(`Database settings are missing from the configuration file: %q.
Ensure you are running in the correct environment or set the correct configuration file with -c.
If this is the intended configuration file complete the [database] section.`, setting.CustomConf)
	}
	if err := db.InitEngine(ctx); err != nil {
		return fmt.Errorf("unable to initialize the database using the configuration in %q. Error: %w", setting.CustomConf, err)
	}
	return nil
}

func installSignals() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// install notify
		signalChannel := make(chan os.Signal, 1)

		signal.Notify(
			signalChannel,
			syscall.SIGINT,
			syscall.SIGTERM,
		)
		select {
		case <-signalChannel:
		case <-ctx.Done():
		}
		cancel()
		signal.Reset()
	}()

	return ctx, cancel
}

func setupConsoleLogger(level log.Level, colorize bool, out io.Writer) {
	if out != os.Stdout && out != os.Stderr {
		panic("setupConsoleLogger can only be used with os.Stdout or os.Stderr")
	}

	writeMode := log.WriterMode{
		Level:        level,
		Colorize:     colorize,
		WriterOption: log.WriterConsoleOption{Stderr: out == os.Stderr},
	}
	writer := log.NewEventWriterConsole("console-default", writeMode)
	log.GetManager().GetLogger(log.DEFAULT).ReplaceAllWriters(writer)
}

func globalBool(c *cli.Command, name string) bool {
	for _, ctx := range c.Lineage() {
		if ctx.Bool(name) {
			return true
		}
	}
	return false
}

// PrepareConsoleLoggerLevel by default, use INFO level for console logger, but some sub-commands (for git/ssh protocol) shouldn't output any log to stdout.
// Any log appears in git stdout pipe will break the git protocol, eg: client can't push and hangs forever.
func PrepareConsoleLoggerLevel(defaultLevel log.Level) func(context.Context, *cli.Command) (context.Context, error) {
	return func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if setting.InstallLock {
			// During config loading, there might also be logs (for example: deprecation warnings).
			// It must make sure that console logger is set up before config is loaded.
			log.Error("Config is loaded before console logger is setup, it will cause bugs. Please fix it. CustomConf=%s", setting.CustomConf)
			return nil, errors.New("console logger must be setup before config is loaded")
		}
		level := defaultLevel
		if globalBool(c, "quiet") {
			level = log.FATAL
		}
		if globalBool(c, "debug") || globalBool(c, "verbose") {
			level = log.TRACE
		}
		log.SetupStderrLogger(log.DEFAULT, "console-stderr", level)
		return ctx, nil
	}
}

func isValidDefaultSubCommand(cmd *cli.Command) (string, bool) {
	// Dirty patch for urfave/cli's strange design.
	// "./gitea bad-cmd" should not start the web server.
	args := cmd.Args().Slice()
	if len(args) != 0 {
		return args[0], false
	}
	return "", true
}

func cprintf(c *cli.Command, format string, args ...any) {
	_, _ = fmt.Fprintf(c.Writer, format, args...)
}

func cprintln(c *cli.Command, args ...any) {
	_, _ = fmt.Fprintln(c.Writer, args...)
}

func cliReadSecret(c *cli.Command, argFile, argInline string) (ret string, has bool, err error) {
	if argInline != "" {
		if c.IsSet(argFile) && c.IsSet(argInline) {
			return "", false, fmt.Errorf("only one of --%s or --%s can be set", argFile, argInline)
		}
		if c.IsSet(argInline) {
			return c.String(argInline), true, nil
		}
	}
	if c.IsSet(argFile) {
		fn := c.String(argFile)
		if fn == "-" {
			var line []byte
			var b [1]byte
			for { // can't use bufio (the Stdin Reader should keep its own data); can't use fmt.Fscanln (it removes surrounding spaces)
				if n, err := c.Reader.Read(b[:]); n > 0 && b[0] != '\n' {
					line = append(line, b[0])
				} else if errors.Is(err, io.EOF) || b[0] == '\n' {
					break
				} else if err != nil {
					return "", false, err
				}
			}
			if len(line) == 0 && b[0] != '\n' {
				return "", false, errors.New("no input on stdin")
			}
			return strings.TrimRight(string(line), "\r"), true, nil
		}
		data, err := os.ReadFile(fn)
		firstLine, _, _ := strings.Cut(string(data), "\n")
		ret = strings.TrimRight(firstLine, "\r")
		return ret, true, err
	}
	return "", false, nil
}
