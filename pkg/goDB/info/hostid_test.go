package info

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	testValidID  = "0123456789abcdef0123456789abcdef"
	testValidID2 = "fedcba9876543210fedcba9876543210"
	testValidID3 = "00000000000000000000000000000001"
)

// hostIDCases is the matrix of file contents applied to every host ID source
var hostIDCases = []struct {
	name    string
	content string
	want    string
	missing bool
	valid   bool
}{
	{name: "valid", content: testValidID, want: testValidID, valid: true},
	{name: "valid_single_non_zero_digit", content: testValidID3, want: testValidID3, valid: true},
	{name: "trailing_newline", content: testValidID + "\n", want: testValidID, valid: true},
	{name: "trailing_newlines", content: testValidID + "\n\n", want: testValidID, valid: true},
	{name: "empty", content: ""},
	{name: "newline_only", content: "\n"},
	{name: "uninitialized", content: "uninitialized\n"},
	{name: "wrong_length_short", content: testValidID[:31]},
	{name: "wrong_length_long", content: testValidID + "0"},
	{name: "non_hexadecimal", content: "0123456789abcdef0123456789abcdeg"},
	{name: "uppercase", content: "0123456789ABCDEF0123456789ABCDEF"},
	{name: "all_zeros", content: strings.Repeat("0", 32)},
	{name: "carriage_return", content: testValidID + "\r\n"},
	{name: "leading_whitespace", content: " " + testValidID[1:]},
	{name: "missing", missing: true},
}

// setMachineIDPaths replaces the machine ID sources for the duration of the test.
// Tests calling it must not run in parallel
func setMachineIDPaths(t *testing.T, paths ...string) {
	t.Helper()

	orig := machineIDPaths
	machineIDPaths = paths

	t.Cleanup(func() {
		machineIDPaths = orig
	})
}

// setLinkFile replaces the hard link operation for the duration of the test.
// Tests calling it must not run in parallel
func setLinkFile(t *testing.T, link func(oldname, newname string) error) {
	t.Helper()

	orig := linkFile
	linkFile = link

	t.Cleanup(func() {
		linkFile = orig
	})
}

func linkUnsupported(oldname, newname string) error {
	return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: errors.ErrUnsupported}
}

// requireOnlyHostID asserts that host.id is the only entry of dir, i.e. that no temporary
// file was left behind
func requireOnlyHostID(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, fallbackIDFileName, entries[0].Name())
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)

	return string(data)
}

func TestIsValidHostID(t *testing.T) {
	for _, c := range hostIDCases {
		if c.missing {
			continue
		}

		t.Run(c.name, func(t *testing.T) {
			id := sanitizeHostID([]byte(c.content))
			require.Equal(t, c.valid, isValidHostID(id))

			if c.valid {
				require.Equal(t, c.want, id)
			}
		})
	}
}

func TestGenerateValidHostID(t *testing.T) {
	for range 100 {
		id, err := generateValidHostID()
		require.NoError(t, err)
		require.True(t, isValidHostID(id), "generated ID %q is invalid", id)
	}
}

func TestMachineIDSources(t *testing.T) {
	sources := []string{"etc_machine_id", "dbus_machine_id"}

	for idx, source := range sources {
		for _, c := range hostIDCases {
			t.Run(source+"/"+c.name, func(t *testing.T) {
				dir := t.TempDir()
				paths := []string{filepath.Join(dir, "etc-machine-id"), filepath.Join(dir, "dbus-machine-id")}
				setMachineIDPaths(t, paths...)

				// Only the source under test exists, all others are missing
				if !c.missing {
					writeFile(t, paths[idx], c.content)
				}

				id, err := hostID()
				if c.valid {
					require.NoError(t, err)
					require.Equal(t, c.want, id)
					require.Equal(t, c.want, GetHostID(""))

					return
				}

				require.Error(t, err)
				require.Equal(t, UnknownID, id)
				require.Equal(t, UnknownID, GetHostID(""))

				if c.missing {
					require.ErrorIs(t, err, fs.ErrNotExist)
				} else {
					require.ErrorIs(t, err, errInvalidHostID)
					require.ErrorContains(t, err, paths[idx])
					require.Equal(t, c.content, readFile(t, paths[idx]))
				}
			})
		}
	}
}

