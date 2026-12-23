package info

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (

	// UnknownID denotes an unknown / non-determinable host ID
	UnknownID = "UNKNOWN"

	fallbackIDFileName = "host.id"
	hostIDLen          = 16                // 128 bit in line with defaults of /etc/machine-id
	hostIDHexLen       = 2 * hostIDLen     // length of the hexadecimal representation of a host ID
	maxGenerateRetries = 3                 // attempts to generate a valid random host ID
	fallbackIDFileMode = fs.FileMode(0600) // permissions of a newly generated host.id
)

var (
	errInvalidHostID     = errors.New("not 32 lowercase hexadecimal characters or all zeros")
	errNoMachineIDSource = errors.New("no machine ID source available on this platform")
)

var runtimeID string

func init() {
	runtimeID = generateRuntimeID()
}

// GetHostID returns a system's unique identifier. It is the first valid ID read from the
// machine ID files of the platform or, if none holds a valid ID and fallbackPath is set,
// from (or newly generated in) <fallbackPath>/host.id. If no valid ID can be determined,
// UnknownID is returned, so the result is never empty
func GetHostID(fallbackPath string) string {
	if id, err := hostID(); err == nil {
		return id
	}

	// In case a fallback location was provided, attempt to read from or
	// generate a new host ID there
	if fallbackPath == "" {
		return UnknownID
	}

	id, err := fallbackHostID(fallbackPath)
	if err != nil {
		return UnknownID
	}

	return id
}

// RuntimeID returns the unique runtime ID of this binary
func RuntimeID() string {
	return runtimeID
}

// hostID returns the first valid ID found in machineIDPaths, skipping sources that are
// unreadable or hold an invalid ID
func hostID() (string, error) {
	if len(machineIDPaths) == 0 {
		return UnknownID, errNoMachineIDSource
	}

	errs := make([]error, 0, len(machineIDPaths))
	for _, path := range machineIDPaths {
		id, err := readHostIDFile(path)
		if err == nil {
			return id, nil
		}

		errs = append(errs, err)
	}

	return UnknownID, errors.Join(errs...)
}

func fallbackHostID(basePath string) (string, error) {

	// Ascertain that the provided directory exists
	if err := CheckDBExists(basePath); err != nil {
		return UnknownID, err
	}

	// Attempt to read the fallback ID. An existing but empty or invalid file is never
	// overwritten: the operator decides on the identity of the sensor
	fallbackIDPath := filepath.Join(basePath, fallbackIDFileName)

	id, err := readHostIDFile(fallbackIDPath)
	if err == nil {
		return id, nil
	}

	if !errors.Is(err, fs.ErrNotExist) {
		return UnknownID, err
	}

	// Fallback ID does not yet exist, generate it
	return createFallbackHostID(fallbackIDPath)
}

// createFallbackHostID generates a new host ID and stores it in a newly created file at path.
// If the file was created concurrently, it is read and validated instead of being overwritten
func createFallbackHostID(path string) (string, error) {
	newID, err := generateValidHostID()
	if err != nil {
		return UnknownID, fmt.Errorf("failed to generate new fallback host ID: %w", err)
	}

	if err := writeNewFile(path, newID); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return readHostIDFile(path)
		}

		return UnknownID, fmt.Errorf("failed to store new fallback host ID: %w", err)
	}

	return newID, nil
}

// writeNewFile writes data to path, failing with fs.ErrExist if the file already exists.
// A file that was created but could not be written completely is removed again
func writeNewFile(path, data string) error {
	f, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, fallbackIDFileMode)
	if err != nil {
		return err
	}

	_, writeErr := f.WriteString(data)

	closeErr := f.Close()
	if writeErr == nil && closeErr == nil {
		return nil
	}

	return errors.Join(writeErr, closeErr, os.Remove(path))
}

// readHostIDFile reads a host ID from path and validates it. The error names the
// path if the file is unreadable or holds an invalid ID
func readHostIDFile(path string) (string, error) {
	idData, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return UnknownID, err
	}

	id := sanitizeHostID(idData)
	if !isValidHostID(id) {
		return UnknownID, fmt.Errorf("invalid host ID in %s: %w", path, errInvalidHostID)
	}

	return id, nil
}

// isValidHostID reports whether id is in machine-id(5) format: exactly 32 lowercase
// hexadecimal characters, not all zeros
func isValidHostID(id string) bool {
	if len(id) != hostIDHexLen {
		return false
	}

	allZeros := true

	for i := 0; i < len(id); i++ {
		switch c := id[i]; {
		case c == '0':
		case (c >= '1' && c <= '9') || (c >= 'a' && c <= 'f'):
			allZeros = false
		default:
			return false
		}
	}

	return !allZeros
}

// generateValidHostID generates a random host ID that satisfies isValidHostID
func generateValidHostID() (string, error) {
	for range maxGenerateRetries {
		id, err := generateHostID()
		if err != nil {
			return "", err
		}

		if isValidHostID(id) {
			return id, nil
		}
	}

	return "", fmt.Errorf("no valid host ID generated in %d attempts", maxGenerateRetries)
}

func generateHostID() (string, error) {
	b := make([]byte, hostIDLen)
	n, err := rand.Read(b)
	if err != nil {
		return "", err
	}
	if n != hostIDLen {
		return "", fmt.Errorf("incorrect number of random bytes, want %d, have %d", hostIDLen, n)
	}

	return fmt.Sprintf("%x", b), nil
}

func sanitizeHostID(idData []byte) string {
	return strings.TrimRight(string(idData), "\n")
}

func generateRuntimeID() string {
	hash := sha256.Sum256([]byte(time.Now().UTC().String()))
	return fmt.Sprintf("%s_%x", GetHostID(""), hash)
}
