package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"grid/internal/agentcontext"
	"grid/internal/gigfacts"
	"grid/internal/gigsettings"
	"grid/internal/gitinfo"
	"grid/internal/gridclient"
	"grid/internal/gridv2"
	"grid/internal/tmux"

	"github.com/spf13/cobra"
)

const (
	contextGitTimeout        = 5 * time.Second
	contextCallerTimeout     = 3 * time.Second
	contextTranscriptTimeout = time.Second
)

func saveContextFacts(ctx context.Context, cmd *cobra.Command, sink outputSink) agentcontext.Facts {
	var facts agentcontext.Facts
	readContextCaller(ctx, cmd, &facts, sink)
	cwd, err := os.Getwd()
	if err != nil {
		sink.Notef("working directory capture skipped: %v\n", err)
		return facts
	}
	facts.CWD = cwd
	readContextGit(ctx, &facts, sink)
	return facts
}

// readContextCaller resolves $GMUX_TERMINAL_ID + $GMUX_SOCKET through SHL-254's
// host-aware caller resolver. It stamps tab_url (and agent/transcript facts)
// ONLY when the caller is verified on the resolved local host; remote targets,
// host_id mismatches, stale sockets, and non-live terminals fail closed.
func readContextCaller(ctx context.Context, cmd *cobra.Command, facts *agentcontext.Facts, sink outputSink) {
	if cmd == nil {
		cmd = newRootCmd()
	}
	client, err := resolveGridClient(cmd)
	if err != nil || !isLocalHostTarget(client.Target()) {
		return
	}

	callerCtx, cancel := context.WithTimeout(ctx, contextCallerTimeout)
	defer cancel()

	rec, err := client.GetWorkspace(callerCtx)
	if err == nil {
		caller := resolveGridCallerContext(callerCtx, client, &rec)
		if !caller.Found || caller.TabID == "" {
			return
		}
		if liveTab, ok := rec.Workspace.Tabs[caller.TabID]; ok {
			facts.TabURL = contextCanonicalTabURL(callerCtx, caller.TabID, liveTab.CanonicalURL)
		}
		if rt, ok := rec.Tabs[caller.TabID]; ok && rt.Terminal != nil {
			provider, ref := extractTerminalAgentIdentity(rt.Terminal)
			stampContextAgentFacts(ctx, facts, sink, provider, ref)
		}
		return
	}

	// Only fall back to offline local state.db resolution when the local daemon
	// is genuinely unreachable and the local gmuxd socket is verified live.
	var ce *gridclient.ClientError
	if errors.As(err, &ce) && ce.Kind == gridclient.ErrKindUnreachable {
		if _, tabPtr, ok := resolveOfflineLocalCallerTab(callerCtx, client); ok && tabPtr != nil {
			facts.TabURL = contextCanonicalTabURL(callerCtx, tabPtr.ID, tabPtr.CanonicalURL)
		}
	}
}

func contextCanonicalTabURL(ctx context.Context, tabID, canonicalURL string) string {
	if canonicalURL != "" {
		if _, _, err := gridv2.ParseCanonicalTabURL(canonicalURL); err == nil {
			return canonicalURL
		}
	}
	if origin := resolveCanonicalOrigin(ctx); origin != "" {
		if addr, err := gridv2.FormatTabAddress(origin, tabID); err == nil && addr.CanonicalURL != "" {
			return addr.CanonicalURL
		}
	}
	return ""
}

func extractTerminalAgentIdentity(term *gridv2.ReconciledTerminal) (provider, ref string) {
	if term == nil {
		return "", ""
	}
	if term.ResumableAgent != nil && term.ResumableAgent.Agent != "" && term.ResumableAgent.SessionID != "" {
		return term.ResumableAgent.Agent, term.ResumableAgent.SessionID
	}
	if term.Agent != nil && term.Agent.AgentSession != "" {
		return tmux.ParseAgentSessionRef(term.Agent.AgentSession)
	}
	return "", ""
}

func stampContextAgentFacts(ctx context.Context, facts *agentcontext.Facts, sink outputSink, provider, ref string) {
	if provider == "" || ref == "" {
		return
	}
	facts.Agent = provider
	facts.AgentSession = provider + ":" + ref
	transcriptCtx, cancelTranscript := context.WithTimeout(ctx, contextTranscriptTimeout)
	defer cancelTranscript()
	loc, err := gigfacts.ChatPath(transcriptCtx, provider+":"+ref)
	switch {
	case err == nil && loc.Kind == gigfacts.ChatKindFile:
		// Only a stable file is stamped: gig's export files live one hour,
		// and a durable context note must not carry a path that expires.
		facts.Transcript, _ = filepath.Abs(loc.Path)
	case err == nil:
		// kind export — nothing stamped, no note (an optional fact).
	case transcriptCtx.Err() != nil:
		sink.Notef("transcript path capture skipped: %v\n", transcriptCtx.Err())
	case errors.Is(err, gigsettings.ErrNotInstalled):
		sink.Notef("transcript path capture skipped: %s\n", gigfacts.InstallHint("reading an agent chat"))
	}
}

func readContextGit(ctx context.Context, facts *agentcontext.Facts, sink outputSink) {
	gitCtx, cancel := context.WithTimeout(ctx, contextGitTimeout)
	defer cancel()
	facts.Repo = gitinfo.MainWorktreeRoot(gitCtx, facts.CWD)

	cmd := exec.CommandContext(gitCtx, "git", "-C", facts.CWD, "rev-parse", "--revs-only", "HEAD", "--symbolic-full-name", "HEAD", "--")
	out, err := cmd.Output()
	if err == nil {
		head, ref, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		facts.Head = head
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			facts.Branch = branch
		}
		if facts.Repo == "" {
			sink.Notef("git repository root capture skipped for %q\n", facts.CWD)
		}
		return
	}
	if facts.Repo != "" {
		// An unborn HEAD has a branch name but no revision for rev-parse.
		branch := exec.CommandContext(gitCtx, "git", "-C", facts.CWD, "symbolic-ref", "--quiet", "HEAD")
		if ref, branchErr := branch.Output(); branchErr == nil {
			if name, ok := strings.CutPrefix(strings.TrimSpace(string(ref)), "refs/heads/"); ok {
				facts.Branch = name
			}
		}
	}
	sink.Notef("git revision capture skipped for %q: %v\n", facts.CWD, err)
}
