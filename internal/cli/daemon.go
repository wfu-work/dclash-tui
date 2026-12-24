package cli

import (
	"context"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/daemon"
	"dclash-tui/internal/install"
	"dclash-tui/internal/sysproxy/execx"
	"github.com/spf13/cobra"
)

func newDaemonCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "守护进程管理入口（供 systemd 调用）",
	}

	runCmd := &cobra.Command{
		Use:   "run",
		Short: "启动 dclashd 守护进程",
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := config.DefaultPaths()
			if rs.socketPath != "" {
				paths.SocketPath = rs.socketPath
			}
			runner := execx.NewRealRunner()
			srv, err := daemon.NewServer(daemon.Deps{
				Paths:       paths,
				Runner:      runner,
				OperatorMgr: install.NewManager(paths, runner),
			})
			if err != nil {
				return err
			}

			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			if err := srv.Start(ctx); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "dclash daemon started on %s\n", paths.SocketPath)
			<-ctx.Done()

			shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return srv.Shutdown(shutCtx)
		},
	}

	cleanupCmd := &cobra.Command{
		Use:   "cleanup-net",
		Short: "清理所有 DCLASH_* iptables 透明代理规则（systemd ExecStopPost 兜底）",
		RunE: func(cmd *cobra.Command, args []string) error {
			return daemon.CleanupNet(context.Background(), execx.NewRealRunner())
		},
	}

	cmd.AddCommand(runCmd, cleanupCmd)
	return cmd
}
