//go:build linux || darwin

// A root's inventory streams, one JSON line per directory or file, so a home's
// census is bounded by settings, not by memory or one document: a long-running
// home holds tens of thousands of entries and gains dozens every native epoch.
// Entries come depth first with sorted siblings, a parent before its children,
// so the tree, the bounds and the custody policy are all checked in one pass
// that keeps only the path to the current entry. The first line is a header;
// backup.json pins the whole file's SHA-256, its entry count and its bytes.
//
// Custody attributes are recorded with their exact bytes. The policy is fixed:
// the root's generation is never recorded (a restore makes a new one), the
// preparation anchor on a root is superseded by the restored declaration,
// ledger checkpoints are rebound, and snapshot heads, which only the mainnet
// tooling writes and the validator never reads, are kept in the backup and not
// restored. Any other custody is refused when the backup is taken.
package validator

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/urnetwork/connect/v2026/durablesys"
	"github.com/urnetwork/connect/v2026/durablevolume"
	"golang.org/x/sys/unix"
)

const (
	validatorRestoreInventorySchema = "urnetwork-validator-restore-inventory-v1"
	// Custody attribute values have connect's registry bound.
	validatorRestoreAttributeMaximumBytes = 4096
	// One line: a path, its metadata and its few attributes.
	validatorRestoreInventoryLineMaximumBytes = 1024 * 1024
	validatorRestoreAttributePrefix           = "user.urnetwork."
	validatorRestoreSnapshotAttributePrefix   = "user.urnetwork.snapshot."
	validatorRestoreSegmentDirectory          = "intent-segments"
	validatorRestoreIntentsName               = "steering-intents.json"
)

// The first line of a root's inventory: the root as the old declaration
// declared it, and the device its entries were read on.
type validatorRestoreInventoryHeader struct {
	Schema      string                      `json:"schema"`
	Declaration durablevolume.Reference     `json:"declaration"`
	Root        durablevolume.StateRootSpec `json:"root"`
	Device      uint64                      `json:"device"`
}

// One directory or file of a root, relative to it; the root itself is "".
// Inode is the original one, which ledger checkpoints name.
type validatorRestoreEntry struct {
	Path       string                             `json:"path"`
	Kind       string                             `json:"kind"`
	Mode       uint32                             `json:"mode"`
	Size       uint64                             `json:"size"`
	Sha256     string                             `json:"sha256,omitempty"`
	Inode      uint64                             `json:"inode"`
	Attributes []durablevolume.InventoryAttribute `json:"attributes,omitempty"`
}

// A custody attribute kept in the backup that a restore does not write.
type validatorRestoreCustody struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Sha256 string `json:"sha256"`
}

type validatorRestoreScanLevel struct {
	path string
	last string
}

// One root's census as it streams. It keeps the path to the current entry,
// the totals, and only what the rest of a restore reads: intent files and
// segments, the configuration if it lives here, and each ledger's members.
type validatorRestoreRootScan struct {
	settings   *validatorRestoreSettings
	root       string
	device     uint64
	config     string
	hasConfig  bool
	levels     []validatorRestoreScanLevel
	entries    uint64
	bytes      uint64
	intents    map[string]validatorRestoreEntry
	segments   map[string]validatorRestoreEntry
	configFile *validatorRestoreEntry
	// Ledger directories by their relative path, with their members.
	ledgers    map[string][]validatorRestoreEntry
	unrestored []validatorRestoreCustody
}

func newValidatorRestoreRootScan(root, configPath string, settings *validatorRestoreSettings) *validatorRestoreRootScan {
	self := &validatorRestoreRootScan{settings: settings, root: root, intents: map[string]validatorRestoreEntry{},
		segments: map[string]validatorRestoreEntry{}, ledgers: map[string][]validatorRestoreEntry{}}
	if validatorRestoreWithin(root, configPath) && configPath != root {
		self.config, _ = filepath.Rel(root, configPath)
		self.hasConfig = true
	}
	return self
}

// The ledger directory an entry belongs to, if it is one of its members.
func (self *validatorRestoreRootScan) ledgerOf(path string) (string, bool) {
	for ledger := range self.ledgers {
		relative := path
		if ledger != "" {
			if !strings.HasPrefix(path, ledger+string(filepath.Separator)) {
				continue
			}
			relative = strings.TrimPrefix(path, ledger+string(filepath.Separator))
		}
		parts := strings.SplitN(relative, string(filepath.Separator), 2)
		if parts[0] == attemptLedgerStoreName || len(parts) == 1 && (strings.HasPrefix(relative, "attempt-ledger") || strings.HasPrefix(relative, "provider-attempt-request")) {
			return ledger, true
		}
	}
	return "", false
}

