package provider

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
)

// keychainMu runs Keychain reads one at a time so two providers don't prompt together.
var keychainMu sync.Mutex

func homeJoin(parts ...string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(append([]string{home}, parts...)...)
}

// readKeychain reads one generic password. account may be empty.
// The bytes are the secret; callers must not log them.
func readKeychain(ctx context.Context, service, account string) ([]byte, error) {
	if runtime.GOOS != "darwin" {
		return nil, errNoCreds
	}
	keychainMu.Lock()
	defer keychainMu.Unlock()
	args := []string{"find-generic-password", "-s", service}
	if account != "" {
		args = append(args, "-a", account)
	}
	args = append(args, "-w")
	cmd := exec.CommandContext(ctx, "security", args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return bytes.TrimRight(out, "\r\n"), nil
}
