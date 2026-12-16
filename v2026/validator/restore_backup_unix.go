//go:build linux || darwin

// The backup is taken from a stopped home. Snapshot access takes every declared
// root's lease exclusively, which a running validator's shared lease refuses,
// so a file-level copy can be exactly one state: each root is walked, hashed
// and copied under the same leases. A hot copy is never accepted; LevelDB
// files and the intent file's pins are only consistent at rest.
//
// A backup directory holds backup.json, declaration.json and, for each root N,
// roots/N.inventory.jsonl and roots/N/ with every file. backup.json pins the
// inventories, which pin every byte, so SHA-256 alone checks a copy. Reading
// one back checks everything a restore relies on: strict documents, the
// streamed census, every file's bytes, the custody policy, and the state head
// derived again.
package validator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/urfoundation/sn/v2026/internal/durablepath"
	"github.com/urnetwork/connect/v2026/durablevolume"
)

const (
	validatorRestoreBackupName      = "backup.json"
	validatorRestoreDeclarationName = "declaration.json"
	validatorRestoreRootsName       = "roots"
)

// A backup as read back: its pin, documents, the old declaration, each root's
// streamed census, and the configuration decoded from its pinned bytes. That
// decode reads no other file, because the configuration's own approval and
// evidence files may live inside the roots being restored.
type validatorRestoreBackupView struct {
	directory   string
	reference   durablevolume.Reference
	backup      validatorRestoreBackup
	declaration durablevolume.Config
	scans       []*validatorRestoreRootScan
	cfg         *ReleaseConfig
	signer      [32]byte
	settings    *validatorRestoreSettings
}

func validatorRestoreRootDirectory(directory string, index int) string {
	return filepath.Join(directory, validatorRestoreRootsName, strconv.Itoa(index))
}

func validatorRestoreInventoryPath(directory string, index int) string {
	return validatorRestoreRootDirectory(directory, index) + ".inventory.jsonl"
}

// Writes a new private file with exactly these bytes and syncs it.
func writeValidatorRestoreFile(path string, raw []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	n, err := file.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	return errors.Join(err, file.Chmod(mode), file.Sync(), file.Close())
}

// Copies exactly size bytes from an open source into a new file, hashing what
// it writes. Returns the copy's SHA-256.
func copyValidatorRestoreBytes(input io.Reader, target string, size uint64, mode os.FileMode) (string, error) {
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(output, hash), io.LimitReader(input, int64(size)+1))
	if err == nil && (written < 0 || uint64(written) != size) {
		err = fmt.Errorf("%s changed size while it was copied", target)
	}
	if err := errors.Join(err, output.Chmod(mode), output.Sync(), output.Close()); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

// Copies one backed-up file and refuses bytes that differ from its entry.
func copyValidatorRestoreFile(source, target string, entry validatorRestoreEntry, mode os.FileMode) (resultErr error) {
	input, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, input.Close()) }()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || uint64(info.Size()) != entry.Size {
		return fmt.Errorf("backup member %s is not a regular file of %d bytes", source, entry.Size)
	}
	digest, err := copyValidatorRestoreBytes(input, target, entry.Size, mode)
	if err != nil {
		return err
	}
	if digest != entry.Sha256 {
		return fmt.Errorf("backup member %s differs from its inventory", source)
	}
	return nil
}

// One backed-up file's bytes, checked against its entry.
func readValidatorRestoreBackupFile(base string, entry validatorRestoreEntry) ([]byte, error) {
	if entry.Kind != "file" || entry.Size > validatorRestoreDocumentMaximumBytes*16 {
		return nil, fmt.Errorf("backup member %s is not a bounded file", entry.Path)
	}
	file, err := os.OpenFile(filepath.Join(base, entry.Path), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, int64(entry.Size)+1))
	if err != nil {
		return nil, err
	}
	if uint64(len(raw)) != entry.Size || validatorRestoreDigest(raw) != entry.Sha256 {
		return nil, fmt.Errorf("backup member %s differs from its inventory", entry.Path)
	}
	return raw, nil
}

