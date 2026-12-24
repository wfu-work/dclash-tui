package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"dclash-tui/internal/config"
	"dclash-tui/internal/version"
	"dclash-tui/pkg/ipc"
	"github.com/spf13/cobra"
)

// TUILauncher starts the interactive Bubble Tea interface.
type TUILauncher func(socketPath string, mock bool) error

type rootState struct {
	socketPath string
	mockMode   bool
}

func (rs *rootState) client() *ipc.Client {
	return ipc.NewClient(rs.socketPath)
}

// NewRootCmd builds the full dclash CLI command tree.
func NewRootCmd(launchTUI TUILauncher) *cobra.Command {
	rs := &rootState{
		socketPath: config.DefaultSocketPath,
	}

	root := &cobra.Command{
		Use:           "dclash",
		Short:         "CentOS 7 / Linux 服务器代理管理套件（Daemon + TUI + CLI）",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if launchTUI == nil {
				return errors.New("TUI launcher not configured")
			}
			return launchTUI(rs.socketPath, rs.mockMode)
		},
	}

	root.PersistentFlags().StringVar(&rs.socketPath, "socket", config.DefaultSocketPath, "dclashd Unix socket path")
	root.Flags().BoolVar(&rs.mockMode, "mock", false, "run TUI in local mock mode (for UI preview without Linux daemon)")

	root.AddCommand(
		newDaemonCmd(rs),
		newStatusCmd(rs),
		newModeCmd(rs),
		newSubCmd(rs),
		newNodeCmd(rs),
		newEnvCmd(rs),
		newDockerCmd(rs),
		newTProxyCmd(rs),
		newKernelCmd(rs),
		newGeoDataCmd(rs),
		newOverrideCmd(rs),
		newDoctorCmd(rs),
		newOperatorCmd(rs),
		newInstallCmd(),
		newUninstallCmd(),
		newVersionCmd(),
	)
	return root
}

func newVersionCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "显示 dclash 版本与构建信息",
		RunE: func(cmd *cobra.Command, args []string) error {
			info := version.Info()
			if asJSON {
				return writeJSONOut(cmd.OutOrStdout(), info)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "dclash %s (commit %s, built %s, %s %s)\n",
				info.Version, info.Commit, info.BuildDate, info.GoVersion, info.Platform)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func wrapAPIError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *ipc.APIError
	if errors.As(err, &apiErr) && apiErr.RequiredRole == ipc.RoleAdmin {
		return fmt.Errorf("%s — 请使用 `sudo dclash ...` 以管理员权限重试", apiErr.Message)
	}
	return err
}

func writeJSONOut(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
