package main

import (
	"github.com/spf13/cobra"
)

// grid agent — the agent-instrumentation command family (docs/specs/cli-layering.md):
// `setup` installs the agent-harness hooks that report lifecycle state;
// `teardown` removes every Grid-installed hook; `hook` is the stable interface
// the installed hook lines invoke at fire time.

func newAgentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Agent instrumentation (state hooks setup, teardown and reporting)",
		Long: "Agent instrumentation: `setup` installs the agent-harness hooks that " +
			"report agent lifecycle telemetry (so Grid can show any " +
			"agent's active/waiting/idle state); `teardown` removes every hook Grid " +
			"installed, old and new; `hook` is the stable interface those installed hooks " +
			"invoke at fire time.",
	}
	cmd.AddCommand(
		newAgentSetupCmd("setup", false),
		newAgentHookCmd("hook <state>"),
		newAgentTeardownCmd(),
	)
	return cmd
}
