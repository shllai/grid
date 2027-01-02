package main

import (
	"errors"
	"fmt"
	"io"

	"grid/internal/buildid"

	"github.com/spf13/cobra"
)

func shellInitBanner(shell string) string {
	p := buildid.Current()
	installRC := "~/.zshrc"
	if shell == "bash" {
		installRC = "~/.bashrc"
	}
	return fmt.Sprintf(`# %[1]s(1) %[2]s completion
# Install:
#   echo 'eval "$(%[1]s shell-init %[2]s)"' >> %[3]s
#
# This snippet is intended for `+"`eval`"+`, not for autoload via $fpath. It defines
# the cobra-generated _%[1]s completion function and registers it with the shell's
# completion system for the `+"`%[1]s`"+` command. %[1]s has no shell function wrapper —
# every subcommand is reached via `+"`%[1]s <subcommand>`"+`.
`, p.BinaryName, shell, installRC)
}

// zshCompinitShim is prepended to the cobra-generated zsh completion so that
// `compdef` is available even when the user's rc file hasn't already run
// `compinit`. Without this, sourcing the eval'd output from a fresh shell
// (or before compinit fires) fails with `compdef: command not found` and the
// `_grid` function never registers.
const zshCompinitShim = `
# Lazy-load compinit if the user hasn't already initialised the completion
# system — ` + "`compdef`" + ` is provided by compinit and is required to register _grid
# against the ` + "`grid`" + ` command at eval time.
(( $+functions[compdef] )) || { autoload -Uz compinit && compinit -i }

`

// newShellInitCmd returns the `grid shell-init <shell>` cobra command. It emits
// shell-eval-safe completion code for the given shell, suitable for the user
// (or the `shll` meta-CLI) to drop into their rc file as:
//
//	eval "$(grid shell-init zsh)"
func newShellInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "shell-init <shell>",
		Short:  "Emit shell completion integration for zsh or bash",
		Hidden: true,
		Long: `Emit shell-eval-safe completion code for the given shell.

The output is intended to be sourced via:

  eval "$(grid shell-init zsh)"

grid has no shell function wrapper — the snippet registers the cobra-generated
completion function for the grid command. compinit is lazy-loaded for zsh so the
snippet is safe to eval from a shell that hasn't yet run compinit.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			err := runShellInit(cmd, args)
			if err == nil {
				return nil
			}
			var ece *exitCodeError
			if errors.As(err, &ece) {
				fmt.Fprintln(cmd.ErrOrStderr(), ece.msg)
			}
			return err
		},
	}
}

// runShellInit is the core of `grid shell-init`. Split out from the cobra RunE
// so it's testable without the os.Exit side-effect that *exitCodeError
// triggers in the wrapper.
func runShellInit(cmd *cobra.Command, args []string) error {
	p := buildid.Current()
	if len(args) == 0 {
		return &exitCodeError{code: 2, msg: p.BinaryName + " shell-init: missing shell. Supported: zsh, bash"}
	}
	shell := args[0]
	switch shell {
	case "zsh", "bash", "fish", "powershell":
		// supported
	default:
		return &exitCodeError{code: 2, msg: fmt.Sprintf("%s shell-init: unsupported shell '%s'. Supported: zsh, bash", p.BinaryName, shell)}
	}

	out := cmd.OutOrStdout()
	if _, err := io.WriteString(out, shellInitBanner(shell)); err != nil {
		return fmt.Errorf("%s shell-init: write banner: %w", p.BinaryName, err)
	}

	root := cmd.Root()
	switch shell {
	case "zsh":
		if _, err := io.WriteString(out, zshCompinitShim); err != nil {
			return fmt.Errorf("%s shell-init: write compinit shim: %w", p.BinaryName, err)
		}
		if err := root.GenZshCompletion(out); err != nil {
			return fmt.Errorf("%s shell-init: zsh completion: %w", p.BinaryName, err)
		}
	case "bash":
		// V2 emits a richer script (with descriptions support); the second arg
		// enables completion descriptions.
		if err := root.GenBashCompletionV2(out, true); err != nil {
			return fmt.Errorf("%s shell-init: bash completion: %w", p.BinaryName, err)
		}
	case "fish":
		if err := root.GenFishCompletion(out, true); err != nil {
			return fmt.Errorf("%s shell-init: fish completion: %w", p.BinaryName, err)
		}
	case "powershell":
		if err := root.GenPowerShellCompletionWithDesc(out); err != nil {
			return fmt.Errorf("%s shell-init: powershell completion: %w", p.BinaryName, err)
		}
	}
	return nil
}
