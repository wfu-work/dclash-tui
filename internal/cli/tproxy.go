package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"dclash-tui/internal/sysproxy/tproxy"
	"dclash-tui/pkg/ipc"
	"github.com/spf13/cobra"
)

func newTProxyCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tproxy",
		Short: "管理整机透明代理（本机 OUTPUT + CentOS 7 防锁死看门狗）",
	}

	var engine string
	var noConfirm bool
	onCmd := &cobra.Command{
		Use:   "on",
		Short: "开启整机透明代理（默认 30 秒倒计时确认，超时自动回滚防锁死）",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			callerIP := tproxy.ParseCallerSSHIP(os.Getenv("SSH_CONNECTION"), os.Getenv("SSH_CLIENT"))
			resp, err := rs.client().TProxyEnable(ctx, ipc.TProxyEnableRequest{
				Engine:      engine,
				CallerSSHIP: callerIP,
				SkipConfirm: noConfirm,
			})
			if err != nil {
				return wrapAPIError(err)
			}
			out := cmd.OutOrStdout()
			for _, w := range resp.Warnings {
				fmt.Fprintf(out, "[WARN] %s\n", w)
			}
			if noConfirm || resp.Status.State == "active" {
				fmt.Fprintf(out, "整机透明代理已启用 (engine=%s)\n", resp.Status.Engine)
				return nil
			}

			fmt.Fprintf(out, "透明代理规则已下发（engine=%s，剩余 %d 秒内未确认将自动回滚）\n", resp.Status.Engine, resp.Status.RemainingSec)
			fmt.Fprint(out, "请确认当前 SSH 与网络正常，输入 y 确认锁定，输入 n 立即回滚 [y/N]: ")

			reader := bufio.NewReader(cmd.InOrStdin())
			line, _ := reader.ReadString('\n')
			ans := strings.ToLower(strings.TrimSpace(line))
			if ans == "y" || ans == "yes" {
				if _, err := rs.client().TProxyConfirm(ctx, resp.Status.TxnID); err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintln(out, "已确认锁定整机透明代理 (ACTIVE)")
				return nil
			}
			if _, err := rs.client().TProxyDisable(ctx); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintln(out, "已取消并立即回滚透明代理规则")
			return nil
		},
	}
	onCmd.Flags().StringVar(&engine, "engine", "", "透明代理引擎 (redirect|tproxy|tun)")
	onCmd.Flags().BoolVar(&noConfirm, "no-confirm", false, "跳过 30 秒交互确认（仅限已验证自动化脚本）")

	offCmd := &cobra.Command{
		Use:   "off",
		Short: "关闭整机透明代理并清理 DCLASH_* iptables 链",
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := rs.client().TProxyDisable(context.Background()); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "已关闭整机透明代理并清理规则")
			return nil
		},
	}

	confirmCmd := &cobra.Command{
		Use:   "confirm [txn-id]",
		Short: "确认挂起中的透明代理事务",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			txn := ""
			if len(args) == 1 {
				txn = args[0]
			}
			if _, err := rs.client().TProxyConfirm(context.Background(), txn); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "已确认锁定整机透明代理")
			return nil
		},
	}

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "查看透明代理运行状态",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := rs.client().TProxyStatus(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "State: %s | Engine: %s | Persisted: %v | SSHPorts: %v | OutboundSSHBypass: %v\n",
				st.State, st.Engine, st.PersistedEnabled, st.SSHPorts, st.BypassOutboundSSH)
			if st.LastError != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "LastEvent: %s\n", st.LastError)
			}
			return nil
		},
	}

	rulesCmd := &cobra.Command{
		Use:   "rules",
		Short: "查看当前生效的 DCLASH_* iptables 规则快照",
		RunE: func(cmd *cobra.Command, args []string) error {
			rep, err := rs.client().TProxyRules(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			if len(rep.Rules) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "(当前无 DCLASH_* 透明代理规则)")
				return nil
			}
			for _, line := range rep.Rules {
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}
			return nil
		},
	}

	cmd.AddCommand(onCmd, offCmd, confirmCmd, statusCmd, rulesCmd)
	return cmd
}
