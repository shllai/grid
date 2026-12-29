package portpolicy

import "testing"

func TestCommittedValues(t *testing.T) {
	if DaemonDefault != 6133 {
		t.Errorf("DaemonDefault = %d, want 6133", DaemonDefault)
	}
	if Rig != (Block{Name: "rig", Start: 21000, End: 21299}) {
		t.Errorf("Rig = %+v, want {rig 21000 21299}", Rig)
	}
	if Sentinel != 21999 {
		t.Errorf("Sentinel = %d, want 21999", Sentinel)
	}
	if GHHooks != 21901 {
		t.Errorf("GHHooks = %d, want 21901", GHHooks)
	}
	if got := ActiveDaemonDefault(); got != 6133 {
		t.Errorf("ActiveDaemonDefault() = %d, want 6133", got)
	}
	if got := ActiveGHHooks(); got != 21901 {
		t.Errorf("ActiveGHHooks() = %d, want 21901", got)
	}
	if want := "rig 21000–21299, sentinel 21999, gh-hooks 21901"; Summary() != want {
		t.Errorf("Summary() = %q, want %q", Summary(), want)
	}
}

func TestGHHooksOutsideOtherBlocks(t *testing.T) {
	if Rig.Contains(GHHooks) {
		t.Errorf("gh-hooks port %d lies inside the rig block", GHHooks)
	}
	if GHHooks == Sentinel || GHHooks == DaemonDefault {
		t.Errorf("gh-hooks port %d collides with a default port", GHHooks)
	}
}

func TestRigBlockInvariant(t *testing.T) {
	if n := Rig.End - Rig.Start + 1; n%3 != 0 {
		t.Errorf("rig block size %d not divisible by 3", n)
	} else if triples := n / 3; triples != 100 {
		t.Errorf("rig triples = %d, want 100", triples)
	}
	if Rig.Contains(Sentinel) {
		t.Errorf("sentinel %d lies inside rig block", Sentinel)
	}
	if Rig.Contains(DaemonDefault) {
		t.Errorf("daemon default %d lies inside rig block", DaemonDefault)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"missing key":      "PORTPOLICY_DAEMON_DEFAULT=6133\n",
		"non-integer":      "PORTPOLICY_DAEMON_DEFAULT=abc\nPORTPOLICY_RIG_START=21000\nPORTPOLICY_RIG_END=21299\nPORTPOLICY_SENTINEL=21999\nPORTPOLICY_GH_HOOKS=21901\n",
		"not KEY=VALUE":    "PORTPOLICY_DAEMON_DEFAULT 6133\n",
		"missing gh-hooks": "PORTPOLICY_DAEMON_DEFAULT=6133\nPORTPOLICY_RIG_START=21000\nPORTPOLICY_RIG_END=21299\nPORTPOLICY_SENTINEL=21999\n",
	}
	for name, data := range cases {
		if _, err := parse(data); err == nil {
			t.Errorf("%s: parse succeeded, want error", name)
		}
	}
}

func TestCollisions(t *testing.T) {
	cases := []struct {
		name           string
		port           int
		codeServerPort int
		wantNames      []string
	}{
		{"default clean", DaemonDefault, DaemonDefault + 2, nil},
		{"port in rig", Rig.Start, Rig.Start + 2, []string{"rig"}},
		{"code-server reaches rig", Rig.Start - 2, Rig.Start, []string{"rig"}},
		{"sentinel hit", Sentinel, 0, []string{"sentinel"}},
		{"gh-hooks hit", GHHooks, GHHooks + 2, []string{"gh-hooks"}},
		{"both hit distinct blocks", Rig.End, Sentinel, []string{"rig", "sentinel"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Collisions(tc.port, tc.codeServerPort)
			if len(got) != len(tc.wantNames) {
				t.Fatalf("Collisions(%d, %d) = %v, want %v", tc.port, tc.codeServerPort, got, tc.wantNames)
			}
			for i, name := range tc.wantNames {
				if got[i].Name != name {
					t.Errorf("hit[%d].Name = %q, want %q", i, got[i].Name, name)
				}
			}
		})
	}
}
