//go:build !linux && !darwin

package main

import "errors"

// The custody checks of the operator secret file need a linux or darwin host.
func readEconomicOperatorSecret(string) (string, error) {
	return "", errors.New("economic wallet operator secret needs a linux or darwin host")
}
