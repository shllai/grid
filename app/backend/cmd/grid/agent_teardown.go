package main

import (
	"bufio"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
)

// rk agent teardown — remove every hook hexokit installed into the agent CLIs'
// configs: unsubscribe hexokit from gig's relay (`gig hooks unsubscribe --by hexokit`),
// remove any leftover legacy `gig events rm --by hexokit` entries, and remove
// the ones an older xk installed itself under the run-kit mark. Never removes
// gig's own shared relay hooks (`gig-events:gig`). It touches nothing else setup
// manages (the tmux shim, the launcher, the gui block, the context provider, the
// operator skill); `rk agent setup --uninstall` removes those too. `rk agent
// teardown && rk agent setup` moves from the old hooks to gig's relay.

func newAgentTeardownCmd() *cobra.Command {
	var yes, dryRun bool
	c := &cobra.Command{
		Use:   "teardown",
		Short: "Remove every agent hook Grid installed, old and new",
		Long: "Remove Grid's agent-harness lifecycle hook integration: unsubscribe Grid " +
			"from gig's hooks relay (`gig hooks unsubscribe --by grid` — keeping gig's own " +
			"shared relay hooks intact for other tools), remove any leftover legacy direct " +
			"`gig events rm --by grid` entries, and remove legacy pre-relay direct hooks " +
			"(handlers calling `agent hook --agent` or `agent-hook --agent`, inline " +
			"@rk_agent_state writes, legacy Copilot/OpenCode/Kimi/Antigravity hook blocks). " +
			"Only those entries are removed; the rest of each file is kept. " +
			"Anything that cannot be removed safely is listed and left as it is. A preview is " +
			"shown before anything is written. Run `grid agent teardown && grid agent setup` once to " +
			"move from old hooks to gig's relay. Use --yes to remove without prompting, or " +
			"--dry-run to preview and write nothing.",
		Args:         usageArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			in := cmd.InOrStdin()
			return runAgentTeardown(newSink(cmd), in, consent{yes: yes, dryRun: dryRun, stdinIsTTY: isTerminal(in)})
		},
	}
	c.Flags().BoolVarP(&yes, "yes", "y", false, "Remove without prompting (non-interactive consent)")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "Show what would be removed and write nothing (wins over --yes)")
	return c
}

// runAgentTeardown runs the teardown step; split from RunE so it is testable
// without a TTY.
func runAgentTeardown(sink outputSink, in io.Reader, cons consent) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("could not determine home directory: %w", err)
	}
	_, err = agentTeardownStep(sink, bufio.NewReader(in), home, cons)
	return err
}
