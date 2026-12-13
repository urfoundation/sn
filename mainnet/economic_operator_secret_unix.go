//go:build linux || darwin

// The operator's own tools read as its monitor, with the operator secret: the
// economic monitor, for the wallet consent histories (owner decision 53,
// 2026-12-12) and the attempt objects (decisions 51 and 55). The secret lives
// in a private file of the reader's own, never in a policy.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// The operator secret file is small: one line.
const operatorSecretFileMaximumBytes = 4096

// The secret in a regular file of the monitor's own, with one link and mode
// 0600 or narrower, read without following a link at its final name. Its one
// line, without the line break, is the secret.
func readOperatorSecretFile(path string) (string, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", fmt.Errorf("operator secret is unavailable: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return "", err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 || stat.Size <= 0 || operatorSecretFileMaximumBytes < stat.Size {
		return "", errors.New("operator secret file custody or bound differs")
	}
	raw, err := io.ReadAll(io.LimitReader(file, operatorSecretFileMaximumBytes+1))
	if err != nil {
		return "", err
	}
	secret := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if len(raw) > operatorSecretFileMaximumBytes || secret == "" || strings.ContainsAny(secret, "\r\n") {
		return "", errors.New("operator secret is not one line")
	}
	return secret, nil
}
