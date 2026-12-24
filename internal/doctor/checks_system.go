package doctor

import (
	"context"
	"fmt"
	"strings"

	"dclash-tui/internal/config"
	"dclash-tui/internal/profile"
	"dclash-tui/internal/sysproxy/tproxy"
	"dclash-tui/pkg/ipc"
)

func (r *Runner) checkSystem(ctx context.Context) []ipc.DoctorCheck {
	var checks []ipc.DoctorCheck
	runner := r.deps.Runner

	kernelRel := "unknown"
	if runner != nil {
		if res, err := runner.Run(ctx, "uname", "-r"); err == nil && strings.TrimSpace(res.Stdout) != "" {
			kernelRel = strings.TrimSpace(res.Stdout)
		}
	}
	kernelCheck := ipc.DoctorCheck{
		Category: "System",
		Name:     "Linux Kernel",
		Status:   "OK",
		Detail:   kernelRel,
	}
	if r.deps.Config.TProxy.Engine == config.EngineTUN {
		if warn := tproxy.KernelSupportsTUNWarn(kernelRel); warn != "" {
			kernelCheck.Status = "WARN"
			kernelCheck.Detail = kernelRel + " (TUN 不推荐)"
			kernelCheck.Remediation = warn
		}
	}
	checks = append(checks, kernelCheck)

	if runner != nil {
		if _, err := runner.LookPath("iptables"); err != nil {
			checks = append(checks, ipc.DoctorCheck{
				Category:    "System",
				Name:        "iptables 工具",
				Status:      "WARN",
				Detail:      "未检测到 iptables",
				Remediation: "CentOS 7 整机透明代理需要 iptables，请执行 yum install -y iptables",
			})
		} else {
			checks = append(checks, ipc.DoctorCheck{
				Category: "System",
				Name:     "iptables 工具",
				Status:   "OK",
				Detail:   "已安装",
			})
		}
		if _, err := runner.LookPath("getenforce"); err == nil {
			if res, err := runner.Run(ctx, "getenforce"); err == nil {
				se := strings.TrimSpace(res.Stdout)
				checks = append(checks, ipc.DoctorCheck{
					Category: "System",
					Name:     "SELinux 状态",
					Status:   "OK",
					Detail:   se + " (写入受管文件时自动调用 restorecon)",
				})
			}
		}
		if _, err := runner.LookPath("systemctl"); err == nil {
			if res, err := runner.Run(ctx, "systemctl", "is-active", "firewalld"); err == nil && strings.TrimSpace(res.Stdout) == "active" {
				checks = append(checks, ipc.DoctorCheck{
					Category: "System",
					Name:     "firewalld 服务",
					Status:   "OK",
					Detail:   "运行中（Daemon 已启用 30s 透明代理规则漂移自愈）",
				})
			}
		}
	}

	return checks
}

func (r *Runner) checkKernelAndGeo(ctx context.Context) []ipc.DoctorCheck {
	var checks []ipc.DoctorCheck

	standby := false
	if r.deps.KernelMgr != nil {
		if p, err := r.deps.KernelMgr.CurrentPath(); err != nil {
			standby = true
			checks = append(checks, ipc.DoctorCheck{
				Category:    "Kernel",
				Name:        "Mihomo 内核",
				Status:      "WARN",
				Detail:      "未安装内核（当前处于 STANDBY 待命态）",
				Remediation: "请运行 dclash kernel import <mihomo.gz> 或 dclash kernel install 下载内核",
			})
		} else {
			checks = append(checks, ipc.DoctorCheck{
				Category: "Kernel",
				Name:     "Mihomo 内核",
				Status:   "OK",
				Detail:   p,
			})
		}
	}

	if r.deps.MihomoAPI != nil {
		if ver, err := r.deps.MihomoAPI.Version(ctx); err != nil {
			if standby {
				checks = append(checks, ipc.DoctorCheck{
					Category:    "Kernel",
					Name:        "Mihomo Controller API",
					Status:      "WARN",
					Detail:      "待命态未启动（STANDBY）",
					Remediation: "导入 Mihomo 内核并激活订阅后自动启动",
				})
			} else {
				checks = append(checks, ipc.DoctorCheck{
					Category:    "Kernel",
					Name:        "Mihomo Controller API",
					Status:      "FAIL",
					Detail:      fmt.Sprintf("不可达: %v", err),
					Remediation: "请检查 dclashd 日志或激活有效订阅后重启内核",
				})
			}
		} else {
			checks = append(checks, ipc.DoctorCheck{
				Category: "Kernel",
				Name:     "Mihomo Controller API",
				Status:   "OK",
				Detail:   fmt.Sprintf("在线 (%s, 127.0.0.1:%d)", ver, r.deps.Config.Ports.Controller),
			})
		}
	}

	if r.deps.GeoMgr != nil {
		gs := r.deps.GeoMgr.Status()
		if gs.GeoIPPresent && gs.GeoSitePresent {
			checks = append(checks, ipc.DoctorCheck{
				Category: "Kernel",
				Name:     "GeoData (GeoIP/GeoSite)",
				Status:   "OK",
				Detail:   fmt.Sprintf("GeoIP %.1f KB / GeoSite %.1f KB", float64(gs.GeoIPSize)/1024, float64(gs.GeoSiteSize)/1024),
			})
		} else {
			missing := []string{}
			if !gs.GeoIPPresent {
				missing = append(missing, "geoip.metadb")
			}
			if !gs.GeoSitePresent {
				missing = append(missing, "geosite.dat")
			}
			checks = append(checks, ipc.DoctorCheck{
				Category:    "Kernel",
				Name:        "GeoData (GeoIP/GeoSite)",
				Status:      "WARN",
				Detail:      "缺失: " + strings.Join(missing, ", "),
				Remediation: "请运行 dclash geodata import --bundle <tar.gz> 或配置镜像后执行 dclash geodata update",
			})
		}
	}

	return checks
}

