//go:build linux || darwin

// The target is the new filesystem, observed read-only by prepare and again by
// apply: the old roots' absolute paths, each an empty private directory owned
// by the validator's account, and a new declaration path beside them. The
// chain observation is the fence both read. Binding writes the backup's bytes
// into the target, rebinds each ledger through the ledger restore's own checks,
// gives every root a new generation, marker and lease, and publishes the new
// declaration last: a target without a declaration never starts, so an
// interrupted apply is retried after emptying the roots.
package validator

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urnetwork/connect/v2026/durablesys"
	"github.com/urnetwork/connect/v2026/durablevolume"
)

// The finalized block a prepare or apply reads, and the hotkey's account
// nonce and source commitment slot there.
type validatorRestoreChainObservation struct {
	Block        uint64
	Hash         [32]byte
	AccountNonce uint64
	Slot         *crv4.FinalizedCommitment
}

// Reads the finalized head, the hotkey's account nonce and its source slot
// through the configuration's endpoints, on the configured genesis. It signs
// nothing, and the storage decoders refuse any changed layout.
func observeValidatorRestoreChain(ctx context.Context, cfg *ReleaseConfig, hotkey [32]byte) (validatorRestoreChainObservation, error) {
	genesis, err := parseHash32("genesis_hash", cfg.GenesisHash)
	if err != nil {
		return validatorRestoreChainObservation{}, err
	}
	var errs []error
	for _, endpoint := range cfg.Substrate {
		observation, err := func() (validatorRestoreChainObservation, error) {
			native, err := crv4.DialChainContext(ctx, endpoint)
			if err != nil {
				return validatorRestoreChainObservation{}, err
			}
			defer native.API.Client.Close()
			if native.GenesisHash != genesis {
				return validatorRestoreChainObservation{}, errors.New("genesis does not match the configuration")
			}
			head, err := crv4.FinalizedHeadContext(ctx, native)
			if err != nil {
				return validatorRestoreChainObservation{}, err
			}
			header, err := native.HeaderAtContext(ctx, head)
			if err != nil {
				return validatorRestoreChainObservation{}, err
			}
			nonce, err := native.AccountNonceAtContext(ctx, hotkey, head)
			if err != nil {
				return validatorRestoreChainObservation{}, err
			}
			slot, err := native.SourceCommitmentSlotAtContext(ctx, cfg.Netuid, hotkey, head)
			if err != nil {
				return validatorRestoreChainObservation{}, err
			}
			return validatorRestoreChainObservation{Block: uint64(header.Number), Hash: head, AccountNonce: uint64(nonce), Slot: slot}, nil
		}()
		if err == nil {
			return observation, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", endpoint, err))
	}
	return validatorRestoreChainObservation{}, fmt.Errorf("no configured Substrate endpoint answered: %w", errors.Join(errs...))
}

// The backup's last decision against the slot. A backup the chain
// contradicts, or one with no decision while the hotkey has one, is refused.
func validatorRestoreRelationOf(current *validatorRestoreIntent, slot *crv4.FinalizedCommitment) (string, error) {
	if current == nil {
		if slot == nil {
			return validatorRestoreRelationFresh, nil
		}
		return "", fmt.Errorf("the hotkey decided at block %d, but the backup holds no decided intent", slot.CommitmentBlock)
	}
	if slot == nil {
		return "", fmt.Errorf("the backup decided at block %d, but the hotkey's source slot is empty: the backup and the chain disagree", current.FinalizedBlock)
	}
	if releaseHex32(slot.Hash) == current.SourceCommitmentHash && slot.CommitmentBlock == current.FinalizedBlock {
		return validatorRestoreRelationCurrent, nil
	}
	if slot.CommitmentBlock > current.FinalizedBlock {
		return validatorRestoreRelationStale, nil
	}
	return "", fmt.Errorf("the hotkey's source slot (block %d) is older than the backup's last decision (block %d): the backup and the chain disagree", slot.CommitmentBlock, current.FinalizedBlock)
}

// The new declaration's marker and each root's lease, beside it.
func validatorRestoreMarkerPath(declaration string) string { return declaration + ".marker" }

func validatorRestoreLeasePath(declaration string, index int) string {
	return declaration + ".lease-" + strconv.Itoa(index)
}

// Observes the target without writing. The filesystem's mount, UUID and type
// are found or given; the published declaration's first open checks them
// against the kernel.
func observeValidatorRestoreTarget(roots []durablevolume.StateRootSpec, mount, uuid, filesystemType, declaration string) (validatorRestoreTarget, error) {
	target := validatorRestoreTarget{MountPath: mount, FilesystemUuid: uuid, FilesystemType: filesystemType, Declaration: declaration, Roots: []validatorRestoreTargetRoot{}}
	if os.Geteuid() == 0 {
		return target, errors.New("run restore as the validator's account, not as root: the validator accepts only files its own account owns")
	}
	if !filepath.IsAbs(mount) || filepath.Clean(mount) != mount || uuid == "" || len(uuid) > 64 {
		return target, errors.New("target filesystem mount path and UUID are required")
	}
	switch filesystemType {
	case "ext4", "xfs", "btrfs", "apfs":
	default:
		return target, fmt.Errorf("target filesystem type %q is unsupported", filesystemType)
	}
	if !filepath.IsAbs(declaration) || filepath.Clean(declaration) != declaration || !validatorRestoreWithin(mount, declaration) || declaration == mount {
		return target, errors.New("--declaration must be a canonical absolute path on the target filesystem")
	}
	paths := []string{declaration, validatorRestoreMarkerPath(declaration)}
	for index := range roots {
		paths = append(paths, validatorRestoreLeasePath(declaration, index))
	}
	for _, path := range paths {
		for _, root := range roots {
			if validatorRestoreWithin(root.Path, path) {
				return target, errors.New("--declaration must be outside every root")
			}
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return target, fmt.Errorf("%s already exists: a restore never replaces a declaration; remove what an interrupted apply left, or give another declaration path", path)
		}
	}
	if info, err := os.Stat(filepath.Dir(declaration)); err != nil || !info.IsDir() {
		return target, errors.Join(fmt.Errorf("the directory of %s must exist", declaration), err)
	}
	device := uint64(0)
	for index, root := range roots {
		if !validatorRestoreWithin(mount, root.Path) || root.Path == mount {
			return target, fmt.Errorf("root %s is not beneath the target mount %s", root.Path, mount)
		}
		directory, err := os.OpenFile(root.Path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return target, fmt.Errorf("create root %s as an empty private directory first: %w", root.Path, err)
		}
		var stat syscall.Stat_t
		statErr := syscall.Fstat(int(directory.Fd()), &stat)
		names, readErr := directory.Readdirnames(1)
		if err := errors.Join(statErr, directory.Close()); err != nil {
			return target, err
		}
		if len(names) != 0 || !errors.Is(readErr, io.EOF) {
			return target, fmt.Errorf("root %s is not empty: a restore binds only an empty target", root.Path)
		}
		if stat.Mode&0o077 != 0 || stat.Uid != uint32(os.Geteuid()) {
			return target, fmt.Errorf("root %s must be private (0700) and owned by this account", root.Path)
		}
		if index == 0 {
			device = uint64(stat.Dev)
		} else if uint64(stat.Dev) != device {
			return target, errors.New("target roots are on more than one filesystem")
		}
		target.Roots = append(target.Roots, validatorRestoreTargetRoot{Path: root.Path, Inode: uint64(stat.Ino)})
	}
	return target, nil
}

// Each ledger can continue only with its own measurement key on this host.
func requireValidatorRestoreKeys(view *validatorRestoreBackupView) error {
	for _, operator := range view.cfg.Operators {
		_, _, checkpoint, err := view.ledger(operator)
		if err != nil {
			return err
		}
		seed, err := loadClientSeed(operator.ClientKeySeedFile)
		if err != nil {
			return fmt.Errorf("operator %d measurement key: %w", operator.NoID, err)
		}
		if attemptHex32([32]byte(ed25519PublicKey(seed))) != checkpoint.Identity.ValidatorVPK {
			return fmt.Errorf("operator %d measurement key at %s is not the key of its ledger: restore the original key", operator.NoID, operator.ClientKeySeedFile)
		}
	}
	return nil
}

// The ledger restore's public profile for one backed-up ledger: its own
// identity and acknowledged head, the configuration's disk limits, and its
// legacy witness when it has one.
func validatorRestoreLedgerOwner(cfg *ReleaseConfig, checkpoint attemptLedgerCustodyCheckpoint) (durablevolume.PreparationOwner, error) {
	scope := AttemptLedgerPreparationScope{Identity: checkpoint.Identity, Coordinator: checkpoint.Coordinator, Limits: cfg.EvidenceV2.Bounds.Disk, ExpectedHead: checkpoint.Committed}
	if checkpoint.Legacy != nil {
		scope.Legacy = &AttemptLedgerPreparationLegacy{Bytes: checkpoint.Legacy.Bytes, Sha256: checkpoint.Legacy.Sha256}
	}
	inputs, err := json.Marshal(scope)
	if err != nil {
		return durablevolume.PreparationOwner{}, err
	}
	return durablevolume.PreparationOwner{Kind: AttemptLedgerPreparationKind, RelativePath: ".", Purpose: "restore", Inputs: inputs}, nil
}

// Writes the backup into the target and publishes its new declaration last.
// The caller has verified the signature, the backup, the target and the chain.
func bindValidatorRestore(ctx context.Context, view *validatorRestoreBackupView, manifest *validatorRestoreManifest, receipt []byte, random io.Reader) (durablevolume.Reference, error) {
	none := durablevolume.Reference{}
	cfg := view.cfg
	old := view.declaration.Volumes[0]
	roots := old.StateRoots
	target := manifest.Target
	for index, root := range roots {
		base := validatorRestoreRootDirectory(view.directory, index)
		directories := []string{}
		// The stream is read again and every byte checked again as it is copied.
		_, err := readValidatorRestoreInventory(validatorRestoreInventoryPath(view.directory, index), view.backup.Roots[index].InventorySha256,
			newValidatorRestoreRootScan(root.Path, view.backup.Config.Path, view.settings), func(entry validatorRestoreEntry) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				path := filepath.Join(root.Path, entry.Path)
				mode := os.FileMode(entry.Mode & 0o777)
				if entry.Kind == "file" {
					return copyValidatorRestoreFile(filepath.Join(base, entry.Path), path, entry, mode)
				}
				directories = append(directories, path)
				if entry.Path != "" {
					if err := os.Mkdir(path, mode); err != nil {
						return err
					}
				}
				return os.Chmod(path, mode)
			})
		if err != nil {
			return none, err
		}
		for index := len(directories) - 1; index >= 0; index-- {
			directory, err := os.Open(directories[index])
			if err != nil {
				return none, err
			}
			if err := errors.Join(directory.Sync(), directory.Close()); err != nil {
				return none, err
			}
		}
	}
	// Each ledger's checkpoint is rebound only after the ledger restore has
	// verified the copied signed prefix, receipts and pending record against
	// the original checkpoint and inventory.
	for _, operator := range cfg.Operators {
		scan, relative, checkpoint, err := view.ledger(operator)
		if err != nil {
			return none, err
		}
		owner, err := validatorRestoreLedgerOwner(cfg, checkpoint)
		if err != nil {
			return none, err
		}
		report, err := scan.ledgerReport(relative)
		if err != nil {
			return none, err
		}
		plan, err := PlanAttemptLedgerRestore(ctx, "restore", owner, report)
		if err != nil {
			return none, fmt.Errorf("ledger %s: %w", operator.StateDir, err)
		}
		directory, err := os.OpenFile(operator.StateDir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return none, err
		}
		attributes, err := InspectAttemptLedgerRestore(ctx, directory, plan, report)
		if err == nil {
			for _, attribute := range attributes {
				if attribute.Spec.Path != "." {
					err = errors.New("ledger restore named a checkpoint outside its directory")
					break
				}
				if err = durablesys.SetAttribute(int(directory.Fd()), attribute.Spec.Name, attribute.Raw, durablesys.AttributeCreate); err != nil {
					break
				}
			}
		}
		if err := errors.Join(err, directory.Sync(), directory.Close()); err != nil {
			return none, fmt.Errorf("ledger %s: %w", operator.StateDir, err)
		}
	}
	fresh := func() ([]byte, error) {
		raw := make([]byte, 32)
		_, err := io.ReadFull(random, raw)
		return raw, err
	}
	marker, err := fresh()
	if err != nil {
		return none, err
	}
	volume := durablevolume.VolumeSpec{MountPath: target.MountPath, FilesystemUuid: target.FilesystemUuid, FilesystemType: target.FilesystemType,
		MarkerPath: validatorRestoreMarkerPath(target.Declaration), MarkerSha256: validatorRestoreDigest(marker),
		MinAvailableBytes: old.MinAvailableBytes, MinAvailableInodes: old.MinAvailableInodes}
	if err := writeValidatorRestoreFile(volume.MarkerPath, marker, 0o600); err != nil {
		return none, err
	}
	for index, root := range roots {
		generation, err := fresh()
		if err != nil {
			return none, err
		}
		directory, err := os.OpenFile(root.Path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return none, err
		}
		// No declaration names this root yet, so a generation an interrupted
		// apply left behind is replaced, not trusted.
		err = durablesys.SetAttribute(int(directory.Fd()), durablevolume.RootGenerationAttribute, generation, 0)
		if err := errors.Join(err, directory.Sync(), directory.Close()); err != nil {
			return none, fmt.Errorf("root %s generation: %w", root.Path, err)
		}
		lease, err := fresh()
		if err != nil {
			return none, err
		}
		leasePath := validatorRestoreLeasePath(target.Declaration, index)
		if err := writeValidatorRestoreFile(leasePath, lease, 0o600); err != nil {
			return none, err
		}
		volume.StateRoots = append(volume.StateRoots, durablevolume.StateRootSpec{Path: root.Path, LeasePath: leasePath, LeaseSha256: validatorRestoreDigest(lease),
			RootInode: target.Roots[index].Inode, GenerationSha256: validatorRestoreDigest(generation)})
	}
	if err := atomicStateWrite(filepath.Join(cfg.StateDir, validatorRestoreReceiptName), receipt, 0o600); err != nil {
		return none, err
	}
	declaration, err := json.Marshal(durablevolume.Config{Schema: durablevolume.Schema, Volumes: []durablevolume.VolumeSpec{volume}})
	if err != nil {
		return none, err
	}
	if err := writeValidatorRestoreFile(target.Declaration, declaration, 0o444); err != nil {
		return none, err
	}
	parent, err := os.Open(filepath.Dir(target.Declaration))
	if err != nil {
		return none, err
	}
	if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
		return none, err
	}
	return durablevolume.Reference{Path: target.Declaration, Sha256: validatorRestoreDigest(declaration)}, ctx.Err()
}

