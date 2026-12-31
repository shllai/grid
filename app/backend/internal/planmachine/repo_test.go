package planmachine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"grid/internal/hop"
	"grid/internal/linear"
)

func TestResolveRepoRoot(t *testing.T) {
	absDir := t.TempDir()
	registry := func(context.Context) (hop.ListResult, error) {
		return hop.ListResult{
			Status: hop.StatusReady,
			Repos: []hop.Repo{
				{Name: "hexokit", Path: "/code/hexokit", Cloned: true},
				{Name: "uncloned", Path: "/code/uncloned", URL: "git@github.com:org/uncloned.git", Cloned: false},
			},
		}, nil
	}
	noRegistry := func(context.Context) (hop.ListResult, error) { return hop.ListResult{}, errors.New("no hop") }
	root := func(path string) func(context.Context, string) (string, error) {
		return func(context.Context, string) (string, error) { return path, nil }
	}
	tests := []struct {
		name, label, def string
		src              RepoSources
		want             string
		wantErr          bool
		wantReason       RepoMissingReason
	}{
		{name: "label from hop", label: "HexoKit", src: RepoSources{ListRepos: registry, OperatorRoot: root("/op")}, want: "/code/hexokit"},
		{name: "default repo", def: "hexokit", src: RepoSources{ListRepos: registry, OperatorRoot: root("/op")}, want: "/code/hexokit"},
		{name: "absolute label", label: absDir, src: RepoSources{ListRepos: noRegistry, OperatorRoot: root("")}, want: absDir},
		{name: "missing absolute label", label: "/nonexistent/abs/repo/xyz", src: RepoSources{ListRepos: noRegistry, OperatorRoot: root("")}, wantErr: true, wantReason: RepoMissingNotCloned},
		{name: "matching operator root falls back", label: "op", src: RepoSources{ListRepos: registry, OperatorRoot: root("/op\n"), StrictRepoMatch: true}, want: "/op"},
		{name: "mismatched label does not silently run in wrong operator root", label: "other", src: RepoSources{ListRepos: registry, OperatorRoot: root("/op"), StrictRepoMatch: true}, wantErr: true, wantReason: RepoMissingUnregistered},
		{name: "legacy non-strict fallback when repo missing", label: "other", src: RepoSources{ListRepos: registry, OperatorRoot: root("/op\n")}, want: "/op"},
		{name: "no label falls back", src: RepoSources{ListRepos: noRegistry, OperatorRoot: root("/op")}, want: "/op"},
		{name: "unknown label, no root", label: "other", src: RepoSources{ListRepos: registry, OperatorRoot: root("")}, wantErr: true, wantReason: RepoMissingUnregistered},
		{name: "nothing to go on", src: RepoSources{ListRepos: registry, OperatorRoot: root("")}, wantErr: true, wantReason: RepoMissingNoRepoConfigured},
		{
			name:  "auto-clones registered uncloned repo",
			label: "uncloned",
			src: RepoSources{
				ListRepos: registry,
				CloneRepo: func(_ context.Context, name string) (hop.CloneResult, error) {
					return hop.CloneResult{OK: true, Repo: hop.Repo{Name: name, Path: "/code/" + name, Cloned: true}}, nil
				},
				Host: "aws-01",
			},
			want: "/code/uncloned",
		},
		{
			name:  "dry-run skips auto-clone and reports repo_not_cloned",
			label: "uncloned",
			src: RepoSources{
				ListRepos: registry,
				CloneRepo: func(context.Context, string) (hop.CloneResult, error) {
					t.Fatal("DryRun must not invoke CloneRepo")
					return hop.CloneResult{}, nil
				},
				Host:   "aws-01",
				DryRun: true,
			},
			wantErr:    true,
			wantReason: RepoMissingNotCloned,
		},
		{
			name:  "clone auth error classified as clone_auth_failed",
			label: "uncloned",
			src: RepoSources{
				ListRepos: registry,
				CloneRepo: func(context.Context, string) (hop.CloneResult, error) {
					return hop.CloneResult{}, errors.New("Permission denied (publickey)")
				},
				Host: "aws-01",
			},
			wantErr:    true,
			wantReason: RepoMissingCloneAuthFailed,
		},
		{
			name:  "generic clone error classified as clone_failed",
			label: "uncloned",
			src: RepoSources{
				ListRepos: registry,
				CloneRepo: func(context.Context, string) (hop.CloneResult, error) {
					return hop.CloneResult{}, errors.New("repository not found")
				},
				Host: "aws-01",
			},
			wantErr:    true,
			wantReason: RepoMissingCloneFailed,
		},
		{
			name:  "hop missing reported cleanly",
			label: "payments",
			src: RepoSources{
				ListRepos: func(context.Context) (hop.ListResult, error) {
					return hop.ListResult{Status: hop.StatusMissing}, nil
				},
				Host: "aws-01",
			},
			wantErr:    true,
			wantReason: RepoMissingHopMissing,
		},
		{
			name:  "hop unconfigured reported cleanly",
			label: "payments",
			src: RepoSources{
				ListRepos: func(context.Context) (hop.ListResult, error) {
					return hop.ListResult{Status: hop.StatusUnconfigured}, nil
				},
				Host: "aws-01",
			},
			wantErr:    true,
			wantReason: RepoMissingHopUnconfigured,
		},
	}
	for _, tc := range tests {
		got, err := ResolveRepoRoot(context.Background(), tc.src, "ws", tc.label, tc.def)
		if got != tc.want || (err != nil) != tc.wantErr {
			t.Errorf("%s: got %q err=%v, want %q wantErr=%v", tc.name, got, err, tc.want, tc.wantErr)
			continue
		}
		if tc.wantReason != "" {
			var re *RepoResolutionError
			if !errors.As(err, &re) {
				t.Errorf("%s: expected *RepoResolutionError, got %T (%v)", tc.name, err, err)
				continue
			}
			if re.Reason != tc.wantReason {
				t.Errorf("%s: reason = %q, want %q", tc.name, re.Reason, tc.wantReason)
			}
		}
	}
}

