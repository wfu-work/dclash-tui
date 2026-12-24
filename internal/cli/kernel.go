package cli

import (
	"context"
	"fmt"

	"dclash-tui/pkg/ipc"
	"github.com/spf13/cobra"
)

func newKernelCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "kernel",
		Short: "管理外部 Mihomo 内核（在线下载 / 离线导入 / 多版本切换 / 回滚）",
	}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "列出已安装的 Mihomo 版本",
		RunE: func(cmd *cobra.Command, args []string) error {
			list, err := rs.client().KernelList(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			if len(list) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "(未安装内核，请执行 sudo dclash kernel import <mihomo.gz> 或 sudo dclash kernel install)")
				return nil
			}
			for _, k := range list {
				mark := " "
				if k.Active {
					mark = "*"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s %-18s %.1f MB  %s\n", mark, k.Version, float64(k.SizeBytes)/(1024*1024), k.Path)
			}
			return nil
		},
	}

	var impVer string
	var impUse bool
	importCmd := &cobra.Command{
		Use:   "import <file|.gz>",
		Short: "离线导入本地 Mihomo 二进制或 .gz 压缩包",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			info, err := rs.client().KernelImport(context.Background(), ipc.KernelImportRequest{
				Path:        args[0],
				VersionHint: impVer,
				Activate:    impUse,
			})
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "已导入内核 %s (active=%v)\n", info.Version, info.Active)
			return nil
		},
	}
	importCmd.Flags().StringVar(&impVer, "version", "", "手工指定版本号标签")
	importCmd.Flags().BoolVar(&impUse, "use", true, "导入后立即切换为当前内核")

	var dlVer, dlMirror string
	var dlUse bool
	installCmd := &cobra.Command{
		Use:   "install",
		Short: "在线下载并安装 Mihomo（支持 --mirror 镜像加速前缀）",
		RunE: func(cmd *cobra.Command, args []string) error {
			info, err := rs.client().KernelDownload(context.Background(), ipc.KernelDownloadRequest{
				Version:   dlVer,
				MirrorURL: dlMirror,
				Activate:  dlUse,
			})
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "已下载安装内核 %s (active=%v)\n", info.Version, info.Active)
			return nil
		},
	}
	installCmd.Flags().StringVar(&dlVer, "version", "latest", "目标版本号（如 v1.19.0）")
	installCmd.Flags().StringVar(&dlMirror, "mirror", "", "GitHub 下载镜像前缀（如 https://gh-proxy.org/）")
	installCmd.Flags().BoolVar(&dlUse, "use", true, "下载后立即激活")

	useCmd := &cobra.Command{
		Use:   "use <version>",
		Short: "切换已安装的 Mihomo 版本",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rs.client().KernelUse(context.Background(), args[0]); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "已切换内核版本为 %s\n", args[0])
			return nil
		},
	}

	rollbackCmd := &cobra.Command{
		Use:   "rollback",
		Short: "回滚至上一激活的 Mihomo 内核版本",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rs.client().KernelRollback(context.Background()); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "已回滚内核版本并重启")
			return nil
		},
	}

	cmd.AddCommand(listCmd, importCmd, installCmd, useCmd, rollbackCmd)
	return cmd
}

func newGeoDataCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "geodata",
		Short: "管理 GeoIP/GeoSite 离线导入与在线更新",
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "查看 GeoIP/GeoSite 状态",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := rs.client().GeoDataStatus(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "GeoIP:   present=%v size=%d path=%s\nGeoSite: present=%v size=%d path=%s\n",
				st.GeoIPPresent, st.GeoIPSize, st.GeoIPPath, st.GeoSitePresent, st.GeoSiteSize, st.GeoSitePath)
			return nil
		},
	})

	var geoipPath, geositePath, bundlePath string
	impCmd := &cobra.Command{
		Use:   "import",
		Short: "离线导入 GeoIP/GeoSite 文件或 .tar.gz 离线包",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := rs.client().GeoDataImport(context.Background(), ipc.GeoDataImportRequest{
				GeoIPPath:   geoipPath,
				GeoSitePath: geositePath,
				BundlePath:  bundlePath,
			})
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "GeoData 导入完成 (GeoIP=%v, GeoSite=%v)\n", st.GeoIPPresent, st.GeoSitePresent)
			return nil
		},
	}
	impCmd.Flags().StringVar(&geoipPath, "geoip", "", "geoip.metadb / Country.mmdb 路径")
	impCmd.Flags().StringVar(&geositePath, "geosite", "", "geosite.dat 路径")
	impCmd.Flags().StringVar(&bundlePath, "bundle", "", "包含 GeoIP/GeoSite 的 .tar.gz 离线包")

	cmd.AddCommand(impCmd, &cobra.Command{
		Use:   "update",
		Short: "在线更新 GeoIP 与 GeoSite 数据库",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := rs.client().GeoDataUpdate(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "GeoData 更新完成 (GeoIP=%dB, GeoSite=%dB)\n", st.GeoIPSize, st.GeoSiteSize)
			return nil
		},
	})
	return cmd
}