func TestFallbackHostIDSource(t *testing.T) {
	for _, c := range hostIDCases {
		t.Run(c.name, func(t *testing.T) {
			setMachineIDPaths(t)

			dir := t.TempDir()
			path := filepath.Join(dir, fallbackIDFileName)

			if !c.missing {
				writeFile(t, path, c.content)
			}

			id, err := fallbackHostID(dir)

			switch {
			case c.valid:
				require.NoError(t, err)
				require.Equal(t, c.want, id)
				require.Equal(t, c.want, GetHostID(dir))
				require.Equal(t, c.content, readFile(t, path))
			case c.missing:
				require.NoError(t, err)
				require.True(t, isValidHostID(id), "generated ID %q is invalid", id)
				require.Equal(t, id, readFile(t, path))
				require.Equal(t, id, GetHostID(dir))
			default:
				require.ErrorIs(t, err, errInvalidHostID)
				require.ErrorContains(t, err, path)
				require.Equal(t, UnknownID, id)
				require.Equal(t, UnknownID, GetHostID(dir))
				require.Equal(t, c.content, readFile(t, path), "invalid host.id must not be modified")
			}
		})
	}
}

func TestHostIDFallThrough(t *testing.T) {
	tests := []struct {
		primary *string
		dbus    *string
		hostID  *string
		name    string
		want    string
	}{
		{
			name:    "valid_primary_wins",
			primary: new(testValidID), dbus: new(testValidID2), hostID: new(testValidID3),
			want: testValidID,
		},
		{
			name:    "invalid_primary_falls_through_to_dbus",
			primary: new("uninitialized\n"), dbus: new(testValidID2 + "\n"), hostID: new(testValidID3),
			want: testValidID2,
		},
		{
			name:    "empty_primary_falls_through_to_dbus",
			primary: new(""), dbus: new(testValidID2), hostID: new(testValidID3),
			want: testValidID2,
		},
		{
			name: "missing_primary_falls_through_to_dbus",
			dbus: new(testValidID2), hostID: new(testValidID3),
			want: testValidID2,
		},
		{
			name:    "invalid_primary_and_dbus_fall_through_to_host_id",
			primary: new(""), dbus: new("uninitialized"), hostID: new(testValidID3 + "\n"),
			want: testValidID3,
		},
		{
			name:   "missing_primary_and_dbus_fall_through_to_host_id",
			hostID: new(testValidID3),
			want:   testValidID3,
		},
		{
			name:    "invalid_everywhere_yields_unknown",
			primary: new(""), dbus: new("uninitialized"), hostID: new(strings.Repeat("0", 32)),
			want: UnknownID,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			primary, dbus := filepath.Join(dir, "etc-machine-id"), filepath.Join(dir, "dbus-machine-id")
			setMachineIDPaths(t, primary, dbus)

			for path, content := range map[string]*string{
				primary:                                tt.primary,
				dbus:                                   tt.dbus,
				filepath.Join(dir, fallbackIDFileName): tt.hostID,
			} {
				if content != nil {
					writeFile(t, path, *content)
				}
			}

			require.Equal(t, tt.want, GetHostID(dir))
		})
	}
}

func TestHostIDUnreadablePrimary(t *testing.T) {
	dir := t.TempDir()

	// Reading a directory fails for any user, including root
	primary, dbus := filepath.Join(dir, "etc-machine-id"), filepath.Join(dir, "dbus-machine-id")
	require.NoError(t, os.Mkdir(primary, 0700))
	writeFile(t, dbus, testValidID2+"\n")
	setMachineIDPaths(t, primary, dbus)

	_, err := readHostIDFile(primary)
	require.Error(t, err)
	require.NotErrorIs(t, err, fs.ErrNotExist)
	require.NotErrorIs(t, err, errInvalidHostID)

	require.Equal(t, testValidID2, GetHostID(dir))
	require.NoFileExists(t, filepath.Join(dir, fallbackIDFileName))
}

func TestHostIDGeneratedOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fallbackIDFileName)

	// Invalid machine IDs fall through to the (missing) host.id, which is generated
	setMachineIDPaths(t, filepath.Join(dir, "missing"), filepath.Join(dir, "invalid"))
	writeFile(t, filepath.Join(dir, "invalid"), "uninitialized\n")

	first := GetHostID(dir)
	require.True(t, isValidHostID(first), "generated ID %q is invalid", first)
	require.Equal(t, first, readFile(t, path))

	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, fallbackIDFileMode, info.Mode().Perm())

	second := GetHostID(dir)
	require.Equal(t, first, second)
	require.Equal(t, first, readFile(t, path))
}

