package cli

import (
	"context"
	"fmt"
	"strings"

	"dclash-tui/internal/sysproxy/shell"
	"dclash-tui/pkg/ipc"
	"github.com/spf13/cobra"
)

func newEnvCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "env",
		Short: "管理命令行拉包代理（/etc/profile.d、eval、yum、git 与 no_proxy）",
	}

	var withYum, withGit bool
	onCmd := &cobra.Command{
		Use:   "on",
		Short: "开启全局命令行代理（可选联动 --yum / --git）",
		RunE: func(cmd *cobra.Command, args []string) error {
			en := true
			req := ipc.EnvUpdateRequest{Enabled: &en}
			if cmd.Flags().Changed("yum") {
				req.YumEnabled = &withYum
			}
			if cmd.Flags().Changed("git") {
				req.GitEnabled = &withGit
			}
			st, err := rs.client().EnvUpdate(context.Background(), req)
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "已开启全局命令行代理 (127.0.0.1:%d, yum=%v, git=%v)\n", st.MixedPort, st.YumEnabled, st.GitEnabled)
			for _, w := range st.Warnings {
				fmt.Fprintf(cmd.OutOrStdout(), "[WARN] %s\n", w)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "当前终端立即生效请执行: eval \"$(dclash env shell-on)\"")
			return nil
		},
	}
	onCmd.Flags().BoolVar(&withYum, "yum", false, "同时开启 /etc/yum.conf 代理")
	onCmd.Flags().BoolVar(&withGit, "git", false, "同时开启 git --system 代理")

	offCmd := &cobra.Command{
		Use:   "off",
		Short: "关闭全局命令行代理",
		RunE: func(cmd *cobra.Command, args []string) error {
			dis := false
			req := ipc.EnvUpdateRequest{Enabled: &dis, YumEnabled: &dis, GitEnabled: &dis}
			if _, err := rs.client().EnvUpdate(context.Background(), req); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "已关闭全局命令行代理")
			fmt.Fprintln(cmd.OutOrStdout(), "清理当前终端变量请执行: eval \"$(dclash env shell-off)\"")
			return nil
		},
	}

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "查看命令行代理状态",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := rs.client().EnvStatus(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Profile: %v | yum: %v (conflict=%v) | git: %v\nno_proxy: %s\n",
				st.ProfileActive, st.YumActive, st.YumExternalConflict, st.GitEnabled, strings.Join(st.NoProxy, ","))
			return nil
		},
	}

	shellOnCmd := &cobra.Command{
		Use:   "shell-on",
		Short: "输出当前 Shell 可 eval 的 POSIX export 语句",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := rs.client().EnvStatus(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			mgr := shell.NewManager(nil, shell.Options{})
			exports, err := mgr.RenderShellOn(st.MixedPort, st.NoProxy)
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), exports)
			return err
		},
	}

	shellOffCmd := &cobra.Command{
		Use:   "shell-off",
		Short: "输出当前 Shell 可 eval 的 unset 语句",
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr := shell.NewManager(nil, shell.Options{})
			_, err := fmt.Fprint(cmd.OutOrStdout(), mgr.RenderShellOff())
			return err
		},
	}

	noProxyCmd := &cobra.Command{
		Use:   "no-proxy",
		Short: "管理命令行 no_proxy 白名单（自动联动 Mihomo 与透明代理）",
	}
	noProxyCmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "列出当前 no_proxy 条目",
			RunE: func(cmd *cobra.Command, args []string) error {
				st, err := rs.client().EnvStatus(context.Background())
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
			Short: "添加 no_proxy 白名单（支持域名/后缀/IP/CIDR）",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				st, err := rs.client().EnvMutateNoProxy(context.Background(), ipc.NoProxyMutateRequest{Action: "add", Entry: args[0]})
				if err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "已添加 no_proxy 并同步联动: %s\n", args[0])
				for _, w := range st.Warnings {
					fmt.Fprintf(cmd.OutOrStdout(), "[WARN] %s\n", w)
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "rm <entry>",
			Short: "删除 no_proxy 白名单条目",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if _, err := rs.client().EnvMutateNoProxy(context.Background(), ipc.NoProxyMutateRequest{Action: "rm", Entry: args[0]}); err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "已移除 no_proxy 并同步联动: %s\n", args[0])
				return nil
			},
		},
	)

	cmd.AddCommand(onCmd, offCmd, statusCmd, shellOnCmd, shellOffCmd, noProxyCmd)
	return cmd
}