// Checks one entry in stream order and keeps what the restore reads.
func (self *validatorRestoreRootScan) admit(entry validatorRestoreEntry) error {
	if self.entries == 0 {
		if entry.Path != "" || entry.Kind != "directory" {
			return errors.New("inventory does not begin with its root")
		}
		self.levels = []validatorRestoreScanLevel{{}}
	} else {
		if entry.Path == "" || filepath.IsAbs(entry.Path) || filepath.Clean(entry.Path) != entry.Path || strings.HasPrefix(entry.Path, "..") || strings.ContainsAny(entry.Path, "\x00\n\r") {
			return fmt.Errorf("inventory path %q is not canonical", entry.Path)
		}
		parent := filepath.Dir(entry.Path)
		if parent == "." {
			parent = ""
		}
		for len(self.levels) != 0 && self.levels[len(self.levels)-1].path != parent {
			self.levels = self.levels[:len(self.levels)-1]
		}
		if len(self.levels) == 0 {
			return fmt.Errorf("inventory entry %s does not follow its directory", entry.Path)
		}
		level := &self.levels[len(self.levels)-1]
		name := filepath.Base(entry.Path)
		if name <= level.last {
			return fmt.Errorf("inventory entry %s is repeated or out of order", entry.Path)
		}
		level.last = name
		if uint64(len(strings.Split(entry.Path, string(filepath.Separator)))) > self.settings.MaxDepth {
			return fmt.Errorf("%s is deeper than the restore's bound of %d", filepath.Join(self.root, entry.Path), self.settings.MaxDepth)
		}
	}
	self.entries++
	if self.entries > self.settings.MaxEntries {
		return fmt.Errorf("root %s holds more than %d entries, the restore's bound; raise MaxEntries in its settings", self.root, self.settings.MaxEntries)
	}
	switch entry.Kind {
	case "directory":
		if entry.Size != 0 || entry.Sha256 != "" {
			return fmt.Errorf("inventory directory %s has contents", entry.Path)
		}
		self.levels = append(self.levels, validatorRestoreScanLevel{path: entry.Path})
	case "file":
		if _, err := parseReleaseContentHash(entry.Sha256); err != nil {
			return fmt.Errorf("inventory file %s: %w", entry.Path, err)
		}
		if entry.Size > self.settings.MaxBytes-self.bytes {
			return fmt.Errorf("root %s holds more than %d bytes, the restore's bound", self.root, self.settings.MaxBytes)
		}
		self.bytes += entry.Size
	default:
		return fmt.Errorf("inventory entry %s is neither a directory nor a file", entry.Path)
	}
	if entry.Mode > 0o7777 || entry.Inode == 0 {
		return fmt.Errorf("inventory entry %s has no mode or original inode", entry.Path)
	}
	ledger := false
	for index, attribute := range entry.Attributes {
		if index > 0 && entry.Attributes[index-1].Name >= attribute.Name || !strings.HasPrefix(attribute.Name, validatorRestoreAttributePrefix) ||
			len(attribute.Value) > validatorRestoreAttributeMaximumBytes || validatorRestoreDigest(attribute.Value) != attribute.Sha256 {
			return fmt.Errorf("inventory entry %s has malformed custody", entry.Path)
		}
		switch {
		case attribute.Name == durablevolume.PreparationAttribute && entry.Path == "":
		case attribute.Name == attemptLedgerCustodyAttribute && entry.Kind == "directory":
			ledger = true
		case strings.HasPrefix(attribute.Name, validatorRestoreSnapshotAttributePrefix):
			suffix := strings.TrimPrefix(attribute.Name, validatorRestoreSnapshotAttributePrefix)
			if raw, err := hex.DecodeString(suffix); err != nil || len(raw) != sha256.Size || hex.EncodeToString(raw) != suffix {
				return fmt.Errorf("%s carries malformed custody %s", filepath.Join(self.root, entry.Path), attribute.Name)
			}
			self.unrestored = append(self.unrestored, validatorRestoreCustody{Path: filepath.Join(self.root, entry.Path), Name: attribute.Name, Sha256: attribute.Sha256})
		default:
			return fmt.Errorf("%s carries %s, custody this restore cannot rebind", filepath.Join(self.root, entry.Path), attribute.Name)
		}
	}
	if ledger {
		self.ledgers[entry.Path] = []validatorRestoreEntry{entry}
	} else if owner, member := self.ledgerOf(entry.Path); member {
		self.ledgers[owner] = append(self.ledgers[owner], entry)
	}
	if entry.Kind == "file" {
		if filepath.Base(entry.Path) == validatorRestoreIntentsName {
			self.intents[entry.Path] = entry
		}
		if filepath.Base(filepath.Dir(entry.Path)) == validatorRestoreSegmentDirectory {
			self.segments[entry.Path] = entry
		}
		if self.hasConfig && entry.Path == self.config {
			copied := entry
			self.configFile = &copied
		}
	}
	return nil
}

