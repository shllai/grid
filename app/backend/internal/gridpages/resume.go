package gridpages

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"

	"grid/internal/gigfacts"
	"grid/internal/gridv2"
	"grid/internal/shellq"
)

// resumableCLI is the process-wide gig-backed predicate (gigfacts.Facts.CanResume)
// reporting whether a CLI name can resume a chat session.
var resumableCLI atomic.Pointer[func(string) bool]

// SetResumableCLI installs the resumable-CLI predicate derived from gig facts
// (Constitution §III). Passing nil uninstalls it. Safe for concurrent use.
func SetResumableCLI(f func(string) bool) {
	if f == nil {
		resumableCLI.Store(nil)
		return
	}
	resumableCLI.Store(&f)
}

func (sv *Service) canResumeCLI(cli string) bool {
	if cli == "" {
		return false
	}
	if sv != nil && sv.canResumeCLIFn != nil {
		return sv.canResumeCLIFn(cli)
	}
	if p := resumableCLI.Load(); p != nil {
		return (*p)(cli)
	}
	return false
}

func (sv *Service) lookPathFn() func(file string) (string, error) {
	if sv != nil && sv.lookPath != nil {
		return sv.lookPath
	}
	return exec.LookPath
}

// resolveResumableAgent verifies whether sc carries a valid, gig-resumable
// agent session reference (<cli>:<id>). Returns (agent, "") when resumable,
// (nil, "") when no agent session was captured, or (nil, reason) when a
// captured session cannot be resumed.
func (sv *Service) resolveResumableAgent(sc *gridv2.AgentStateSidecar) (*gridv2.ResumableAgent, string) {
	if sc == nil {
		return nil, ""
	}
	ref := strings.TrimSpace(sc.AgentSession)
	if ref == "" {
		return nil, ""
	}
	if !gigfacts.ValidChatRef(ref) {
		return nil, fmt.Sprintf("invalid agent session ref %q", ref)
	}
	cli, sessionID, ok := strings.Cut(ref, ":")
	if !ok || cli == "" || sessionID == "" {
		return nil, fmt.Sprintf("invalid agent session ref %q", ref)
	}
	if !sv.canResumeCLI(cli) {
		return nil, fmt.Sprintf("CLI %q is not resumable", cli)
	}
	return &gridv2.ResumableAgent{
		Agent:      cli,
		SessionID:  sessionID,
		SessionRef: ref,
	}, ""
}

// buildAgentResumeArgv builds the gmuxd argv that reopens agent idle at its
// composer via gig with interactive-shell rc sourcing and shell fallback on
// exit. Never appends a prompt argument (Constitution §II & §III).
func buildAgentResumeArgv(agent *gridv2.ResumableAgent) ([]string, error) {
	if agent == nil || !gigfacts.ValidChatRef(agent.SessionRef) {
		return nil, fmt.Errorf("%w: invalid resumable agent session ref", ErrValidation)
	}
	launch := shellq.WithShellFallback(shellq.Interactive("gig start session --resume " + agent.SessionRef + " --"))
	return []string{"/bin/sh", "-c", launch}, nil
}

// isPlainShellArgv reports whether argv invokes only a bare interactive/login
// shell without any command execution flags (e.g. -c) or script arguments.
// Non-shell commands are never replayed during bulk restore (Constitution §II).
func isPlainShellArgv(argv []string) bool {
	if len(argv) == 0 {
		return true
	}
	base := strings.TrimPrefix(path.Base(strings.TrimSpace(argv[0])), "-")
	switch base {
	case "sh", "bash", "zsh", "fish", "dash", "ksh", "csh", "tcsh", "nu", "elvish":
	default:
		return false
	}
	for _, arg := range argv[1:] {
		switch arg {
		case "-l", "--login", "-i", "--interactive", "-il", "-li":
		default:
			return false
		}
	}
	return true
}

// safeRespawnShellArgv returns an explicit plain-shell argv for a non-resumed
// terminal restore: plain shells are preserved, while empty or arbitrary
// non-shell commands / previous agent launch prompts are replaced with an
// explicit interactive shell so gmuxd's RespawnTerminal (which reuses the prior
// argv when Argv is empty) never replays earlier commands (Constitution §II).
func safeRespawnShellArgv(sp *gridv2.TerminalSpawnSpec) []string {
	if sp != nil && len(sp.Argv) > 0 && isPlainShellArgv(sp.Argv) {
		return append([]string(nil), sp.Argv...)
	}
	return defaultInteractiveShellArgv()
}

func defaultInteractiveShellArgv() []string {
	sh := strings.TrimSpace(os.Getenv("SHELL"))
	if sh != "" && filepath.IsAbs(sh) {
		if info, err := os.Stat(sh); err == nil && !info.IsDir() {
			return []string{sh}
		}
	}
	return []string{"/bin/sh"}
}