// Checks a backed-up file without holding it in memory.
func checkValidatorRestoreBackupFile(path string, entry validatorRestoreEntry) (resultErr error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || uint64(info.Size()) != entry.Size {
		return fmt.Errorf("backup member %s is not a regular file of %d bytes", path, entry.Size)
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, io.LimitReader(file, int64(entry.Size)+1)); err != nil {
		return err
	}
	if "sha256:"+hex.EncodeToString(hash.Sum(nil)) != entry.Sha256 {
		return fmt.Errorf("backup member %s differs from its inventory", path)
	}
	return nil
}

// The declared root, and the path inside it, that hold an absolute path.
func validatorRestoreRootOf(roots []durablevolume.StateRootSpec, path string) (int, string, error) {
	for index, root := range roots {
		if validatorRestoreWithin(root.Path, path) {
			relative, err := filepath.Rel(root.Path, path)
			if err != nil {
				return 0, "", err
			}
			if relative == "." {
				relative = ""
			}
			return index, relative, nil
		}
	}
	return 0, "", fmt.Errorf("%s is in no declared root", path)
}

// Decodes one ledger's custody checkpoint and checks it belongs to this
// configuration's operator.
func validatorRestoreLedgerCheckpoint(cfg *ReleaseConfig, operator OperatorConfig, raw []byte) (attemptLedgerCustodyCheckpoint, error) {
	var checkpoint attemptLedgerCustodyCheckpoint
	if err := attemptStoreDecode(raw, &checkpoint); err != nil {
		return checkpoint, fmt.Errorf("ledger %s custody: %w", operator.StateDir, err)
	}
	identity := checkpoint.Identity
	if checkpoint.Schema != attemptLedgerCustodySchema || identity.DeploymentID != cfg.DeploymentID || identity.ChainID != cfg.ChainID ||
		!strings.EqualFold(identity.GenesisHash, cfg.GenesisHash) || identity.Netuid != cfg.Netuid || identity.ValidatorID != cfg.ValidatorID ||
		identity.NoID != operator.NoID || checkpoint.Coordinator != strings.ToLower(cfg.Coordinator) {
		return checkpoint, fmt.Errorf("ledger %s custody belongs to another validator, operator or coordinator", operator.StateDir)
	}
	return checkpoint, nil
}

// Each operator's ledger: its root's scan, its path there and its checkpoint.
func (self *validatorRestoreBackupView) ledger(operator OperatorConfig) (*validatorRestoreRootScan, string, attemptLedgerCustodyCheckpoint, error) {
	roots := self.declaration.Volumes[0].StateRoots
	index, relative, err := validatorRestoreRootOf(roots, operator.StateDir)
	if err != nil {
		return nil, "", attemptLedgerCustodyCheckpoint{}, err
	}
	scan := self.scans[index]
	raw, err := scan.ledgerCheckpoint(relative)
	if err != nil {
		return nil, "", attemptLedgerCustodyCheckpoint{}, err
	}
	checkpoint, err := validatorRestoreLedgerCheckpoint(self.cfg, operator, raw)
	return scan, relative, checkpoint, err
}