func (r *Runner) checkDNS() []ipc.DoctorCheck {
	var checks []ipc.DoctorCheck
	hostDNS, err := profile.ParseHostResolvConf(r.deps.ResolvPath)
	if err != nil {
		checks = append(checks, ipc.DoctorCheck{
			Category:    "DNS",
			Name:        "宿主机 /etc/resolv.conf",
			Status:      "WARN",
			Detail:      fmt.Sprintf("读取失败: %v", err),
			Remediation: "将回退使用公共 DNS (223.5.5.5 / 119.29.29.29)",
		})
		return checks
	}
	if hostDNS.OnlyLoopback {
		checks = append(checks, ipc.DoctorCheck{
			Category:    "DNS",
			Name:        "宿主机 /etc/resolv.conf",
			Status:      "WARN",
			Detail:      "仅配置了 127.x 回环 DNS；DCLASH_DNS 默认跳过 127.0.0.0/8，透明代理域名劫持可能无法生效",
			Remediation: "建议在 /etc/resolv.conf 中配置非回环上游 DNS（如 VPC DNS 或 223.5.5.5）",
		})
	} else {
		detail := fmt.Sprintf("上游: %s", strings.Join(hostDNS.Nameservers, ", "))
		if len(hostDNS.SearchDomains) > 0 {
			detail += fmt.Sprintf(" | 搜索域(已保留直连): %s", strings.Join(hostDNS.SearchDomains, ", "))
		}
		checks = append(checks, ipc.DoctorCheck{
			Category: "DNS",
			Name:     "宿主机 /etc/resolv.conf",
			Status:   "OK",
			Detail:   detail,
		})
	}
	return checks
}

func (r *Runner) checkProxyModes(ctx context.Context) []ipc.DoctorCheck {
	var checks []ipc.DoctorCheck

	if r.deps.ShellMgr != nil {
		if ys, err := r.deps.ShellMgr.InspectYum(); err == nil && ys.ExternalProxyConflict {
			checks = append(checks, ipc.DoctorCheck{
				Category:    "ProxyModes",
				Name:        "yum.conf 代理冲突检查",
				Status:      "WARN",
				Detail:      "检测到 /etc/yum.conf [main] 中存在非 dclash 托管的手工 proxy= 配置",
				Remediation: "请清理 /etc/yum.conf 中多余的 proxy= 行，避免与 dclash 代理冲突",
			})
		} else {
			checks = append(checks, ipc.DoctorCheck{
				Category: "ProxyModes",
				Name:     "yum.conf 代理检查",
				Status:   "OK",
				Detail:   "无冲突配置",
			})
		}
	}

	if r.deps.DockerMgr != nil {
		if ds, err := r.deps.DockerMgr.Inspect(ctx); err == nil {
			if !ds.Installed {
				checks = append(checks, ipc.DoctorCheck{
					Category: "ProxyModes",
					Name:     "Docker 拉镜像代理",
					Status:   "OK",
					Detail:   "宿主机未安装 Docker（已跳过）",
				})
			} else if ds.RestartRequired {
				checks = append(checks, ipc.DoctorCheck{
					Category:    "ProxyModes",
					Name:        "Docker 拉镜像代理",
					Status:      "WARN",
					Detail:      fmt.Sprintf("drop-in 配置已更新但 dockerd 尚未重启（当前运行中容器: %d）", ds.RunningContainers),
					Remediation: "请在 TUI 二次确认重启或执行 sudo dclash docker restart 使代理生效",
				})
			} else {
				stateDesc := "未启用"
				if ds.Enabled {
					stateDesc = "已启用并生效"
				}
				checks = append(checks, ipc.DoctorCheck{
					Category: "ProxyModes",
					Name:     "Docker 拉镜像代理",
					Status:   "OK",
					Detail:   stateDesc,
				})
			}
		}
	}

	if r.deps.TProxyEng != nil {
		sshPorts := r.deps.TProxyEng.DetectedSSHPorts(r.deps.Config.TProxy.SSHPorts)
		checks = append(checks, ipc.DoctorCheck{
			Category: "ProxyModes",
			Name:     "SSH 防锁死端口",
			Status:   "OK",
			Detail:   fmt.Sprintf("已自动保护入站端口: %v", sshPorts),
		})

		if r.deps.State.TProxyState == "active" {
			ok, detail := r.deps.TProxyEng.CheckIntegrity(ctx, r.deps.Config.TProxy.Engine)
			if !ok {
				checks = append(checks, ipc.DoctorCheck{
					Category:    "ProxyModes",
					Name:        "TProxy 规则完整性",
					Status:      "FAIL",
					Detail:      detail,
					Remediation: "可能因 firewall-cmd --reload 导致规则漂移，请执行 dclash tproxy on 或等待 30s 自动修复",
				})
			} else {
				checks = append(checks, ipc.DoctorCheck{
					Category: "ProxyModes",
					Name:     "TProxy 规则完整性",
					Status:   "OK",
					Detail:   fmt.Sprintf("引擎 %s 规则完好", r.deps.Config.TProxy.Engine),
				})
			}
		} else if r.deps.State.TProxyState == "suspended_fail_open" {
			checks = append(checks, ipc.DoctorCheck{
				Category:    "ProxyModes",
				Name:        "TProxy 状态",
				Status:      "WARN",
				Detail:      "当前处于 Fail-Open 降级直连（等待 Mihomo 恢复）",
				Remediation: "请排查 Mihomo 内核异常，内核恢复健康后将自动重新挂载透明代理",
			})
		}
	}

	return checks
}
