package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
)

func newDoctorCmd(rs *rootState) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "一键全面体检（CentOS 7 内核/iptables/DNS/Docker/连通性）",
		RunE: func(cmd *cobra.Command, args []string) error {
			rep, err := rs.client().Doctor(context.Background())
			if err != nil {
				return wrapAPIError(err)
			}
			if asJSON {
				return writeJSONOut(cmd.OutOrStdout(), rep)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "dclash 体检报告: OK=%d WARN=%d FAIL=%d\n", rep.OKCount, rep.WarnCount, rep.FailCount)
			for _, c := range rep.Checks {
				fmt.Fprintf(out, "[%-4s] [%-12s] %-24s %s\n", c.Status, c.Category, c.Name, c.Detail)
				if c.Remediation != "" {
					fmt.Fprintf(out, "       建议: %s\n", c.Remediation)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}