// The ledger restore's view of one ledger directory: the directory as its
// root and its own members only, in path order, with original identities.
func (self *validatorRestoreRootScan) ledgerReport(relative string) (durablevolume.Inventory, error) {
	members, found := self.ledgers[relative]
	if !found || len(members) == 0 {
		return durablevolume.Inventory{}, fmt.Errorf("%s holds no ledger custody", filepath.Join(self.root, relative))
	}
	device := durablevolume.Device{Major: unix.Major(self.device), Minor: unix.Minor(self.device)}
	report := durablevolume.Inventory{Schema: durablevolume.PhysicalInventorySchema, PhysicalRoot: durablevolume.PhysicalRoot{Device: device, Inode: members[0].Inode}}
	for _, member := range members {
		path := member.Path
		if relative != "" {
			path = strings.TrimPrefix(strings.TrimPrefix(path, relative), string(filepath.Separator))
		}
		report.Entries = append(report.Entries, durablevolume.InventoryEntry{Physical: &durablevolume.PhysicalRoot{Device: device, Inode: member.Inode},
			Path: path, Kind: member.Kind, Mode: member.Mode, Size: member.Size, Sha256: member.Sha256, OwnerAttributes: member.Attributes})
	}
	sort.Slice(report.Entries, func(i, j int) bool { return report.Entries[i].Path < report.Entries[j].Path })
	return report, nil
}

// The custody checkpoint the ledger directory's entry records.
func (self *validatorRestoreRootScan) ledgerCheckpoint(relative string) ([]byte, error) {
	members, found := self.ledgers[relative]
	if !found || len(members) == 0 {
		return nil, fmt.Errorf("%s holds no ledger custody", filepath.Join(self.root, relative))
	}
	for _, attribute := range members[0].Attributes {
		if attribute.Name == attemptLedgerCustodyAttribute {
			return attribute.Value, nil
		}
	}
	return nil, fmt.Errorf("%s holds no ledger custody", filepath.Join(self.root, relative))
}

// The custody attributes of an open descriptor, by name, with exact bytes. The
// root's generation is left out: a restore always makes a new one.
func readValidatorRestoreAttributes(file *os.File, root bool) ([]durablevolume.InventoryAttribute, error) {
	buffer := make([]byte, 64*1024)
	count, err := durablesys.ListAttributes(int(file.Fd()), buffer)
	if err != nil {
		return nil, fmt.Errorf("%s attributes: %w", file.Name(), err)
	}
	if count <= 0 {
		return nil, nil
	}
	names := strings.Split(strings.TrimSuffix(string(buffer[:count]), "\x00"), "\x00")
	sort.Strings(names)
	attributes := []durablevolume.InventoryAttribute{}
	for _, name := range names {
		if !strings.HasPrefix(name, validatorRestoreAttributePrefix) || root && name == durablevolume.RootGenerationAttribute {
			continue
		}
		value := make([]byte, validatorRestoreAttributeMaximumBytes+1)
		n, err := durablesys.GetAttribute(int(file.Fd()), name, value)
		if err != nil {
			return nil, fmt.Errorf("%s attribute %s: %w", file.Name(), name, err)
		}
		if n < 0 || n > validatorRestoreAttributeMaximumBytes {
			return nil, fmt.Errorf("%s attribute %s exceeds its bound", file.Name(), name)
		}
		attributes = append(attributes, durablevolume.InventoryAttribute{Name: name, Value: slices.Clone(value[:n]), Sha256: validatorRestoreDigest(value[:n])})
	}
	return attributes, nil
}