// The restored home opened as the validator opens it at start: the fully
// loaded configuration, every durable directory under the new declaration,
// every ledger with its measurement key and rebound checkpoint, and the
// receipt under the configured approval signer. Nothing signs or commits.
func checkValidatorRestoredHome(ctx context.Context, configPath string, declaration durablevolume.Reference) error {
	cfg, err := LoadReleaseConfig(configPath)
	if err != nil {
		return fmt.Errorf("the configuration does not load (restore its files outside the home): %w", err)
	}
	if _, err := durablevolume.Load(declaration); err != nil {
		return err
	}
	ctx = durablevolume.WithReference(ctx, declaration)
	release, err := retainReleaseDurableDirectories(ctx, cfg)
	if err != nil {
		return err
	}
	if err := release(); err != nil {
		return err
	}
	for _, operator := range cfg.Operators {
		directory, err := os.OpenFile(operator.StateDir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return err
		}
		raw, readErr := readAttemptLedgerCustodyAttribute(directory)
		if err := errors.Join(readErr, directory.Close()); err != nil {
			return fmt.Errorf("ledger %s: %w", operator.StateDir, err)
		}
		var checkpoint attemptLedgerCustodyCheckpoint
		if err := attemptStoreDecode(raw, &checkpoint); err != nil {
			return fmt.Errorf("ledger %s: %w", operator.StateDir, err)
		}
		seed, err := loadClientSeed(operator.ClientKeySeedFile)
		if err != nil {
			return err
		}
		ledger, err := NewDiskAttemptLedger(ctx, operator.StateDir, checkpoint.Identity, cfg.Coordinator, ed25519.NewKeyFromSeed(seed), cfg.EvidenceV2.Bounds.Disk)
		if err != nil {
			return fmt.Errorf("ledger %s: %w", operator.StateDir, err)
		}
		if err := ledger.Close(); err != nil {
			return err
		}
	}
	if _, err := loadValidatorRestoreReceipt(cfg); err != nil {
		return err
	}
	return ctx.Err()
}

// 32 random bytes as 0x-prefixed hex.
func validatorRestoreNonce(random io.Reader) (string, error) {
	raw := make([]byte, 32)
	if _, err := io.ReadFull(random, raw); err != nil {
		return "", err
	}
	return "0x" + hex.EncodeToString(raw), nil
}