// Derives the state head from the scans and the backed-up bytes, and checks
// that every ledger checkpoint belongs to a configured operator.
func validatorRestoreHeadOf(ctx context.Context, cfg *ReleaseConfig, roots []durablevolume.StateRootSpec, scans []*validatorRestoreRootScan, read func(int, validatorRestoreEntry) ([]byte, error)) (validatorRestoreHead, []validatorRestoreCustody, error) {
	head := validatorRestoreHead{Segments: []validatorRestoreFile{}, Ledgers: []validatorRestoreLedger{}}
	unrestored := []validatorRestoreCustody{}
	for _, scan := range scans {
		unrestored = append(unrestored, scan.unrestored...)
	}
	index, relative, err := validatorRestoreRootOf(roots, cfg.StateDir)
	if err != nil {
		return head, nil, err
	}
	if intents, present := scans[index].intents[filepath.Join(relative, validatorRestoreIntentsName)]; present {
		encoded, err := read(index, intents)
		if err != nil {
			return head, nil, err
		}
		file, err := decodeSteeringIntentFileV2(ctx, encoded, cfg.EvidenceV2.Bounds.IntentFileLimit())
		if err != nil {
			return head, nil, fmt.Errorf("backup intent history: %w", err)
		}
		head.Intents = &validatorRestoreFile{Path: filepath.Join(cfg.StateDir, validatorRestoreIntentsName), Bytes: intents.Size, Sha256: intents.Sha256}
		for _, pin := range file.Segments {
			name := filepath.FromSlash(steeringIntentSegmentName(pin.SHA256))
			segment, found := scans[index].segments[filepath.Join(relative, name)]
			if !found || segment.Size != pin.Bytes || segment.Sha256 != pin.SHA256 {
				return head, nil, fmt.Errorf("backup intent segment %s is missing or differs from its pin", name)
			}
			head.Segments = append(head.Segments, validatorRestoreFile{Path: filepath.Join(cfg.StateDir, name), Bytes: segment.Size, Sha256: segment.Sha256})
		}
		if current := file.Current; current != nil {
			if current.Status != "finalized" && current.Status != "applied" {
				return head, nil, fmt.Errorf("backup's current intent at native epoch %d is %q: export only after an intent is finalized or applied", current.SubnetEpoch, current.Status)
			}
			if current.Prepared == nil || current.Prepared.SourceCommitment == nil || current.FinalizedBlock == 0 {
				return head, nil, fmt.Errorf("backup's decided intent at native epoch %d has no finalized source commitment", current.SubnetEpoch)
			}
			head.Current = &validatorRestoreIntent{NativeEpoch: current.SubnetEpoch, Status: current.Status, MeasurementArtifactHash: current.MeasurementArtifactHash,
				SourceCommitmentHash: current.Prepared.SourceCommitment.Hash, FinalizedBlock: current.FinalizedBlock}
		}
	}
	ledgerKVs := map[string]bool{}
	for _, operator := range cfg.Operators {
		index, relative, err := validatorRestoreRootOf(roots, operator.StateDir)
		if err != nil {
			return head, nil, err
		}
		raw, err := scans[index].ledgerCheckpoint(relative)
		if err != nil {
			return head, nil, err
		}
		checkpoint, err := validatorRestoreLedgerCheckpoint(cfg, operator, raw)
		if err != nil {
			return head, nil, err
		}
		ledgerKVs[filepath.Join(roots[index].Path, relative)] = true
		head.Ledgers = append(head.Ledgers, validatorRestoreLedger{NoId: operator.NoID, Directory: operator.StateDir, Committed: checkpoint.Committed, Pending: checkpoint.Pending != nil})
	}
	for index, scan := range scans {
		for relative := range scan.ledgers {
			if !ledgerKVs[filepath.Join(roots[index].Path, relative)] {
				return head, nil, fmt.Errorf("%s carries %s, but no configured operator's ledger is there", filepath.Join(roots[index].Path, relative), attemptLedgerCustodyAttribute)
			}
		}
	}
	return head, unrestored, ctx.Err()
}

