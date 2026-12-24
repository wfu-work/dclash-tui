package install

import "fmt"

// RenderSystemdUnit generates /etc/systemd/system/dclashd.service tailored for CentOS 7 systemd 219+.
func (m *Manager) RenderSystemdUnit(binaryPath string) string {
	if binaryPath == "" {
		binaryPath = "/usr/local/bin/dclash"
	}
	return fmt.Sprintf(`[Unit]
Description=dclash-tui Proxy Daemon (CentOS 7 / Linux)
Documentation=https://github.com/wfu-work/dclash-tui
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
ExecStart=%s daemon run
ExecStopPost=%s daemon cleanup-net
Restart=on-failure
RestartSec=3
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
`, binaryPath, binaryPath)
}
