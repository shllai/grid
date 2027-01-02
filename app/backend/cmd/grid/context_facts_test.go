package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/agentcontext"
	"grid/internal/hosts"
	"grid/internal/testutil"
)

func tabNewGitDo(t *testing.T, dir string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	full := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, string(out))
	}
}

func TestContextFactsOmitUnverifiedCaller(t *testing.T) {
	ts, _, dbPath, _ := startPresentTestServer(t)
	stubPresentEnv(t, ts.URL)
	stubLocalSelfIdentity(t, ts.URL, hosts.HealthInfo{
		Status:       "ok",
		CanonicalURL: "https://grid-loom2.tail1234.ts.net",
	}, true, "loom2", "")

	sockPath := makeTempUnixSocket(t)

	for _, tc := range []struct {
		name         string
		termID       string
		envSock      string
		expectedSock string
	}{
		{"empty env", "", "", sockPath},
		{"bad term id", "not-a-num", sockPath, sockPath},
		{"mismatched socket", "42", "/tmp/other.sock", sockPath},
		{"unbound terminal", "999", sockPath, sockPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubCallerContext(t, tc.termID, tc.envSock, tc.expectedSock, dbPath)
			var got agentcontext.Facts
			readContextCaller(t.Context(), newRootCmd(), &got, newSinkWriters(&bytes.Buffer{}, &bytes.Buffer{}))
			if got.TabURL != "" || got.Agent != "" || got.AgentSession != "" || got.Transcript != "" {
				t.Errorf("%s populated facts: %+v", tc.name, got)
			}
		})
	}
}

func TestContextFactsVerifiedCallerStampsTabURLAndRejectsWrongHost(t *testing.T) {
	dir := isolateContextHome(t)
	ts, _, svc, muxMgr, _ := startTestGridAPIServer(t)
	stubPresentEnv(t, ts.URL)

	_, tabID, termID, sockPath := bindRealTerminalForCallerTest(t, svc, muxMgr, "Work", "Agent")
	stubCallerSeams(t, termID, sockPath, sockPath, svc.Store())

	// 1. Verified caller on local host stamps canonical tab_url (https://grid.example.org/<tab_id>).
	out, stderr, code := runContextTest(t, strings.NewReader("verified caller handoff"), "save")
	if code != 0 {
		t.Fatalf("save failed: code=%d stderr=%q", code, stderr)
	}
	doc, err := agentcontext.Load(dir, strings.TrimSpace(out), nil)
	if err != nil {
		t.Fatal(err)
	}
	wantLine := "tab_url: https://grid.example.org/" + tabID + "\n"
	if !bytes.Contains(doc.Data, []byte(wantLine)) {
		t.Errorf("saved note missing %q:\n%s", wantLine, doc.Data)
	}

	// 2. Host ID mismatch (local daemon reports a different host_id) -> fail closed, NO tab_url!
	otherTS, _, _, _ := startPresentTestServer(t)
	stubPresentEnv(t, otherTS.URL)

	out, stderr, code = runContextTest(t, strings.NewReader("wrong host handoff"), "save")
	if code != 0 {
		t.Fatalf("wrong host save failed: code=%d stderr=%q", code, stderr)
	}
	doc, err = agentcontext.Load(dir, strings.TrimSpace(out), nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(doc.Data, []byte("tab_url:")) {
		t.Errorf("unexpected tab_url stamped on mismatched host:\n%s", doc.Data)
	}
}

func TestContextFactsAgentTranscriptAndGigMissing(t *testing.T) {
	const ref = "6f0d9e2a-1c3b-4f7e-9a2d-8b5c4e1f0a37"
	root := t.TempDir()
	path := filepath.Join(root, "sessions", "rollout-t-"+ref+".jsonl")

	t.Run("stable file transcript stamped", func(t *testing.T) {
		testutil.GigOnPath(t, testutil.GigStub{
			ChatPaths: map[string]testutil.GigChatPath{
				"codex:" + ref: {Path: path},
			},
		})
		var stderr bytes.Buffer
		var got agentcontext.Facts
		stampContextAgentFacts(t.Context(), &got, newSinkWriters(&bytes.Buffer{}, &stderr), "codex", ref)
		if got.Agent != "codex" || got.AgentSession != "codex:"+ref || got.Transcript != path {
			t.Fatalf("facts = %+v, stderr = %q", got, stderr.String())
		}
	})

	t.Run("opencode export not stamped", func(t *testing.T) {
		state := t.TempDir()
		expPath := filepath.Join(state, "gig", "exports", "ses_note123.jsonl")
		testutil.GigOnPath(t, testutil.GigStub{
			ChatPaths: map[string]testutil.GigChatPath{
				"opencode:ses_note123": {Path: expPath, Export: true},
			},
		})
		var stderr bytes.Buffer
		var got agentcontext.Facts
		stampContextAgentFacts(t.Context(), &got, newSinkWriters(&bytes.Buffer{}, &stderr), "opencode", "ses_note123")
		if got.Agent != "opencode" || got.AgentSession != "opencode:ses_note123" || got.Transcript != "" || stderr.Len() != 0 {
			t.Fatalf("facts = %+v, stderr = %q", got, stderr.String())
		}
	})

	t.Run("missing gig notes install hint without failing", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		var stderr bytes.Buffer
		var got agentcontext.Facts
		stampContextAgentFacts(t.Context(), &got, newSinkWriters(&bytes.Buffer{}, &stderr), "claude", "5d80479e-8f25-46cd-a0d4-e51435508a37")
		if got.Agent != "claude" || got.AgentSession == "" || got.Transcript != "" {
			t.Fatalf("facts = %+v", got)
		}
		if !strings.Contains(stderr.String(), "transcript path capture skipped: gig is required for reading an agent chat") {
			t.Errorf("stderr = %q, want install-hint skip note", stderr.String())
		}
	})
}

func TestContextFactsGit(t *testing.T) {
	main, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "linked")
	tabNewGitDo(t, main, "init", "-b", "unborn")

	var stderr bytes.Buffer
	sink := newSinkWriters(&bytes.Buffer{}, &stderr)
	facts := agentcontext.Facts{CWD: main}
	readContextGit(t.Context(), &facts, sink)
	if facts.Repo != main || facts.Branch != "unborn" || facts.Head != "" {
		t.Errorf("unborn facts = %+v", facts)
	}
	tabNewGitDo(t, main, "-c", "commit.gpgSign=false", "commit", "--allow-empty", "-m", "seed")
	tabNewGitDo(t, main, "worktree", "add", "-b", "topic/note", linked)
	if err := os.WriteFile(filepath.Join(linked, "HEAD"), []byte("untracked path"), 0o600); err != nil {
		t.Fatal(err)
	}
	facts = agentcontext.Facts{CWD: linked}
	stderr.Reset()
	readContextGit(t.Context(), &facts, sink)
	if facts.Repo != main || facts.Branch != "topic/note" || len(facts.Head) != 40 || stderr.Len() != 0 {
		t.Errorf("linked facts = %+v, stderr = %q", facts, stderr.String())
	}
	head := facts.Head
	tabNewGitDo(t, linked, "checkout", "--detach")
	facts = agentcontext.Facts{CWD: linked}
	readContextGit(t.Context(), &facts, sink)
	if facts.Repo != main || facts.Branch != "" || facts.Head != head {
		t.Errorf("detached facts = %+v", facts)
	}
}
