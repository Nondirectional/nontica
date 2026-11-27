package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"nontica/internal/agent"
	"nontica/internal/daemon"
)

func newDaemonCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Manage the local daemon",
	}

	var configPath string
	var foreground bool

	start := &cobra.Command{
		Use:   "start",
		Short: "Register this machine and start running tasks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := daemon.Load(configPath)
			if err != nil {
				return err
			}
			logger, closeLog, err := newDaemonLogger()
			if err != nil {
				return err
			}
			defer closeLog()

			if !foreground {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "提示：daemon 只能前台运行 (press Ctrl-C to stop)；要后台常驻请执行 nontica daemon autostart enable")
			}

			runner := daemon.New(cfg, logger, agent.NewPiBackend())
			return runner.Run(cmd.Context())
		},
	}
	start.Flags().StringVar(&configPath, "config", "", "config file (default ~/.nontica/config.yaml)")
	start.Flags().BoolVar(&foreground, "foreground", false, "run in the foreground")

	cmd.AddCommand(start, newDaemonAutostartCmd())
	return cmd
}

// newDaemonLogger appends to ~/.nontica/daemon.log and mirrors to stderr.
func newDaemonLogger() (*slog.Logger, func(), error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, fmt.Errorf("resolve home directory: %w", err)
	}
	dir := filepath.Join(home, ".nontica")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, fmt.Errorf("create ~/.nontica: %w", err)
	}
	file, err := os.OpenFile(filepath.Join(dir, "daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("open daemon log: %w", err)
	}
	handler := slog.NewTextHandler(io.MultiWriter(os.Stderr, file), &slog.HandlerOptions{Level: slog.LevelInfo})
	return slog.New(handler), func() { _ = file.Close() }, nil
}