func TestCreateFallbackHostIDExisting(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), fallbackIDFileName)
		writeFile(t, path, testValidID+"\n")

		id, err := createFallbackHostID(path)
		require.NoError(t, err)
		require.Equal(t, testValidID, id)
		require.Equal(t, testValidID+"\n", readFile(t, path))
	})

	t.Run("invalid", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), fallbackIDFileName)
		writeFile(t, path, "")

		id, err := createFallbackHostID(path)
		require.ErrorIs(t, err, errInvalidHostID)
		require.ErrorContains(t, err, path)
		require.Equal(t, UnknownID, id)
		require.Empty(t, readFile(t, path))
	})
}

// TestHostIDPublishedComplete verifies that host.id does not exist before its complete
// content can be linked to it
func TestHostIDPublishedComplete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fallbackIDFileName)

	var published string

	setLinkFile(t, func(oldname, newname string) error {
		require.Equal(t, path, newname)
		require.NoFileExists(t, newname)

		published = readFile(t, oldname)

		return os.Link(oldname, newname)
	})

	id, err := fallbackHostID(dir)
	require.NoError(t, err)
	require.True(t, isValidHostID(id), "generated ID %q is invalid", id)
	require.Equal(t, id, published)
	require.Equal(t, id, readFile(t, path))
	requireOnlyHostID(t, dir)
}

func TestHostIDWithoutHardLinks(t *testing.T) {
	setLinkFile(t, linkUnsupported)

	dir := t.TempDir()
	path := filepath.Join(dir, fallbackIDFileName)

	id, err := fallbackHostID(dir)
	require.NoError(t, err)
	require.True(t, isValidHostID(id), "generated ID %q is invalid", id)
	require.Equal(t, id, readFile(t, path))
	requireOnlyHostID(t, dir)

	// An existing file is not overwritten either
	writeFile(t, path, "")
	require.ErrorIs(t, publishNewFile(path, testValidID), fs.ErrExist)
	require.Empty(t, readFile(t, path))
	requireOnlyHostID(t, dir)
}

func TestHostIDConcurrentGeneration(t *testing.T) {
	const (
		numDirs    = 10
		numCallers = 8
	)

	tests := []struct {
		link   func(oldname, newname string) error
		lookup func(dir string) (string, error)
		name   string
	}{
		{name: "same_process", link: os.Link, lookup: fallbackHostID},
		{name: "same_process_without_hard_links", link: linkUnsupported, lookup: fallbackHostID},

		// Bypasses the process-wide lock, as separate processes sharing a DB path do
		{name: "separate_processes", link: os.Link, lookup: func(dir string) (string, error) {
			return readOrCreateHostID(filepath.Join(dir, fallbackIDFileName))
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setLinkFile(t, tt.link)

			for range numDirs {
				var (
					dir   = t.TempDir()
					ids   [numCallers]string
					errs  [numCallers]error
					start = make(chan struct{})
					wg    sync.WaitGroup
				)

				for i := range numCallers {
					wg.Go(func() {
						<-start

						ids[i], errs[i] = tt.lookup(dir)
					})
				}

				close(start)
				wg.Wait()

				want := readFile(t, filepath.Join(dir, fallbackIDFileName))
				require.True(t, isValidHostID(want), "generated ID %q is invalid", want)

				for i := range numCallers {
					require.NoError(t, errs[i])
					require.Equal(t, want, ids[i])
				}

				requireOnlyHostID(t, dir)
			}
		})
	}
}

func TestHostIDNoValidSource(t *testing.T) {
	dir := t.TempDir()
	invalid := filepath.Join(dir, "invalid")
	writeFile(t, invalid, "")

	t.Run("no_sources", func(t *testing.T) {
		setMachineIDPaths(t)

		id, err := hostID()
		require.ErrorIs(t, err, errNoMachineIDSource)
		require.Equal(t, UnknownID, id)
		require.Equal(t, UnknownID, GetHostID(""))
	})

	t.Run("invalid_sources_without_fallback", func(t *testing.T) {
		setMachineIDPaths(t, invalid, filepath.Join(dir, "missing"))
		require.Equal(t, UnknownID, GetHostID(""))
	})

	t.Run("invalid_sources_with_nonexistent_fallback_dir", func(t *testing.T) {
		setMachineIDPaths(t, invalid, filepath.Join(dir, "missing"))
		require.Equal(t, UnknownID, GetHostID(filepath.Join(dir, "nonexistent")))
	})
}
