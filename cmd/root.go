// SPDX-License-Identifier: Apache-2.0
package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/charmbracelet/log"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	adminCmd "github.com/Work-Fort/Hive/cmd/admin"
	cliCmd "github.com/Work-Fort/Hive/cmd/cli"
	daemonCmd "github.com/Work-Fort/Hive/cmd/daemon"
	exportCmd "github.com/Work-Fort/Hive/cmd/export"
	importCmd "github.com/Work-Fort/Hive/cmd/importcmd"
	mcpBridgeCmd "github.com/Work-Fort/Hive/cmd/mcpbridge"
	policyCmd "github.com/Work-Fort/Hive/cmd/policy"
	schemaCmd "github.com/Work-Fort/Hive/cmd/schema"
	skillsCmd "github.com/Work-Fort/Hive/cmd/skills"
	"github.com/Work-Fort/Hive/internal/config"
)

// Version is set at build time via ldflags.
var Version string

var rootCmd = &cobra.Command{
	Use:   "hive",
	Short: "Hive agent provisioning daemon",
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if cmd.Name() != "daemon" {
			_ = config.LoadConfig()
			ll := viper.GetString("log-level")
			if !cmd.Flags().Changed("log-level") || ll == "disabled" {
				log.SetOutput(io.Discard)
				return nil
			}
			logger := log.NewWithOptions(os.Stderr, log.Options{
				ReportTimestamp: true,
				TimeFormat:      "2006-01-02T15:04:05.000Z07:00",
				Level:           parseLogLevel(ll),
				Formatter:       log.JSONFormatter,
			})
			log.SetDefault(logger)
			return nil
		}

		if err := config.LoadConfig(); err != nil {
			return err
		}
		stateless := daemonCmd.Stateless()
		if !stateless {
			if err := config.InitDirs(); err != nil {
				return err
			}
		}

		ll := viper.GetString("log-level")
		if ll == "disabled" {
			log.SetOutput(io.Discard)
			return nil
		}

		// A stateless daemon writes no files, so it logs to stderr.
		f := os.Stderr
		if !stateless {
			logPath := filepath.Join(config.GlobalPaths.StateDir, "debug.log")
			// The log file is intentionally never closed. The daemon runs until
			// a signal is received, at which point the OS reclaims the fd.
			var err error
			if f, err = os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); err != nil {
				return fmt.Errorf("open log file: %w", err)
			}
		}

		logger := log.NewWithOptions(f, log.Options{
			ReportTimestamp: true,
			TimeFormat:      "2006-01-02T15:04:05.000Z07:00",
			Level:           parseLogLevel(ll),
			ReportCaller:    true,
			Formatter:       log.JSONFormatter,
		})
		log.SetDefault(logger)

		return nil
	},
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", err)
		os.Exit(1)
	}
}

func init() {
	config.InitViper()

	rootCmd.PersistentFlags().StringP("log-level", "l", "debug",
		"Log level: disabled, debug, info, warn, error")

	if err := config.BindFlags(rootCmd.PersistentFlags()); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", err)
		os.Exit(1)
	}

	if Version != "" {
		rootCmd.Version = Version
	} else {
		rootCmd.Version = "dev"
	}
	rootCmd.SilenceUsage = true
	rootCmd.SilenceErrors = true

	rootCmd.AddCommand(adminCmd.NewCmd())
	rootCmd.AddCommand(daemonCmd.NewCmd(rootCmd.Version))
	rootCmd.AddCommand(exportCmd.NewCmd())
	rootCmd.AddCommand(importCmd.NewCmd())
	rootCmd.AddCommand(mcpBridgeCmd.NewCmd())
	rootCmd.AddCommand(policyCmd.NewCmd())
	rootCmd.AddCommand(schemaCmd.NewCmd())
	rootCmd.AddCommand(skillsCmd.NewCmd())
	rootCmd.AddCommand(cliCmd.Commands()...)
}

func parseLogLevel(ll string) log.Level {
	switch ll {
	case "debug":
		return log.DebugLevel
	case "info":
		return log.InfoLevel
	case "warn":
		return log.WarnLevel
	case "error":
		return log.ErrorLevel
	default:
		return log.DebugLevel
	}
}
