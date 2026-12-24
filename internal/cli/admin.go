package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	"dclash-tui/internal/config"
	"dclash-tui/internal/install"
	"dclash-tui/internal/profile"
	"dclash-tui/internal/sysproxy/execx"
	"github.com/spf13/cobra"
)

func newOverrideCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "override",
		Short: "查看、校验或编辑 /etc/dclash/override.yaml 本地覆写配置",
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "显示当前 override.yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			ov, err := rs.client().GetOverride(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprint(cmd.OutOrStdout(), ov.Content)
			return nil
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "validate",
		Short: "校验 override.yaml 语法",
		RunE: func(cmd *cobra.Command, args []string) error {
			ov, err := rs.client().GetOverride(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			if err := profile.CheckOverrideValid([]byte(ov.Content)); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "override.yaml 语法校验通过")
			return nil
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "edit",
		Short: "使用 $EDITOR 编辑 override.yaml 并提交校验热载",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			ov, err := rs.client().GetOverride(ctx)
			if err != nil {
				return wrapAPIError(err)
			}
			tmp, err := os.CreateTemp("", "dclash-override-*.yaml")
			if err != nil {
				return err
			}
			tmpPath := tmp.Name()
			defer os.Remove(tmpPath)
			_, _ = tmp.WriteString(ov.Content)
			_ = tmp.Close()

			editor := os.Getenv("EDITOR")
			if editor == "" {
				editor = "vi"
			}
			ec := exec.Command(editor, tmpPath)
			ec.Stdin = os.Stdin
			ec.Stdout = os.Stdout
			ec.Stderr = os.Stderr
			if err := ec.Run(); err != nil {
				return err
			}
			updated, err := os.ReadFile(tmpPath)
			if err != nil {
				return err
			}
			if err := rs.client().SaveOverride(ctx, string(updated)); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "override.yaml 已保存并热重载")
			return nil
		},
	})
	return cmd
}

func newOperatorCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "operator",
		Short: "管理 dclash-ops 操作员用户组（最小权限日常切节点/测速）",
	}

	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "列出所有 dclash-ops 成员",
			RunE: func(cmd *cobra.Command, args []string) error {
				ops, err := rs.client().ListOperators(context.Background())
				if err != nil {
					return wrapAPIError(err)
				}
				if len(ops) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "(暂无非 root 操作员)")
					return nil
				}
				for _, u := range ops {
					fmt.Fprintln(cmd.OutOrStdout(), u)
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "grant <user>",
			Short: "授予用户 dclash-ops 组权限（需 root）",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if err := rs.client().GrantOperator(context.Background(), args[0]); err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "已将 %s 加入 dclash-ops 组（重新登录终端后生效）\n", args[0])
				return nil
			},
		},
		&cobra.Command{
			Use:   "revoke <user>",
			Short: "撤销用户 dclash-ops 组权限（需 root）",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if err := rs.client().RevokeOperator(context.Background(), args[0]); err != nil {
					return wrapAPIError(err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "已将 %s 移出 dclash-ops 组\n", args[0])
				return nil
			},
		},
	)
	return cmd
}

func newInstallCmd() *cobra.Command {
	var opts install.InstallOptions
	cmd := &cobra.Command{
		Use:   "install",
		Short: "一键初始化 CentOS 7 用户/目录/systemd 服务（默认支持离线与待命安装）",
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr := install.NewManager(config.DefaultPaths(), execx.NewRealRunner())
			if err := mgr.Install(context.Background(), opts); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "dclash 安装完成！运行 `dclash` 启动终端图形界面，或运行 `dclash doctor` 检查环境。")
			return nil
		},
	}
	cmd.Flags().StringVar(&opts.MihomoFile, "mihomo-file", "", "离线 Mihomo 二进制或 .gz 文件路径")
	cmd.Flags().StringVar(&opts.BundlePath, "bundle", "", "离线 GeoIP/GeoSite .tar.gz 包路径")
	cmd.Flags().StringVar(&opts.MirrorURL, "mirror", "", "GitHub 镜像加速前缀（如 https://gh-proxy.org/）")
	cmd.Flags().BoolVar(&opts.Download, "download", false, "安装时在线下载 Mihomo 与 GeoData")
	cmd.Flags().StringVar(&opts.BinaryPath, "binary", "/usr/local/bin/dclash", "dclash 主二进制安装路径")
	return cmd
}

func newUninstallCmd() *cobra.Command {
	var purge bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "清理所有代理规则与集成配置并卸载 dclashd 服务",
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr := install.NewManager(config.DefaultPaths(), execx.NewRealRunner())
			if err := mgr.Uninstall(context.Background(), install.UninstallOptions{Purge: purge}); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "dclash 已干净卸载（透明代理规则、profile.d、yum 标记与 Docker drop-in 均已清理）。")
			return nil
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "同时删除 /etc/dclash 与 /var/lib/dclash 数据目录")
	return cmd
}
