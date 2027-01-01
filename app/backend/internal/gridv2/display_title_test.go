package gridv2

import "testing"

func TestResolveTabDisplayTitle_PriorityAndSanitization(t *testing.T) {
	baseTab := Tab{
		ID:     "tab_7kf3m9x2qp4d",
		PageID: "pg_3mx8k4qp9w2d",
		Kind:   TabTerminal,
		Title:  "",
		Terminal: &TerminalTabSpec{
			Spawn: &TerminalSpawnSpec{Cwd: "/home/ubuntu/code/shllai/grid"},
		},
	}

	cases := []struct {
		name string
		tab  Tab
		term *ReconciledTerminal
		want string
	}{
		{
			name: "manual title wins over agent and command",
			tab: Tab{
				ID:     baseTab.ID,
				PageID: baseTab.PageID,
				Kind:   TabTerminal,
				Title:  "Deploy Box",
			},
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "vim",
				Cwd:            "/home/ubuntu/code/shllai/grid",
				Agent:          &AgentStateSidecar{State: "active", AgentSession: "claude:sess-1"},
			},
			want: "Deploy Box",
		},
		{
			name: "manual title matching former default stays fixed",
			tab: Tab{
				ID:     baseTab.ID,
				PageID: baseTab.PageID,
				Kind:   TabTerminal,
				Title:  "Terminal",
			},
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "vim",
				Cwd:            "/home/ubuntu/code/shllai/grid",
			},
			want: "Terminal",
		},
		{
			name: "active agent from sidecar wins over node runtime comm",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "node",
				Cwd:            "/home/ubuntu/code/shllai/grid",
				Agent:          &AgentStateSidecar{State: "active", AgentSession: "claude:sess-123"},
			},
			want: "Claude",
		},
		{
			name: "idle agent still wins when running under semver comm",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "2.1.76",
				Cwd:            "/home/ubuntu/code/shllai/grid",
				Agent:          &AgentStateSidecar{State: "idle", AgentSession: "claude:sess-123"},
			},
			want: "Claude",
		},
		{
			name: "custom agent provider capitalized",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "node",
				Agent:          &AgentStateSidecar{State: "waiting", AgentSession: "mybot:turn-9"},
			},
			want: "Mybot",
		},
		{
			name: "agent_cli label resolves agent display name",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "node",
				Labels:         map[string]string{"agent_cli": "codex"},
				Cwd:            "/home/ubuntu/code/shllai/grid",
			},
			want: "Codex",
		},
		{
			name: "foreground binary path without sidecar resolves executable basename",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "/usr/local/bin/codex",
				Cwd:            "/home/ubuntu/code/shllai/grid",
			},
			want: "codex",
		},
		{
			name: "non-shell foreground executable wins over cwd",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "vim",
				Cwd:            "/home/ubuntu/code/shllai/grid",
			},
			want: "vim",
		},
		{
			name: "stale idle agent sidecar does not mask vim foreground command",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "vim",
				ShellPID:       100,
				ForegroundPID:  200,
				Cwd:            "/home/ubuntu/code/shllai/grid",
				Agent:          &AgentStateSidecar{State: "idle", PID: 150, AgentSession: "claude:old"},
			},
			want: "vim",
		},
		{
			name: "shell back in foreground ignores stale idle agent sidecar and shows folder",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "-zsh",
				ShellPID:       100,
				ForegroundPID:  100,
				Cwd:            "/home/ubuntu/code/api",
				Agent:          &AgentStateSidecar{State: "idle", PID: 150, AgentSession: "claude:old"},
			},
			want: "api",
		},
		{
			name: "never exposes command arguments or secrets from foreground_comm",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "/usr/bin/curl -H 'Authorization: Bearer supersecret' https://api.example.com",
				Cwd:            "/home/ubuntu/code/api",
			},
			want: "curl",
		},
		{
			name: "never exposes env assignment secrets in foreground_comm",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "API_KEY=secret123",
				Cwd:            "/home/ubuntu/code/api",
			},
			want: "api",
		},
		{
			name: "shell argv with secret command string falls back to folder",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State: TerminalLive,
				Argv:  []string{"/bin/sh", "-lc", "TOKEN=topsecret run-job"},
				Cwd:   "/home/ubuntu/code/worker/",
			},
			want: "worker",
		},
		{
			name: "root folder displays slash",
			tab:  Tab{ID: baseTab.ID, PageID: baseTab.PageID, Kind: TabTerminal},
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "bash",
				Cwd:            "/",
			},
			want: "/",
		},
		{
			name: "tilde folder displays tilde",
			tab:  Tab{ID: baseTab.ID, PageID: baseTab.PageID, Kind: TabTerminal},
			term: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "zsh",
				Cwd:            "~",
			},
			want: "~",
		},
		{
			name: "spawn cwd fallback before live reconcile completes",
			tab:  baseTab,
			term: nil,
			want: "grid",
		},
		{
			name: "exited terminal falls back to folder",
			tab:  baseTab,
			term: &ReconciledTerminal{
				State:          TerminalExited,
				ForegroundComm: "vim",
				Cwd:            "/tmp/scratch",
			},
			want: "scratch",
		},
		{
			name: "neutral fallback when all metadata unavailable",
			tab:  Tab{ID: baseTab.ID, PageID: baseTab.PageID, Kind: TabTerminal},
			term: &ReconciledTerminal{State: TerminalMissing},
			want: "Terminal",
		},
		{
			name: "non-terminal kinds preserve explicit titles and kind fallbacks",
			tab:  Tab{ID: baseTab.ID, PageID: baseTab.PageID, Kind: TabPlan, Title: "Grid Pages"},
			term: nil,
			want: "Grid Pages",
		},
		{
			name: "untitled settings tab falls back to Settings",
			tab:  Tab{ID: baseTab.ID, PageID: baseTab.PageID, Kind: TabSettings},
			term: nil,
			want: "Settings",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveTabDisplayTitle(tc.tab, tc.term); got != tc.want {
				t.Fatalf("ResolveTabDisplayTitle() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolvePageDisplayTitle_SplitsFocusAndManualOverrides(t *testing.T) {
	tabA := Tab{
		ID:     "tab_aaaaaaaaaaaa",
		PageID: "pg_aaaaaaaaaaaa",
		Kind:   TabTerminal,
		Title:  "",
		Terminal: &TerminalTabSpec{
			Spawn: &TerminalSpawnSpec{Cwd: "/home/ubuntu/code/frontend"},
		},
	}
	tabB := Tab{
		ID:     "tab_bbbbbbbbbbbb",
		PageID: "pg_aaaaaaaaaaaa",
		Kind:   TabTerminal,
		Title:  "My Server",
	}
	tabC := Tab{
		ID:     "tab_cccccccccccc",
		PageID: "pg_aaaaaaaaaaaa",
		Kind:   TabPlan,
		Title:  "Grid Pages",
	}

	layout := &LayoutNode{
		Type:    LayoutSplit,
		Dir:     SplitHorizontal,
		Weights: []float64{0.5, 0.5},
		Children: []*LayoutNode{
			{
				Type:        LayoutPane,
				ID:          "pane_01JXYZ00000000000000000001",
				ActiveTabID: tabA.ID,
				TabIDs:      []string{tabA.ID, tabC.ID},
			},
			{
				Type:        LayoutPane,
				ID:          "pane_01JXYZ00000000000000000002",
				ActiveTabID: tabB.ID,
				TabIDs:      []string{tabB.ID},
			},
		},
	}

	doc := WorkspaceDoc{
		Tabs: map[string]Tab{
			tabA.ID: tabA,
			tabB.ID: tabB,
			tabC.ID: tabC,
		},
	}
	rec := map[string]ReconciledTab{
		tabA.ID: {
			Tab: tabA,
			Terminal: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "pytest",
				Cwd:            "/home/ubuntu/code/frontend",
			},
		},
		tabB.ID: {
			Tab: tabB,
			Terminal: &ReconciledTerminal{
				State:          TerminalLive,
				ForegroundComm: "node",
				Cwd:            "/home/ubuntu/code/backend",
			},
		},
	}

	// Automatic page focused on left pane -> follows active Tab of left pane (tabA -> "pytest").
	autoLeft := Page{
		ID:            "pg_aaaaaaaaaaaa",
		Title:         "",
		FocusedPaneID: "pane_01JXYZ00000000000000000001",
		FocusedTabID:  tabA.ID,
		Layout:        layout,
	}
	if got := ResolvePageDisplayTitle(autoLeft, doc, rec); got != "pytest" {
		t.Fatalf("auto page focused left = %q, want pytest", got)
	}

	// Automatic page focused on right pane -> manually named tabB supplies its name ("My Server").
	autoRight := Page{
		ID:            "pg_aaaaaaaaaaaa",
		Title:         "",
		FocusedPaneID: "pane_01JXYZ00000000000000000002",
		FocusedTabID:  tabB.ID,
		Layout:        layout,
	}
	if got := ResolvePageDisplayTitle(autoRight, doc, rec); got != "My Server" {
		t.Fatalf("auto page focused right = %q, want My Server", got)
	}

	// Manually renamed page stays fixed regardless of focused tab or live command.
	manualPage := Page{
		ID:            "pg_aaaaaaaaaaaa",
		Title:         "Release",
		FocusedPaneID: "pane_01JXYZ00000000000000000001",
		FocusedTabID:  tabA.ID,
		Layout:        layout,
	}
	if got := ResolvePageDisplayTitle(manualPage, doc, rec); got != "Release" {
		t.Fatalf("manual page = %q, want Release", got)
	}
}
