package gmux

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestHostAndBaseDirSocketResolvers(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	p, err := (HostSocketResolver{}).SocketPath()
	if err != nil {
		t.Fatalf("HostSocketResolver.SocketPath: %v", err)
	}
	if !strings.HasSuffix(p, filepath.Join("grid", "mux", "gmux.sock")) {
		t.Fatalf("unexpected HostSocketResolver path: %s", p)
	}

	base := filepath.Join(t.TempDir(), "mux")
	bp, err := (BaseDirSocketResolver{BaseDir: base}).SocketPath()
	if err != nil {
		t.Fatalf("BaseDirSocketResolver.SocketPath: %v", err)
	}
	if want := filepath.Join(base, "gmux.sock"); bp != want {
		t.Fatalf("BaseDirSocketResolver path = %q, want %q", bp, want)
	}

	if _, err := (BaseDirSocketResolver{}).SocketPath(); err == nil {
		t.Fatalf("expected error for empty BaseDir")
	}
}
