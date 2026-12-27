package main

import (
	"fmt"

	"github.com/urfoundation/sn/v2026/amendment"
)

// capSafeHarborNowStatement is nowStatement's line for the cap safe harbor
// (settlement amendment version 5), which only a signed entry puts in force, so
// File.At does not answer for it.
func capSafeHarborNowStatement(file *amendment.File, entries []amendment.Entry, noID, current uint64) (string, error) {
	applies, err := file.CapSafeHarborAt(noID, current)
	if err != nil {
		return "", err
	}
	statement := "none applies yet."
	if applies != nil {
		statement = fmt.Sprintf("the entry from epoch %d applies.", applies.FromEpoch)
	}
	for i := range entries {
		entry := &entries[i]
		if entry.Kind() == amendment.KindCapSafeHarbor && entry.NoID == noID && entry.FromEpoch > current {
			statement += fmt.Sprintf(" The entry from epoch %d is next.", entry.FromEpoch)
			break
		}
	}
	return statement, nil
}
