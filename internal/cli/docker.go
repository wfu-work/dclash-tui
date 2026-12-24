package cli

import (
	"context"
	"fmt"
	"strings"

	"dclash-tui/pkg/ipc"
	"github.com/spf13/cobra"
)

func newDockerCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "docker",
		Short: "管理 Docker 拉镜像代理（dockerd systemd drop-in）",
	}

	var restartOn bool
	onCmd := &cobra.Command{
		Use:   "on",
		Short: "开启 Docker pull 代理（默认仅写入并 daemon-reload，加 --restart 才重启 dockerd）",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			resp, err := rs.client().DockerToggle(ctx, ipc.DockerToggleRequest{Enabled: true})
			if err != nil {
				return wrapAPIError(err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "已写入 /etc/systemd/system/docker.service.d/dclash-proxy.conf 并执行 systemctl daemon-reload")
			if restartOn {
				ds, err := rs.client().DockerRestart(ctx)
				if err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintf(out, "已重启 dockerd，代理生效状态: %v\n", ds.EffectiveInDaemon)
				return nil
			}
			if resp.Status.RestartRequired {
				fmt.Fprintf(out, "注意：当前有 %d 个运行中容器（live-restore=%v），重启 dockerd 可能导致短时中断。\n",
					resp.Status.RunningContainers, resp.Status.LiveRestore)
				fmt.Fprintln(out, "确认可重启时请执行: sudo dclash docker restart")
			}
			return nil
		},
	}
	onCmd.Flags().BoolVar(&restartOn, "restart", false, "写入配置后立即重启 dockerd")

	var restartOff bool
	offCmd := &cobra.Command{
		Use:   "off",
		Short: "关闭 Docker pull 代理",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			resp, err := rs.client().DockerToggle(ctx, ipc.DockerToggleRequest{Enabled: false})
			if err != nil {
				return wrapAPIError(err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "已移除 Docker 代理 drop-in 并执行 systemctl daemon-reload")
			if restartOff {
				if _, err := rs.client().DockerRestart(ctx); err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintln(out, "已重启 dockerd")
				return nil
			}
			if resp.Status.RestartRequired {
				fmt.Fprintf(out, "当前有 %d 个运行中容器；如需立即卸载代理环境变量请执行: sudo dclash docker restart\n", resp.Status.RunningContainers)
			}
			return nil
		},
	}
	offCmd.Flags().BoolVar(&restartOff, "restart", false, "移除配置后立即重启 dockerd")

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "查看 Docker 拉镜像代理状态",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := rs.client().DockerStatus(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Installed: %v | Active: %v | ProxyEnabled: %v | EffectiveInDaemon: %v | RestartRequired: %v | Containers: %d | LiveRestore: %v\nNO_PROXY: %s\n",
				st.Installed, st.ServiceActive, st.Enabled, st.EffectiveInDaemon, st.RestartRequired, st.RunningContainers, st.LiveRestore, strings.Join(st.NoProxy, ","))
			return nil
		},
	}

	restartCmd := &cobra.Command{
		Use:   "restart",
		Short: "重启 dockerd 并校验代理环境变量已加载",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := rs.client().DockerRestart(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "dockerd 已重启 (EffectiveInDaemon=%v, RestartRequired=%v)\n", st.EffectiveInDaemon, st.RestartRequired)
			return nil
		},
	}

	noProxyCmd := &cobra.Command{
		Use:   "no-proxy",
		Short: "管理 Docker NO_PROXY 私有仓库白名单（自动联动 Mihomo 与透明代理）",
	}
	noProxyCmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "列出 Docker NO_PROXY 白名单",
			RunE: func(cmd *cobra.Command, args []string) error {
				st, err := rs.client().DockerStatus(context.Background())
				if err != nil {
					return wrapAPIError(err)
				}
				for _, e := range st.NoProxy {
					fmt.Fprintln(cmd.OutOrStdout(), e)
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "add <entry>",
			Short: "添加私有镜像仓库域名或内网网段至 NO_PROXY",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				resp, err := rs.client().DockerMutateNoProxy(context.Background(), ipc.NoProxyMutateRequest{Action: "add", Entry: args[0]})
				if err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "已添加 Docker NO_PROXY 并同步联动: %s (RestartRequired=%v)\n", args[0], resp.Status.RestartRequired)
				for _, w := range resp.Warnings {
					fmt.Fprintf(cmd.OutOrStdout(), "[WARN] %s\n", w)
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "rm <entry>",
			Short: "删除 Docker NO_PROXY 条目",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				resp, err := rs.client().DockerMutateNoProxy(context.Background(), ipc.NoProxyMutateRequest{Action: "rm", Entry: args[0]})
				if err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "已移除 Docker NO_PROXY 并同步联动: %s (RestartRequired=%v)\n", args[0], resp.Status.RestartRequired)
				return nil
			},
		},
	)

	cmd.AddCommand(onCmd, offCmd, statusCmd, restartCmd, noProxyCmd)
	return cmd
}
