// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	golog "log"
	"os"
	"os/signal"
	"slices"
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
func confirm(c *cli.Command, prompt string, args ...any) bool {
	var response string
	_, _ = fmt.Fprintf(c.ErrWriter, prompt, args...)
	_, _ = fmt.Fscanln(c.Reader, &response)
	switch strings.ToLower(response) {
	case "y", "yes":
		return true
	}
	return false
}

func initDB(ctx context.Context) error {
	setting.MustInstalled()
	setting.LoadDBSetting()
	setting.InitSQLLoggersForCli(log.GetLevel())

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

func globalBool(c *cli.Command, name string) bool {
	for _, ctx := range c.Lineage() {
		if ctx.Bool(name) {
			return true
		}
	}
	return false
}

var consoleLogLevels = []string{"trace", "debug", "info", "warn", "error", "fatal"}

func validateConsoleLogLevel(level string) error {
	if !slices.Contains(consoleLogLevels, level) {
		return fmt.Errorf("unknown log level %q, supported levels: %s", level, strings.Join(consoleLogLevels, ", "))
	}
	return nil
}

// consoleLogLevel returns the level for the logger according to the command line flags.
// "quiet" never shows more than the default of a command, "verbose" and "debug" never less.
func consoleLogLevel(c *cli.Command, defaultLevel log.Level) log.Level {
	if level := c.String("log-level"); level != "" {
		return log.LevelFromString(level)
	}
	verbose, debug := globalBool(c, "verbose"), globalBool(c, "debug")
	switch {
	case globalBool(c, "quiet"):
		return max(defaultLevel, log.WARN)
	case debug && verbose:
		return min(defaultLevel, log.TRACE)
	case debug:
		return min(defaultLevel, log.DEBUG)
	case verbose:
		return min(defaultLevel, log.INFO)
	default:
		return defaultLevel
	}
}

// PrepareConsoleLoggerLevel sets up the logger for a command before the config is loaded, with the default level of the command.
// Most commands use WARN and print their own messages directly. Some need INFO, because shared packages log their progress.
// The commands for git and ssh use FATAL: git shows stderr to the user, and any log on stdout breaks the protocol, e.g. the client can't push and hangs forever.
func PrepareConsoleLoggerLevel(defaultLevel log.Level) func(context.Context, *cli.Command) (context.Context, error) {
	return func(ctx context.Context, c *cli.Command) (context.Context, error) {
		if setting.InstallLock {
			// During config loading, there might also be logs (for example: deprecation warnings).
			// It must make sure that console logger is set up before config is loaded.
			log.Error("Config is loaded before console logger is setup, it will cause bugs. Please fix it. CustomConf=%s", setting.CustomConf)
			return nil, errors.New("console logger must be setup before config is loaded")
		}
		log.SetupStderrLogger(log.DEFAULT, "console-stderr", consoleLogLevel(c, defaultLevel))

		// packages that use Go's standard logger should follow the same rules
		golog.SetFlags(0)
		golog.SetPrefix("")
		golog.SetOutput(log.LoggerToWriter(log.GetLogger(log.DEFAULT).Info))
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

// The output of a command goes to:
//   - cprintf, cprintln (stdout): its result, e.g. a list, a token or a report. Nothing else, so that scripts can parse it.
//   - confirm (stderr): prompts
//   - printMessage (stderr): messages for the user, e.g. that something has been created
//   - log.Warn, log.Error (stderr): problems that don't end the command
//   - the returned error (stderr): the problem that ends the command
//
// Shared packages use the logger, which also prints to stderr unless the web server has set up the loggers from config.
// "serv", "hook" and "keys" are different, git and ssh define their output.

func cprintf(c *cli.Command, format string, args ...any) {
	_, _ = fmt.Fprintf(c.Writer, format, args...)
}

func cprintln(c *cli.Command, args ...any) {
	_, _ = fmt.Fprintln(c.Writer, args...)
}

// printMessage prints a message for the user and adds a line break, unless the user only wants to see problems
func printMessage(c *cli.Command, format string, args ...any) {
	if consoleLogLevel(c, log.INFO) > log.INFO {
		return
	}
	_, _ = fmt.Fprintf(c.ErrWriter, format+"\n", args...)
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
