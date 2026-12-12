//go:build linux || darwin

// The economic monitor reads the wallet consent histories as the operator's
// monitor, with the operator secret (owner decision 53, 2026-12-12). The
// secret lives in a private file of the monitor's own, never in the policy.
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
const economicOperatorSecretMaximumBytes = 4096

// The secret in a regular file of the monitor's own, with one link and mode
// 0600 or narrower, read without following a link at its final name. Its one
// line, without the line break, is the secret.
func readEconomicOperatorSecret(path string) (string, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", fmt.Errorf("economic wallet operator secret is unavailable: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return "", err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 || stat.Size <= 0 || economicOperatorSecretMaximumBytes < stat.Size {
		return "", errors.New("economic wallet operator secret file custody or bound differs")
	}
	raw, err := io.ReadAll(io.LimitReader(file, economicOperatorSecretMaximumBytes+1))
	if err != nil {
		return "", err
	}
	secret := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if len(raw) > economicOperatorSecretMaximumBytes || secret == "" || strings.ContainsAny(secret, "\r\n") {
		return "", errors.New("economic wallet operator secret is not one line")
	}
	return secret, nil
}
