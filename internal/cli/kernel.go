package cli

import (
	"context"
	"fmt"
	"os"
	"runtime"

	"dclash-tui/internal/config"
	"dclash-tui/internal/mihomo"
	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/pkg/ipc"
	"github.com/spf13/cobra"
)

func newKernelCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "kernel",
		Short: "管理外部 Mihomo 内核（一键安装 / 检查更新 / 升级 / 离线导入 / 多版本切换 / 回滚 / 清理）",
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
				fmt.Fprintln(cmd.OutOrStdout(), "(未安装内核，请执行 sudo dclash kernel install 一键安装，或 sudo dclash kernel import <mihomo.gz> 离线导入)")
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

	var chkMirror string
	checkCmd := &cobra.Command{
		Use:   "check",
		Short: "检查当前内核与上游 MetaCubeX/mihomo 最新版本",
		RunE: func(cmd *cobra.Command, args []string) error {
			chk, err := rs.client().KernelCheck(context.Background(), chkMirror)
			if err != nil {
				return wrapAPIError(err)
			}
			out := cmd.OutOrStdout()
			cur := chk.CurrentVersion
			if cur == "" {
				cur = "(未安装)"
			}
			fmt.Fprintf(out, "当前内核: %s\n最新版本: %s\n", cur, chk.LatestVersion)
			if chk.UpdateAvailable {
				fmt.Fprintln(out, "状态: 发现新版本！执行 `sudo dclash kernel upgrade` 一键升级")
			} else {
				fmt.Fprintln(out, "状态: 已是最新版本")
			}
			if chk.ReleaseURL != "" {
				fmt.Fprintf(out, "发布页: %s\n", chk.ReleaseURL)
			}
			return nil
		},
	}
	checkCmd.Flags().StringVar(&chkMirror, "mirror", "", "GitHub 加速镜像前缀（如 https://gh-proxy.org/）")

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
	var dlUse, dlGeo, dlLocal bool
	installCmd := &cobra.Command{
		Use:   "install",
		Short: "一键下载安装 Mihomo 内核（默认同步补齐 GeoIP/GeoSite，支持直连/本地代理/镜像自动回退）",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			out := cmd.OutOrStdout()

			// Support standalone local install when --local is passed or dclashd socket does not exist yet!
			if dlLocal || !socketExists(rs.socketPath) {
				paths := config.DefaultPaths()
				km := mihomo.NewKernelManager(paths.KernelsDir, execx.NewRealRunner())
				fmt.Fprintf(out, "正在下载安装 Mihomo (%s, arch=%s)...\n", dlVer, runtime.GOARCH)
				info, err := km.DownloadReleaseWithOptions(ctx, mihomo.DownloadOptions{
					Version:   dlVer,
					MirrorURL: dlMirror,
					Arch:      runtime.GOARCH,
				})
				if err != nil {
					return err
				}
				if dlUse {
					if err := km.Use(info.Version); err != nil {
						return err
					}
					info.Active = true
				}
				if dlGeo {
					gm := mihomo.NewGeoDataManager(paths.MihomoDir)
					gs := gm.Status()
					if !gs.GeoIPPresent || !gs.GeoSitePresent {
						fmt.Fprintln(out, "正在补齐 GeoIP / GeoSite 数据库...")
						_ = gm.DownloadWithProxy(ctx, dlMirror, 0)
					}
				}
				fmt.Fprintf(out, "内核一键安装完成: %s (active=%v, path=%s)\n", info.Version, info.Active, info.Path)
				return nil
			}

			fmt.Fprintf(out, "正在通过守护进程下载安装 Mihomo (%s)...\n", dlVer)
			info, err := rs.client().KernelDownload(ctx, ipc.KernelDownloadRequest{
				Version:     dlVer,
				MirrorURL:   dlMirror,
				Activate:    dlUse,
				WithGeoData: dlGeo,
			})
			if err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(out, "内核一键安装完成: %s (active=%v)\n", info.Version, info.Active)
			return nil
		},
	}
	installCmd.Flags().StringVar(&dlVer, "version", "latest", "目标版本号（默认 latest，或指定如 v1.19.1）")
	installCmd.Flags().StringVar(&dlMirror, "mirror", "", "GitHub 镜像加速前缀（留空自动尝试直连/代理/内置镜像）")
	installCmd.Flags().BoolVar(&dlUse, "use", true, "安装后立即激活并重启内核")
	installCmd.Flags().BoolVar(&dlGeo, "with-geodata", true, "若缺失 GeoIP/GeoSite 则一并自动下载")
	installCmd.Flags().BoolVar(&dlLocal, "local", false, "跳过守护进程直接本地安装（适合首次装机前使用）")

	var upMirror string
	var upForce, upGeo bool
	upgradeCmd := &cobra.Command{
		Use:     "upgrade",
		Aliases: []string{"update"},
		Short:   "一键检查并升级 Mihomo 内核至最新版（失败自动健康检查并回滚旧版本）",
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "正在检查并升级 Mihomo 内核...")
			resp, err := rs.client().KernelUpgrade(context.Background(), ipc.KernelUpgradeRequest{
				MirrorURL:   upMirror,
				Force:       upForce,
				WithGeoData: upGeo,
			})
			if err != nil {
				return wrapAPIError(err)
			}
			if !resp.Upgraded {
				fmt.Fprintf(out, "当前内核 %s 已是最新版本（如需强制重装可加 --force）\n", resp.CurrentVersion)
			} else {
				prev := resp.PreviousVersion
				if prev == "" {
					prev = "(无)"
				}
				fmt.Fprintf(out, "内核升级成功: %s -> %s（已校验健康运行）\n", prev, resp.CurrentVersion)
			}
			if resp.GeoDataUpdated {
				fmt.Fprintln(out, "GeoIP / GeoSite 已同步更新")
			}
			return nil
		},
	}
	upgradeCmd.Flags().StringVar(&upMirror, "mirror", "", "GitHub 镜像加速前缀")
	upgradeCmd.Flags().BoolVar(&upForce, "force", false, "即使当前已是最新版本也强制重新下载安装")
	upgradeCmd.Flags().BoolVar(&upGeo, "with-geodata", false, "升级内核的同时刷新 GeoIP/GeoSite 数据库")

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

	rmCmd := &cobra.Command{
		Use:     "rm <version>",
		Aliases: []string{"remove", "delete"},
		Short:   "删除未激活的旧版 Mihomo 内核释放空间",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rs.client().KernelRemove(context.Background(), args[0]); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "已删除旧版内核: %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(listCmd, checkCmd, importCmd, installCmd, upgradeCmd, useCmd, rollbackCmd, rmCmd)
	return cmd
}

func socketExists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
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