// Walks a root held under its exclusive lease, depth first with sorted
// siblings, and hands each entry to visit with its open descriptor; observed
// learns the root's device first. Only directories and single-link regular
// files on the root's device are admitted; anything else is refused rather
// than left out.
func walkValidatorRestoreRoot(root string, visit func(validatorRestoreEntry, *os.File) error, observed func(uint64)) (uint64, error) {
	var rootStat unix.Stat_t
	if err := unix.Lstat(root, &rootStat); err != nil {
		return 0, err
	}
	device := durablesys.StatDevice(&rootStat)
	observed(device)
	var walk func(string) error
	walk = func(relative string) (resultErr error) {
		path := filepath.Join(root, relative)
		file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
		var stat unix.Stat_t
		if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
			return err
		}
		if durablesys.StatDevice(&stat) != device {
			return fmt.Errorf("%s is on another filesystem than its root", path)
		}
		entry := validatorRestoreEntry{Path: relative, Mode: uint32(stat.Mode) & 0o7777, Inode: uint64(stat.Ino)}
		if entry.Attributes, err = readValidatorRestoreAttributes(file, relative == ""); err != nil {
			return err
		}
		switch stat.Mode & syscall.S_IFMT {
		case syscall.S_IFDIR:
			entry.Kind = "directory"
			if err := visit(entry, file); err != nil {
				return err
			}
			names, err := file.Readdirnames(-1)
			if err != nil {
				return err
			}
			sort.Strings(names)
			for _, name := range names {
				if err := walk(filepath.Join(relative, name)); err != nil {
					return err
				}
			}
			return nil
		case syscall.S_IFREG:
			if stat.Nlink != 1 {
				return fmt.Errorf("%s has %d links; a home's files have one", path, stat.Nlink)
			}
			entry.Kind, entry.Size = "file", uint64(stat.Size)
			return visit(entry, file)
		default:
			return fmt.Errorf("%s is neither a directory nor a regular file", path)
		}
	}
	return device, walk("")
}

// Streams an inventory: the whole file's SHA-256 against its pin, the header,
// and each entry through the scan and then to visit. The file must end with
// the last entry; the totals are the caller's to compare.
func readValidatorRestoreInventory(path, digest string, scan *validatorRestoreRootScan, visit func(validatorRestoreEntry) error) (header validatorRestoreInventoryHeader, resultErr error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return header, err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	hash := sha256.New()
	scanner := bufio.NewScanner(io.TeeReader(file, hash))
	scanner.Buffer(make([]byte, 64*1024), validatorRestoreInventoryLineMaximumBytes)
	decode := func(line []byte, value any) error {
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(value); err != nil {
			return err
		}
		canonical, err := json.Marshal(value)
		if err != nil || !bytes.Equal(canonical, line) {
			return errors.Join(errors.New("inventory line is not canonical"), err)
		}
		return nil
	}
	first := true
	for scanner.Scan() {
		if first {
			if err := decode(scanner.Bytes(), &header); err != nil {
				return header, fmt.Errorf("inventory header: %w", err)
			}
			if header.Schema != validatorRestoreInventorySchema || header.Root.Path != scan.root {
				return header, errors.New("inventory header names another schema or root")
			}
			scan.device = header.Device
			first = false
			continue
		}
		var entry validatorRestoreEntry
		if err := decode(scanner.Bytes(), &entry); err != nil {
			return header, fmt.Errorf("inventory entry: %w", err)
		}
		if err := scan.admit(entry); err != nil {
			return header, err
		}
		if err := visit(entry); err != nil {
			return header, err
		}
	}
	if err := scanner.Err(); err != nil {
		return header, err
	}
	if first {
		return header, errors.New("inventory is empty")
	}
	if "sha256:"+hex.EncodeToString(hash.Sum(nil)) != digest {
		return header, errors.New("inventory differs from its pin in backup.json")
	}
	return header, nil
}

// Writes inventory lines through one hash.
type validatorRestoreInventoryWriter struct {
	file   *os.File
	buffer *bufio.Writer
	hash   hash.Hash
}

func newValidatorRestoreInventoryWriter(path string) (*validatorRestoreInventoryWriter, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	self := &validatorRestoreInventoryWriter{file: file, hash: sha256.New()}
	self.buffer = bufio.NewWriterSize(io.MultiWriter(file, self.hash), 256*1024)
	return self, nil
}

func (self *validatorRestoreInventoryWriter) write(value any) error {
	line, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(line) >= validatorRestoreInventoryLineMaximumBytes {
		return errors.New("inventory line exceeds its bound")
	}
	_, err = self.buffer.Write(append(line, '\n'))
	return err
}

// Flushes, syncs and closes; returns the file's SHA-256.
func (self *validatorRestoreInventoryWriter) finish() (string, error) {
	err := errors.Join(self.buffer.Flush(), self.file.Sync(), self.file.Close())
	return "sha256:" + hex.EncodeToString(self.hash.Sum(nil)), err
}
