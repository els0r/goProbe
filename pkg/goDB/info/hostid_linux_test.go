//go:build linux
// +build linux

package info

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

const writeFailureChildEnv = "GOPROBE_TEST_HOSTID_WRITE_FAILURE"

func TestDefaultMachineIDPaths(t *testing.T) {
	require.Equal(t, []string{"/etc/machine-id", "/var/lib/dbus/machine-id"}, machineIDPaths)
}

// TestHostIDWriteFailure verifies that a failed write leaves no file behind, so that the
// host ID can be generated once writing is possible again
func TestHostIDWriteFailure(t *testing.T) {
	if os.Getenv(writeFailureChildEnv) != "" {
		testHostIDWriteFailure(t)

		return
	}

	// The file size limit applies to the whole process, so run the test in a separate one
	exe, err := os.Executable()
	require.NoError(t, err)

	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestHostIDWriteFailure$", "-test.v") // #nosec G204

	cmd.Env = append(os.Environ(), writeFailureChildEnv+"=1")

	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "child output:\n%s", out)
	require.Contains(t, string(out), "--- PASS: TestHostIDWriteFailure")
}

func testHostIDWriteFailure(t *testing.T) {
	setMachineIDPaths(t)

	dir := t.TempDir()
	path := filepath.Join(dir, fallbackIDFileName)

	// Files can be created, but writing to them fails with EFBIG instead of raising SIGXFSZ
	signal.Ignore(syscall.SIGXFSZ)

	var orig syscall.Rlimit
	require.NoError(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &orig))
	require.NoError(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 0, Max: orig.Max}))

	id, err := fallbackHostID(dir)
	require.ErrorIs(t, err, syscall.EFBIG)
	require.ErrorContains(t, err, "failed to store new fallback host ID")
	require.Equal(t, UnknownID, id)
	require.Equal(t, UnknownID, GetHostID(dir))

	// The fallback for filesystems without hard links cleans up as well
	require.ErrorIs(t, createExclusive(path, testValidID), syscall.EFBIG)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)

	require.NoError(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &orig))

	first := GetHostID(dir)
	require.True(t, isValidHostID(first), "generated ID %q is invalid", first)
	require.Equal(t, first, GetHostID(dir))
	requireOnlyHostID(t, dir)
}
