package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"

	"dclash-tui/internal/mihomo"
	"github.com/spf13/cobra"
)

func newNodeCmd(rs *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "node",
		Short: "查看策略组、切换节点与延迟测速",
	}

	groupsCmd := &cobra.Command{
		Use:   "groups",
		Short: "列出所有策略组及当前选中节点",
		RunE: func(cmd *cobra.Command, args []string) error {
			var resp struct {
				Proxies map[string]mihomo.ProxyItem `json:"proxies"`
			}
			if err := rs.client().MihomoProxyRequest(context.Background(), http.MethodGet, "/proxies", nil, &resp); err != nil {
				return wrapAPIError(err)
			}
			var names []string
			for k, p := range resp.Proxies {
				if len(p.All) > 0 {
					names = append(names, k)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				p := resp.Proxies[name]
				fmt.Fprintf(cmd.OutOrStdout(), "%-20s [%s] -> %s (%d 项)\n", p.Name, p.Type, p.Now, len(p.All))
			}
			return nil
		},
	}

	listCmd := &cobra.Command{
		Use:   "list <group>",
		Short: "列出指定策略组下的所有节点",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var resp struct {
				Proxies map[string]mihomo.ProxyItem `json:"proxies"`
			}
			if err := rs.client().MihomoProxyRequest(context.Background(), http.MethodGet, "/proxies", nil, &resp); err != nil {
				return wrapAPIError(err)
			}
			grp, ok := resp.Proxies[args[0]]
			if !ok {
				return fmt.Errorf("未找到策略组 %q", args[0])
			}
			for _, nodeName := range grp.All {
				mark := " "
				if nodeName == grp.Now {
					mark = "*"
				}
				p := resp.Proxies[nodeName]
				delayStr := "-"
				if len(p.History) > 0 {
					last := p.History[len(p.History)-1].Delay
					if last > 0 {
						delayStr = fmt.Sprintf("%dms", last)
					} else {
						delayStr = "timeout"
					}
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s %-30s %-12s %s\n", mark, nodeName, p.Type, delayStr)
			}
			return nil
		},
	}

	selectCmd := &cobra.Command{
		Use:   "select <group> <node>",
		Short: "切换策略组当前节点",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "/proxies/" + url.PathEscape(args[0])
			if err := rs.client().MihomoProxyRequest(context.Background(), http.MethodPut, path, map[string]string{"name": args[1]}, nil); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "策略组 %s 已切换为 %s\n", args[0], args[1])
			return nil
		},
	}

	var testURL string
	var timeoutMs int
	testCmd := &cobra.Command{
		Use:   "test <node>",
		Short: "测试单个节点延迟",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q := url.Values{}
			q.Set("url", testURL)
			q.Set("timeout", fmt.Sprintf("%d", timeoutMs))
			path := "/proxies/" + url.PathEscape(args[0]) + "/delay?" + q.Encode()
			var out struct {
				Delay int `json:"delay"`
			}
			if err := rs.client().MihomoProxyRequest(context.Background(), http.MethodGet, path, nil, &out); err != nil {
				return wrapAPIError(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %dms\n", args[0], out.Delay)
			return nil
		},
	}
	testCmd.Flags().StringVar(&testURL, "url", "http://www.gstatic.com/generate_204", "测速 URL")
	testCmd.Flags().IntVar(&timeoutMs, "timeout", 5000, "超时毫秒数")

	cmd.AddCommand(groupsCmd, listCmd, selectCmd, testCmd)
	return cmd
}