// Takes the backup of a stopped home into out, which must not exist. Returns
// backup.json's reference.
func exportValidatorRestoreBackup(ctx context.Context, cfg *ReleaseConfig, configPath string, declaration durablevolume.Reference, out string, settings *validatorRestoreSettings) (result durablevolume.Reference, resultErr error) {
	identity, _, signer, err := validatorRestoreIdentityOf(cfg)
	if err != nil {
		return result, err
	}
	configRaw, err := os.ReadFile(configPath)
	if err != nil {
		return result, err
	}
	old, err := durablevolume.Load(declaration)
	if err != nil {
		return result, fmt.Errorf("old declaration: %w", err)
	}
	if len(old.Volumes) != 1 {
		return result, errors.New("restore supports a declaration of exactly one volume")
	}
	roots := old.Volumes[0].StateRoots
	if !filepath.IsAbs(out) || filepath.Clean(out) != out {
		return result, errors.New("--out must be a canonical absolute path")
	}
	for _, root := range roots {
		if validatorRestoreWithin(root.Path, out) || validatorRestoreWithin(out, root.Path) {
			return result, errors.New("--out must be outside every declared root")
		}
	}
	if err := os.Mkdir(out, 0o700); err != nil {
		return result, fmt.Errorf("backup directory must not exist yet: %w", err)
	}
	// The directory is this export's own; a failed export leaves nothing that
	// could pass for a backup.
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, os.RemoveAll(out))
		}
	}()
	if err := os.Mkdir(filepath.Join(out, validatorRestoreRootsName), 0o700); err != nil {
		return result, err
	}
	ctx = durablevolume.WithReference(ctx, declaration)
	owners := []*durablevolume.Owner{}
	defer func() {
		for index := len(owners) - 1; index >= 0; index-- {
			resultErr = errors.Join(resultErr, owners[index].Close())
		}
	}()
	// Every lease first: no root is read while another may still be written.
	for _, root := range roots {
		owner, err := durablepath.OpenVolume(ctx, root.Path, durablevolume.Snapshot)
		if err != nil {
			if errors.Is(err, durablevolume.ErrBusy) {
				return result, fmt.Errorf("root %s is in use: stop the validator before export: %w", root.Path, err)
			}
			return result, err
		}
		owners = append(owners, owner)
	}
	backup := validatorRestoreBackup{Schema: validatorRestoreBackupSchema, validatorRestoreIdentity: identity, ApprovalSigner: releaseHex32(signer),
		Config:      durablevolume.Reference{Path: configPath, Sha256: validatorRestoreDigest(configRaw)},
		Declaration: declaration}
	scans := []*validatorRestoreRootScan{}
	for index, root := range roots {
		scan := newValidatorRestoreRootScan(root.Path, configPath, settings)
		writer, err := newValidatorRestoreInventoryWriter(validatorRestoreInventoryPath(out, index))
		if err != nil {
			return result, err
		}
		target := validatorRestoreRootDirectory(out, index)
		device, walkErr := walkValidatorRestoreRoot(root.Path, func(entry validatorRestoreEntry, file *os.File) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.Path == "" {
				if err := writer.write(validatorRestoreInventoryHeader{Schema: validatorRestoreInventorySchema, Declaration: declaration, Root: root, Device: scan.device}); err != nil {
					return err
				}
			}
			path := filepath.Join(target, entry.Path)
			if entry.Kind == "directory" {
				if err := os.Mkdir(path, 0o700); err != nil {
					return err
				}
			} else {
				var err error
				if entry.Sha256, err = copyValidatorRestoreBytes(file, path, entry.Size, 0o600); err != nil {
					return err
				}
			}
			if err := scan.admit(entry); err != nil {
				return err
			}
			return writer.write(entry)
		}, func(device uint64) { scan.device = device })
		digest, finishErr := writer.finish()
		if err := errors.Join(walkErr, finishErr); err != nil {
			return result, err
		}
		if scan.device != device {
			return result, errors.New("root changed device during export")
		}
		// Identity, marker and lease are unchanged after the whole walk.
		if err := owners[index].CheckRead(); err != nil {
			return result, err
		}
		scans = append(scans, scan)
		backup.Roots = append(backup.Roots, validatorRestoreBackupRoot{Path: root.Path, Entries: scan.entries, Bytes: scan.bytes, InventorySha256: digest})
	}
	backup.Head, backup.UnrestoredCustody, err = validatorRestoreHeadOf(ctx, cfg, roots, scans, func(index int, entry validatorRestoreEntry) ([]byte, error) {
		return readValidatorRestoreBackupFile(validatorRestoreRootDirectory(out, index), entry)
	})
	if err != nil {
		return result, err
	}
	declarationRaw, err := os.ReadFile(declaration.Path)
	if err != nil {
		return result, err
	}
	if validatorRestoreDigest(declarationRaw) != declaration.Sha256 {
		return result, errors.New("old declaration changed during export")
	}
	if err := writeValidatorRestoreFile(filepath.Join(out, validatorRestoreDeclarationName), declarationRaw, 0o600); err != nil {
		return result, err
	}
	encoded, err := encodeValidatorRestoreDocument(&backup)
	if err != nil {
		return result, err
	}
	if err := writeValidatorRestoreFile(filepath.Join(out, validatorRestoreBackupName), encoded, 0o600); err != nil {
		return result, err
	}
	for _, directory := range []string{filepath.Join(out, validatorRestoreRootsName), out} {
		file, err := os.Open(directory)
		if err != nil {
			return result, err
		}
		if err := errors.Join(file.Sync(), file.Close()); err != nil {
			return result, err
		}
	}
	return durablevolume.Reference{Path: filepath.Join(out, validatorRestoreBackupName), Sha256: validatorRestoreDigest(encoded)}, nil
}

