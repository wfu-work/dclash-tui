package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"dclash-tui/pkg/ipc"
	"github.com/spf13/cobra"
)

func newSubCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sub",
		Short: "管理 Clash/Mihomo 订阅池（增/删/更新/热切换/回滚）",
	}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "列出所有订阅",
		RunE: func(cmd *cobra.Command, args []string) error {
			subs, activeID, err := rs.client().ListSubs(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			if len(subs) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "(暂无订阅，使用 dclash sub add <url> --use 添加)")
				return nil
			}
			for _, s := range subs {
				mark := " "
				if s.ID == activeID {
					mark = "*"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s %-12s %-20s 节点:%-4d 更新:%s\n",
					mark, s.ID, s.Name, s.NodeCount, s.UpdatedAt.Local().Format("2006-01-02 15:04"))
			}
			return nil
		},
	}

	var addName string
	var addUse bool
	addCmd := &cobra.Command{
		Use:   "add <url>",
		Short: "通过 URL 添加 Clash/Mihomo YAML 订阅",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			meta, err := rs.client().AddSub(context.Background(), ipc.SubAddRequest{
				Name:     addName,
				URL:      args[0],
				Activate: addUse,
			})
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "已添加订阅 %s (id=%s, 节点=%d)\n", meta.Name, meta.ID, meta.NodeCount)
			return nil
		},
	}
	addCmd.Flags().StringVar(&addName, "name", "", "订阅名称")
	addCmd.Flags().BoolVar(&addUse, "use", true, "添加后立即校验并激活")

	var impName string
	var impUse bool
	importCmd := &cobra.Command{
		Use:   "import <file|->",
		Short: "从本地 YAML 文件或 stdin 导入订阅",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var raw []byte
			var err error
			if args[0] == "-" {
				raw, err = io.ReadAll(cmd.InOrStdin())
			} else {
				raw, err = os.ReadFile(args[0])
			}
			if err != nil {
				return err
			}
			meta, err := rs.client().ImportSub(context.Background(), ipc.SubImportRequest{
				Name:     impName,
				Content:  string(raw),
				Activate: impUse,
			})
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "已导入订阅 %s (id=%s, 节点=%d)\n", meta.Name, meta.ID, meta.NodeCount)
			return nil
		},
	}
	importCmd.Flags().StringVar(&impName, "name", "", "订阅名称")
	importCmd.Flags().BoolVar(&impUse, "use", true, "导入后立即激活")

	updateCmd := &cobra.Command{
		Use:   "update [id]",
		Short: "更新指定订阅（默认更新当前激活订阅）",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			id := ""
			if len(args) == 1 {
				id = args[0]
			} else {
				_, activeID, err := rs.client().ListSubs(ctx)
				if err != nil {
					return wrapAPIError(err)
				}
				if activeID == "" {
					return fmt.Errorf("当前没有激活的订阅，请显式指定订阅 ID")
				}
				id = activeID
			}
			meta, err := rs.client().UpdateSub(ctx, id)
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "订阅 %s 更新成功 (节点=%d)\n", meta.Name, meta.NodeCount)
			return nil
		},
	}

	useCmd := &cobra.Command{
		Use:   "use <id>",
		Short: "校验并热切换激活订阅",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rs.client().UseSub(context.Background(), args[0]); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "已切换激活订阅: %s\n", args[0])
			return nil
		},
	}

	rollbackCmd := &cobra.Command{
		Use:   "rollback",
		Short: "回滚至上次可用运行配置 (Last-Known-Good)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rs.client().RollbackSub(context.Background()); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "已回滚至上次可用配置并重载内核")
			return nil
		},
	}

	rmCmd := &cobra.Command{
		Use:   "rm <id>",
		Short: "删除未激活的订阅",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rs.client().DeleteSub(context.Background(), args[0]); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "已删除订阅: %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(listCmd, addCmd, importCmd, updateCmd, useCmd, rollbackCmd, rmCmd)
	return cmd
}