func TestRepoMissingReasonParserAndRecoveryComment(t *testing.T) {
	for _, want := range []RepoMissingReason{
		RepoMissingHopMissing,
		RepoMissingHopUnconfigured,
		RepoMissingUnregistered,
		RepoMissingNotCloned,
		RepoMissingCloneAuthFailed,
		RepoMissingCloneFailed,
		RepoMissingNoRepoConfigured,
	} {
		got, err := ParseRepoMissingReason("  " + string(want) + " ")
		if err != nil || got != want {
			t.Fatalf("ParseRepoMissingReason(%q) = (%q, %v), want %q", want, got, err, want)
		}
	}
	if _, err := ParseRepoMissingReason("bogus"); err == nil {
		t.Fatal("expected error for unknown reason")
	}

	rErr := &RepoResolutionError{
		Reason:      RepoMissingCloneAuthFailed,
		RepoName:    "payments",
		Host:        "aws-01",
		Missing:     "git SSH/HTTPS credentials failed while cloning payments on aws-01",
		CanClone:    true,
		CloneURL:    "git@github.com:org/payments.git",
		Remediation: "Configure SSH keys or git credentials on aws-01 and run Clone & Retry.",
	}
	comment := FormatRepoRecoveryComment(rErr)
	iss := linear.Issue{
		Identifier: "SHL-9",
		Kind:       linear.KindBuild,
		Comments:   []linear.Comment{{ID: "c1", Body: comment}},
	}
	got := ExtractRepoRecovery(iss)
	if got == nil {
		t.Fatalf("ExtractRepoRecovery returned nil for comment:\n%s", comment)
	}
	if got.Reason != RepoMissingCloneAuthFailed || got.Repo != "payments" || got.Host != "aws-01" || !got.CanCloneByName || got.NeedsURL {
		t.Fatalf("unexpected extracted RepoRecoveryView: %+v", got)
	}
	g := planGraph("", iss)
	iss.CanonicalState = linear.StateInProgress
	g.Issues[0] = iss
	cards := ClearQueue(g)
	if len(cards) != 1 || cards[0].RepoRecovery == nil || cards[0].RepoRecovery.Reason != RepoMissingCloneAuthFailed {
		t.Fatalf("expected BlockerCard.RepoRecovery populated, got %+v", cards)
	}
}

func TestResolveRepoRoot_RedactsCredentialsAndGuardsEmptyClonePath(t *testing.T) {
	t.Run("redacts URL userinfo in CloneURL and error diagnostics", func(t *testing.T) {
		secretToken := "ghp_super_secret_token_12345"
		secretPass := "s3cr3tpass"
		_, err := ResolveRepoRoot(context.Background(), RepoSources{
			Host: "aws-01",
			ListRepos: func(context.Context) (hop.ListResult, error) {
				return hop.ListResult{
					Status: hop.StatusReady,
					Repos: []hop.Repo{
						{
							Name:   "private-repo",
							Path:   "",
							URL:    "https://x-access-token:" + secretToken + "@github.com/org/private-repo.git",
							Cloned: false,
						},
					},
				}, nil
			},
			CloneRepo: func(context.Context, string) (hop.CloneResult, error) {
				return hop.CloneResult{}, errors.New("fatal: Authentication failed for 'https://alice:" + secretPass + "@github.com/org/private-repo.git/'")
			},
		}, "ws", "private-repo", "")
		var re *RepoResolutionError
		if !errors.As(err, &re) {
			t.Fatalf("expected *RepoResolutionError, got %v", err)
		}
		if strings.Contains(re.Missing, secretPass) || strings.Contains(re.CloneURL, secretToken) || strings.Contains(re.Error(), secretPass) {
			t.Fatalf("credential leaked in RepoResolutionError: %+v", re)
		}
		comment := FormatRepoRecoveryComment(re)
		if strings.Contains(comment, secretPass) || strings.Contains(comment, secretToken) {
			t.Fatalf("credential leaked in formatted comment:\n%s", comment)
		}
		if RedactRepoCredentials("ssh://bob:secret@host/repo.git") != "ssh://redacted@host/repo.git" {
			t.Fatalf("unexpected ssh redaction: %q", RedactRepoCredentials("ssh://bob:secret@host/repo.git"))
		}
		if RedactRepoCredentials("ssh://git@github.com/org/repo.git") != "ssh://git@github.com/org/repo.git" {
			t.Fatalf("ssh git@ without password should be preserved")
		}
	})

	t.Run("empty clone path with nil error returns RepoMissingCloneFailed without <nil>", func(t *testing.T) {
		_, err := ResolveRepoRoot(context.Background(), RepoSources{
			Host: "aws-01",
			ListRepos: func(context.Context) (hop.ListResult, error) {
				return hop.ListResult{
					Status: hop.StatusReady,
					Repos:  []hop.Repo{{Name: "payments", Path: "", Cloned: false}},
				}, nil
			},
			CloneRepo: func(context.Context, string) (hop.CloneResult, error) {
				return hop.CloneResult{OK: true}, nil
			},
		}, "ws", "payments", "")
		var re *RepoResolutionError
		if !errors.As(err, &re) || re.Reason != RepoMissingCloneFailed || strings.Contains(re.Missing, "<nil>") {
			t.Fatalf("expected clean RepoMissingCloneFailed without <nil>, got %+v", err)
		}
	})
}