// Reads a backup back and checks all of it: its pin, the old declaration,
// every root's census and bytes, the configuration's pinned bytes (from the
// host, or from the backup when they live inside a root), the custody policy
// and the state head derived again. Nothing is written.
func loadValidatorRestoreBackup(ctx context.Context, configPath, directory, digest string, settings *validatorRestoreSettings) (*validatorRestoreBackupView, error) {
	if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return nil, errors.New("--backup must be a canonical absolute path")
	}
	view := &validatorRestoreBackupView{directory: directory, reference: durablevolume.Reference{Path: filepath.Join(directory, validatorRestoreBackupName), Sha256: digest},
		settings: settings}
	encoded, err := os.ReadFile(view.reference.Path)
	if err != nil {
		return nil, err
	}
	if validatorRestoreDigest(encoded) != digest {
		return nil, errors.New("backup.json differs from --backup-sha256")
	}
	if err := decodeValidatorRestoreDocument(encoded, &view.backup); err != nil {
		return nil, fmt.Errorf("backup.json: %w", err)
	}
	backup := &view.backup
	if backup.Schema != validatorRestoreBackupSchema {
		return nil, errors.New("backup schema differs")
	}
	if configPath != backup.Config.Path {
		return nil, fmt.Errorf("the backup's configuration is %s; restore it at that path", backup.Config.Path)
	}
	view.declaration, err = durablevolume.Load(durablevolume.Reference{Path: filepath.Join(directory, validatorRestoreDeclarationName), Sha256: backup.Declaration.Sha256})
	if err != nil {
		return nil, fmt.Errorf("backup declaration: %w", err)
	}
	if len(view.declaration.Volumes) != 1 || len(view.declaration.Volumes[0].StateRoots) != len(backup.Roots) {
		return nil, errors.New("backup declaration and roots differ")
	}
	roots := view.declaration.Volumes[0].StateRoots
	for index, root := range backup.Roots {
		if root.Path != roots[index].Path {
			return nil, errors.New("backup roots differ from its declaration")
		}
		scan := newValidatorRestoreRootScan(root.Path, configPath, settings)
		base := validatorRestoreRootDirectory(directory, index)
		pathKVs := map[string]bool{}
		header, err := readValidatorRestoreInventory(validatorRestoreInventoryPath(directory, index), root.InventorySha256, scan, func(entry validatorRestoreEntry) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			pathKVs[entry.Path] = true
			path := filepath.Join(base, entry.Path)
			if entry.Kind == "directory" {
				info, err := os.Lstat(path)
				if err != nil || !info.IsDir() {
					return errors.Join(fmt.Errorf("backup directory %s is missing", path), err)
				}
				return nil
			}
			return checkValidatorRestoreBackupFile(path, entry)
		})
		if err != nil {
			return nil, fmt.Errorf("backup root %s: %w", root.Path, err)
		}
		if header.Declaration != backup.Declaration || header.Root != roots[index] || scan.entries != root.Entries || scan.bytes != root.Bytes {
			return nil, fmt.Errorf("backup root %s inventory names another declaration, root or size", root.Path)
		}
		// A copy holds exactly its inventory; nothing else may ride along.
		err = filepath.WalkDir(base, func(path string, _ os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			relative, err := filepath.Rel(base, path)
			if err != nil {
				return err
			}
			if relative == "." {
				relative = ""
			}
			if !pathKVs[relative] {
				return fmt.Errorf("backup holds %s, which its inventory does not name", path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		view.scans = append(view.scans, scan)
	}
	var configRaw []byte
	if index, _, err := validatorRestoreRootOf(roots, configPath); err == nil {
		entry := view.scans[index].configFile
		if entry == nil {
			return nil, fmt.Errorf("the backup does not hold its configuration %s", configPath)
		}
		if configRaw, err = readValidatorRestoreBackupFile(validatorRestoreRootDirectory(directory, index), *entry); err != nil {
			return nil, err
		}
	} else if configRaw, err = os.ReadFile(configPath); err != nil {
		return nil, fmt.Errorf("restore the backup's configuration at %s first: %w", configPath, err)
	}
	if validatorRestoreDigest(configRaw) != backup.Config.Sha256 {
		return nil, fmt.Errorf("the configuration at %s differs from the backup's: restore its exact bytes", configPath)
	}
	// Spelling only: the configuration's paths are checked against the target
	// and opened only after binding.
	if view.cfg, err = decodeReleaseConfigDocumentPaths(configPath, configRaw, true); err != nil {
		return nil, err
	}
	cfg := view.cfg
	selection := productionEconomicSelection(cfg)
	if cfg.SchemaVersion != ReleaseMainnetProductionSchemaVersion || selection == nil {
		return nil, errors.New("the backup's configuration is not a signed production configuration")
	}
	if view.signer, err = canonicalAttemptHex32("backup approval signer", selection.Signer, false); err != nil {
		return nil, err
	}
	if backup.ChainId != cfg.ChainID || !strings.EqualFold(backup.GenesisHash, cfg.GenesisHash) || backup.Netuid != cfg.Netuid ||
		backup.DeploymentId != cfg.DeploymentID || backup.ValidatorId != cfg.ValidatorID || backup.ApprovalSigner != releaseHex32(view.signer) {
		return nil, errors.New("backup.json names another chain, deployment, validator or approval signer than its configuration")
	}
	cfg.Coordinator = strings.ToLower(cfg.Coordinator)
	head, unrestored, err := validatorRestoreHeadOf(ctx, cfg, roots, view.scans, func(index int, entry validatorRestoreEntry) ([]byte, error) {
		return readValidatorRestoreBackupFile(validatorRestoreRootDirectory(directory, index), entry)
	})
	if err != nil {
		return nil, err
	}
	derived, err := json.Marshal(validatorRestoreManifestBackup{Head: head, UnrestoredCustody: unrestored})
	if err != nil {
		return nil, err
	}
	recorded, err := json.Marshal(validatorRestoreManifestBackup{Head: backup.Head, UnrestoredCustody: backup.UnrestoredCustody})
	if err != nil || !bytes.Equal(derived, recorded) {
		return nil, errors.Join(errors.New("backup head differs from the state it holds"), err)
	}
	return view, ctx.Err()
}
