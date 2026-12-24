package cli

import (
	"context"
	"fmt"

	"dclash-tui/internal/config"
	"github.com/spf13/cobra"
)

func newStatusCmd(rs *rootState) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "查看内核、订阅、路由模式与三大代理状态",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := rs.client().Status(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			if asJSON {
				return writeJSONOut(cmd.OutOrStdout(), st)
			}
			out := cmd.OutOrStdout()
			kernelState := "离线"
			if st.Standby {
				kernelState = "待命 (STANDBY)"
			} else if st.MihomoRunning {
				kernelState = fmt.Sprintf("运行中 (%s)", st.MihomoVersion)
			}
			fmt.Fprintf(out, "dclash %s | 系统: %s (%s) | 权限: %s\n", st.DaemonVersion, st.OSPretty, st.KernelRelease, st.Role)
			fmt.Fprintf(out, "内核状态: %s | 路由模式: [%s] | 混合端口: 127.0.0.1:%d\n", kernelState, st.Mode, st.MixedPort)
			if st.ActiveSub != nil {
				fmt.Fprintf(out, "当前订阅: %s (%d 节点)\n", st.ActiveSub.Name, st.ActiveSub.NodeCount)
			} else {
				fmt.Fprintf(out, "当前订阅: (未激活)\n")
			}
			fmt.Fprintf(out, "命令行代理: %v (yum=%v, git=%v)\n", st.Env.Enabled, st.Env.YumEnabled, st.Env.GitEnabled)
			fmt.Fprintf(out, "Docker 代理: enabled=%v, active_in_daemon=%v, restart_required=%v\n", st.Docker.Enabled, st.Docker.EffectiveInDaemon, st.Docker.RestartRequired)
			fmt.Fprintf(out, "整机透明代理: %s (engine=%s)\n", st.TProxy.State, st.TProxy.Engine)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newModeCmd(rs *rootState) *cobra.Command {
	return &cobra.Command{
		Use:   "mode [rule|global|direct]",
		Short: "查看或切换代理路由模式（规则 / 全局 / 直连）",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			if len(args) == 0 {
				st, err := rs.client().Status(ctx)
				if err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\n", st.Mode)
				return nil
			}
			mode := args[0]
			if err := config.ValidateMode(mode); err != nil {
				return err
			}
			if err := rs.client().SetMode(ctx, mode); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "路由模式已切换为: %s\n", mode)
			return nil
		},
	}
}
