package gmux

import (
	"errors"
	"fmt"
	"path/filepath"

	"grid/internal/apphome"
)

// SocketResolver resolves the host gmuxd Unix socket path.
type SocketResolver interface {
	SocketPath() (string, error)
}

// HostSocketResolver resolves the single host gmuxd socket at
// <apphome.StateDir()>/mux/gmux.sock.
type HostSocketResolver struct{}

// SocketPath returns <apphome.StateDir()>/mux/gmux.sock.
func (HostSocketResolver) SocketPath() (string, error) {
	stateDir, err := apphome.StateDir()
	if err != nil {
		return "", fmt.Errorf("gmux: resolve state dir: %w", err)
	}
	return filepath.Join(stateDir, "mux", "gmux.sock"), nil
}

// BaseDirSocketResolver resolves the host gmuxd socket under <BaseDir>/gmux.sock
// (used by isolated tests).
type BaseDirSocketResolver struct {
	BaseDir string
}

// SocketPath returns <BaseDir>/gmux.sock.
func (r BaseDirSocketResolver) SocketPath() (string, error) {
	if r.BaseDir == "" {
		return "", errors.New("gmux: BaseDirSocketResolver requires non-empty BaseDir")
	}
	return filepath.Join(r.BaseDir, "gmux.sock"), nil
}
