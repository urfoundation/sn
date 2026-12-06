//go:build linux || darwin

// validator restore: export a stopped home, verify a copy, prepare a manifest
// on the new host, sign it offline with the approval key, apply it, and check
// the restored home (RESTORE.md). Only apply writes into a home, and only into
// empty target roots and a new declaration path; export writes only its new
// backup directory, prepare only its manifest.
package validator

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/urnetwork/connect/v2026/durablevolume"
)

const validatorRestoreUsage = `Usage:
  validator restore export [--home=DIR | --config=FILE --durable-volumes=FILE --durable-volumes-sha256=HASH] --out=DIR
  validator restore verify [--home=DIR | --config=FILE] --backup=DIR --backup-sha256=HASH
  validator restore prepare [--home=DIR | --config=FILE --declaration=FILE] --backup=DIR --backup-sha256=HASH
      [--mount-path=DIR --filesystem-uuid=UUID --filesystem-type=TYPE] --out=FILE
  validator restore sign --manifest=FILE --manifest-sha256=HASH [--home=DIR | --approval-key-file=FILE]
  validator restore apply [--home=DIR | --config=FILE] --backup=DIR --backup-sha256=HASH
      --manifest=FILE --manifest-sha256=HASH --approval-signature=HEX
  validator restore check [--home=DIR | --config=FILE --durable-volumes=FILE --durable-volumes-sha256=HASH]

export runs on the old host with the service stopped and writes a new backup
directory: every declared root's physical inventory and files, and backup.json,
whose SHA-256 is the backup's identity. verify checks a copy of one.

prepare runs on the new host as the validator's account, with the keys and the
configuration's files outside the home restored, and each old root an empty
private directory on the new filesystem. It only reads the backup, the target
and the chain, and writes the manifest and FILE.digest, the 32 bytes the
approval key signs.

sign signs those 32 bytes with an approval key file; an offline signer may sign
FILE.digest instead. apply verifies the signature under the configured approval
key, then the backup, the target and the chain again, binds the backup to the
new filesystem, writes the new declaration last, and checks the home as check
does. check opens a restored home as validator run does at start, and signs
nothing. Without --config each command uses the home.
`

// Policy and the boundaries tests replace: chain reads, filesystem
// detection and randomness. Files, documents and signatures are always real.
type validatorRestoreDependencies struct {
	settings         *validatorRestoreSettings
	observeChain     func(context.Context, *ReleaseConfig, [32]byte) (validatorRestoreChainObservation, error)
	detectFilesystem func(string) (string, string, string, error)
	random           io.Reader
}

func defaultValidatorRestoreDependencies() validatorRestoreDependencies {
	return validatorRestoreDependencies{settings: defaultValidatorRestoreSettings(), observeChain: observeValidatorRestoreChain,
		detectFilesystem: detectRuntimeFilesystem, random: rand.Reader}
}

// The usual CLI exit status: 0 done, 1 refused or failed, 2 usage.
func runValidatorRestore(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runValidatorRestoreWith(ctx, args, stdout, stderr, defaultValidatorRestoreDependencies())
}

func runValidatorRestoreWith(ctx context.Context, args []string, stdout, stderr io.Writer, dependencies validatorRestoreDependencies) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, validatorRestoreUsage)
		return 0
	}
	if ctx == nil {
		fmt.Fprintln(stderr, "validator restore: no context")
		return 1
	}
	var err error
	usage := false
	switch args[0] {
	case "export":
		usage, err = runValidatorRestoreExport(ctx, args[1:], stdout, dependencies)
	case "verify":
		usage, err = runValidatorRestoreVerify(ctx, args[1:], stdout, dependencies)
	case "prepare":
		usage, err = runValidatorRestorePrepare(ctx, args[1:], stdout, dependencies)
	case "sign":
		usage, err = runValidatorRestoreSign(args[1:], stdout)
	case "apply":
		usage, err = runValidatorRestoreApply(ctx, args[1:], stdout, dependencies)
	case "check":
		usage, err = runValidatorRestoreCheck(ctx, args[1:], stdout)
	default:
		usage, err = true, errors.New("unknown restore command; use export, verify, prepare, sign, apply or check")
	}
	if err != nil {
		fmt.Fprintln(stderr, "validator restore "+args[0]+":", err)
		if usage {
			fmt.Fprint(stderr, validatorRestoreUsage)
			return 2
		}
		return 1
	}
	return 0
}

// --config, or the home's run configuration.
func resolveValidatorRestoreConfig(homePath, configPath string) (*validatorHome, string, bool, error) {
	if configPath != "" && homePath != "" {
		return nil, "", true, errors.New("--config excludes --home")
	}
	if configPath != "" {
		if !filepath.IsAbs(configPath) || filepath.Clean(configPath) != configPath {
			return nil, "", true, errors.New("--config must be a canonical absolute path")
		}
		return nil, configPath, false, nil
	}
	home, err := resolveValidatorHome(homePath)
	if err != nil {
		return nil, "", false, err
	}
	return &home, home.RunConfig(), false, nil
}

// The declaration a home or the flags name.
func resolveValidatorRestoreDeclaration(home *validatorHome, path, digest string) (durablevolume.Reference, bool, error) {
	if home != nil {
		if path != "" || digest != "" {
			return durablevolume.Reference{}, true, errors.New("the home names its own declaration; give --durable-volumes only with --config")
		}
		reference, err := readSetupStorageDeclaration(*home)
		return reference, false, err
	}
	if path == "" || digest == "" {
		return durablevolume.Reference{}, true, errors.New("--config needs --durable-volumes and --durable-volumes-sha256")
	}
	return durablevolume.Reference{Path: path, Sha256: digest}, false, nil
}

func newValidatorRestoreFlags(name string) *flag.FlagSet {
	flags := flag.NewFlagSet("validator restore "+name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	return flags
}

// A pinned document's exact bytes.
func readValidatorRestorePinned(path, digest, label string) ([]byte, error) {
	if path == "" || digest == "" {
		return nil, fmt.Errorf("%s and its SHA-256 are required", label)
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("%s must be a canonical absolute path", label)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > validatorRestoreDocumentMaximumBytes {
		return nil, fmt.Errorf("%s is not a bounded regular file", label)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if validatorRestoreDigest(raw) != digest {
		return nil, fmt.Errorf("%s differs from its SHA-256", label)
	}
	return raw, nil
}

func printValidatorRestoreHead(output io.Writer, head validatorRestoreHead) {
	if head.Current == nil {
		fmt.Fprintln(output, "last decision: none")
	} else {
		fmt.Fprintf(output, "last decision: native epoch %d, %s, source %s at block %d, measurement %s\n", head.Current.NativeEpoch, head.Current.Status,
			head.Current.SourceCommitmentHash, head.Current.FinalizedBlock, head.Current.MeasurementArtifactHash)
	}
	fmt.Fprintf(output, "intent segments: %d\n", len(head.Segments))
	for _, ledger := range head.Ledgers {
		fmt.Fprintf(output, "ledger %d: sequence %d, root %s, pending %t\n", ledger.NoId, ledger.Committed.LastSequence, ledger.Committed.Root, ledger.Pending)
	}
}

func runValidatorRestoreExport(ctx context.Context, args []string, stdout io.Writer, dependencies validatorRestoreDependencies) (bool, error) {
	flags := newValidatorRestoreFlags("export")
	homePath := flags.String("home", "", "")
	configFlag := flags.String("config", "", "")
	declarationPath := flags.String("durable-volumes", "", "")
	declarationDigest := flags.String("durable-volumes-sha256", "", "")
	out := flags.String("out", "", "")
	if err := flags.Parse(args); err != nil {
		return true, err
	}
	if flags.NArg() != 0 || *out == "" {
		return true, errors.New("export takes --out and either the home or --config with --durable-volumes and --durable-volumes-sha256")
	}
	home, configPath, usage, err := resolveValidatorRestoreConfig(*homePath, *configFlag)
	if err != nil {
		return usage, err
	}
	declaration, usage, err := resolveValidatorRestoreDeclaration(home, *declarationPath, *declarationDigest)
	if err != nil {
		return usage, err
	}
	// The old host has every file, so the configuration loads with all its
	// authority; the backup records what that authority names.
	cfg, err := LoadReleaseConfig(configPath)
	if err != nil {
		return false, err
	}
	reference, err := exportValidatorRestoreBackup(ctx, cfg, configPath, declaration, *out, dependencies.settings)
	if err != nil {
		return false, err
	}
	view, err := loadValidatorRestoreBackup(ctx, configPath, *out, reference.Sha256, dependencies.settings)
	if err != nil {
		return false, err
	}
	for _, root := range view.backup.Roots {
		fmt.Fprintf(stdout, "root %s: %d entries, %d bytes\n", root.Path, root.Entries, root.Bytes)
	}
	printValidatorRestoreHead(stdout, view.backup.Head)
	fmt.Fprintf(stdout, "backup: %s\nbackup-sha256: %s\n", *out, reference.Sha256)
	return false, nil
}

func runValidatorRestoreVerify(ctx context.Context, args []string, stdout io.Writer, dependencies validatorRestoreDependencies) (bool, error) {
	flags := newValidatorRestoreFlags("verify")
	homePath := flags.String("home", "", "")
	configFlag := flags.String("config", "", "")
	backup := flags.String("backup", "", "")
	backupDigest := flags.String("backup-sha256", "", "")
	if err := flags.Parse(args); err != nil {
		return true, err
	}
	if flags.NArg() != 0 || *backup == "" || *backupDigest == "" {
		return true, errors.New("verify needs --backup and --backup-sha256")
	}
	_, configPath, usage, err := resolveValidatorRestoreConfig(*homePath, *configFlag)
	if err != nil {
		return usage, err
	}
	view, err := loadValidatorRestoreBackup(ctx, configPath, *backup, *backupDigest, dependencies.settings)
	if err != nil {
		return false, err
	}
	printValidatorRestoreHead(stdout, view.backup.Head)
	fmt.Fprintf(stdout, "backup verified: %s %s\n", *backup, *backupDigest)
	return false, nil
}

func runValidatorRestorePrepare(ctx context.Context, args []string, stdout io.Writer, dependencies validatorRestoreDependencies) (bool, error) {
	flags := newValidatorRestoreFlags("prepare")
	homePath := flags.String("home", "", "")
	configFlag := flags.String("config", "", "")
	declaration := flags.String("declaration", "", "")
	backup := flags.String("backup", "", "")
	backupDigest := flags.String("backup-sha256", "", "")
	mount := flags.String("mount-path", "", "")
	uuid := flags.String("filesystem-uuid", "", "")
	filesystemType := flags.String("filesystem-type", "", "")
	out := flags.String("out", "", "")
	if err := flags.Parse(args); err != nil {
		return true, err
	}
	if flags.NArg() != 0 || *backup == "" || *backupDigest == "" || *out == "" {
		return true, errors.New("prepare needs --backup, --backup-sha256 and --out")
	}
	if (*mount == "") != (*uuid == "") || (*mount == "") != (*filesystemType == "") {
		return true, errors.New("give all of --mount-path, --filesystem-uuid and --filesystem-type, or none of them on Linux")
	}
	home, configPath, usage, err := resolveValidatorRestoreConfig(*homePath, *configFlag)
	if err != nil {
		return usage, err
	}
	if (home == nil) == (*declaration == "") {
		return true, errors.New("give --declaration with --config; the home names its own")
	}
	view, err := loadValidatorRestoreBackup(ctx, configPath, *backup, *backupDigest, dependencies.settings)
	if err != nil {
		return false, err
	}
	hotkey, err := canonicalAttemptHex32("backup hotkey", view.backup.Hotkey, false)
	if err != nil {
		return false, err
	}
	old := view.declaration.Volumes[0]
	if *mount == "" {
		if *mount, *uuid, *filesystemType, err = dependencies.detectFilesystem(old.StateRoots[0].Path); err != nil {
			return true, err
		}
		fmt.Fprintf(stdout, "target filesystem: %s (UUID %s, %s)\n", *mount, *uuid, *filesystemType)
	} else if detected, detectedUuid, detectedType, err := dependencies.detectFilesystem(old.StateRoots[0].Path); err == nil &&
		(detected != *mount || detectedUuid != *uuid || detectedType != *filesystemType) {
		return false, fmt.Errorf("the roots are on %s (UUID %s, %s), not the filesystem given", detected, detectedUuid, detectedType)
	}
	if *uuid == old.FilesystemUuid {
		return false, errors.New("the target is the backup's own filesystem: run the home as it is; a restore binds only a new filesystem")
	}
	nonce, err := validatorRestoreNonce(dependencies.random)
	if err != nil {
		return false, err
	}
	if home != nil {
		*declaration = filepath.Join(home.StorageDir(), "restore-"+nonce[2:18]+".volumes.json")
	}
	target, err := observeValidatorRestoreTarget(old.StateRoots, *mount, *uuid, *filesystemType, *declaration)
	if err != nil {
		return false, err
	}
	for _, path := range []string{*out, *out + ".digest"} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return true, errors.New("--out must be a canonical absolute path")
		}
		for _, root := range old.StateRoots {
			if validatorRestoreWithin(root.Path, path) {
				return true, errors.New("--out must be outside every root")
			}
		}
	}
	observation, err := dependencies.observeChain(ctx, view.cfg, hotkey)
	if err != nil {
		return false, fmt.Errorf("chain: %w", err)
	}
	relation, err := validatorRestoreRelationOf(view.backup.Head.Current, observation.Slot)
	if err != nil {
		return false, err
	}
	settings := dependencies.settings
	if slot := observation.Slot; slot != nil && observation.Block < slot.CommitmentBlock+settings.QuietBlocks {
		return false, fmt.Errorf("the hotkey decided at block %d, less than %d blocks before block %d: a home may still be running it; stop it and prepare again from block %d",
			slot.CommitmentBlock, settings.QuietBlocks, observation.Block, slot.CommitmentBlock+settings.QuietBlocks)
	}
	manifest := validatorRestoreManifest{Schema: validatorRestoreManifestSchema, validatorRestoreIdentity: view.backup.validatorRestoreIdentity,
		ApprovalSigner: view.backup.ApprovalSigner, Config: view.backup.Config,
		OldHome: validatorRestoreOldHome{Declaration: view.backup.Declaration},
		Backup:  validatorRestoreManifestBackup{Sha256: view.reference.Sha256, Head: view.backup.Head, UnrestoredCustody: view.backup.UnrestoredCustody},
		Target:  target,
		Chain: validatorRestoreChain{ObservedBlock: observation.Block, ObservedHash: releaseHex32(observation.Hash), AccountNonce: observation.AccountNonce,
			SourceSlot: validatorRestoreSlotOf(observation.Slot), Relation: relation, QuietBlocks: settings.QuietBlocks},
		Nonce: nonce, ValidThroughNativeBlock: observation.Block + settings.ValidForBlocks}
	encoded, err := encodeValidatorRestoreDocument(&manifest)
	if err != nil {
		return false, err
	}
	digest := validatorRestoreSigningDigest(encoded)
	if err := writeValidatorRestoreFile(*out, encoded, 0o600); err != nil {
		return false, err
	}
	if err := writeValidatorRestoreFile(*out+".digest", digest[:], 0o600); err != nil {
		return false, err
	}
	printValidatorRestoreHead(stdout, view.backup.Head)
	for _, custody := range manifest.Backup.UnrestoredCustody {
		fmt.Fprintf(stdout, "not restored: %s %s (kept in the backup; the validator never reads it)\n", custody.Path, custody.Name)
	}
	fmt.Fprintf(stdout, "old home: declaration %s %s\n", manifest.OldHome.Declaration.Path, manifest.OldHome.Declaration.Sha256)
	fmt.Fprintf(stdout, "target: %s (UUID %s, %s), declaration %s\n", target.MountPath, target.FilesystemUuid, target.FilesystemType, target.Declaration)
	slot := "empty"
	if manifest.Chain.SourceSlot != nil {
		slot = fmt.Sprintf("%s at block %d", manifest.Chain.SourceSlot.Hash, manifest.Chain.SourceSlot.CommitmentBlock)
	}
	fmt.Fprintf(stdout, "chain: block %d, account nonce %d, source slot %s\n", observation.Block, observation.AccountNonce, slot)
	if relation == validatorRestoreRelationStale {
		fmt.Fprintln(stdout, "relation: stale. The hotkey decided after this backup; signing admits that one decision, and steering resumes from the backup's last decision, bridging the decisions after it")
	} else {
		fmt.Fprintf(stdout, "relation: %s\n", relation)
	}
	fmt.Fprintf(stdout, "approval signer: %s\nvalid through native block %d\nmanifest: %s\nmanifest-sha256: %s\nsigning-digest: %s\ndigest-file: %s\n",
		manifest.ApprovalSigner, manifest.ValidThroughNativeBlock, *out, validatorRestoreDigest(encoded), hex.EncodeToString(digest[:]), *out+".digest")
	return false, nil
}

func runValidatorRestoreSign(args []string, stdout io.Writer) (bool, error) {
	flags := newValidatorRestoreFlags("sign")
	homePath := flags.String("home", "", "")
	manifestPath := flags.String("manifest", "", "")
	manifestDigest := flags.String("manifest-sha256", "", "")
	keyPath := flags.String("approval-key-file", "", "")
	if err := flags.Parse(args); err != nil {
		return true, err
	}
	if flags.NArg() != 0 || *keyPath != "" && *homePath != "" {
		return true, errors.New("sign takes --manifest, --manifest-sha256 and either --approval-key-file or the home")
	}
	if *keyPath == "" {
		home, err := resolveValidatorHome(*homePath)
		if err != nil {
			return false, err
		}
		*keyPath = home.ApprovalKey()
	}
	encoded, err := readValidatorRestorePinned(*manifestPath, *manifestDigest, "--manifest")
	if err != nil {
		return true, err
	}
	var manifest validatorRestoreManifest
	if err := decodeValidatorRestoreDocument(encoded, &manifest); err != nil {
		return false, fmt.Errorf("manifest: %w", err)
	}
	if manifest.Schema != validatorRestoreManifestSchema {
		return false, errors.New("manifest schema differs")
	}
	private, err := loadApprovalKeyFile(*keyPath)
	if err != nil {
		return false, err
	}
	if attemptHex32([32]byte(private.Public().(ed25519.PublicKey))) != manifest.ApprovalSigner {
		return false, errors.New("this key is not the approval signer the manifest names")
	}
	digest := validatorRestoreSigningDigest(encoded)
	fmt.Fprintln(stdout, hex.EncodeToString(ed25519.Sign(private, digest[:])))
	return false, nil
}

func runValidatorRestoreApply(ctx context.Context, args []string, stdout io.Writer, dependencies validatorRestoreDependencies) (bool, error) {
	flags := newValidatorRestoreFlags("apply")
	homePath := flags.String("home", "", "")
	configFlag := flags.String("config", "", "")
	backup := flags.String("backup", "", "")
	backupDigest := flags.String("backup-sha256", "", "")
	manifestPath := flags.String("manifest", "", "")
	manifestDigest := flags.String("manifest-sha256", "", "")
	signature := flags.String("approval-signature", "", "")
	if err := flags.Parse(args); err != nil {
		return true, err
	}
	if flags.NArg() != 0 || *backup == "" || *backupDigest == "" {
		return true, errors.New("apply needs --backup, --backup-sha256, --manifest, --manifest-sha256 and --approval-signature")
	}
	home, configPath, usage, err := resolveValidatorRestoreConfig(*homePath, *configFlag)
	if err != nil {
		return usage, err
	}
	encoded, err := readValidatorRestorePinned(*manifestPath, *manifestDigest, "--manifest")
	if err != nil {
		return true, err
	}
	var manifest validatorRestoreManifest
	if err := decodeValidatorRestoreDocument(encoded, &manifest); err != nil {
		return false, fmt.Errorf("manifest: %w", err)
	}
	view, err := loadValidatorRestoreBackup(ctx, configPath, *backup, *backupDigest, dependencies.settings)
	if err != nil {
		return false, err
	}
	// The signature before anything the manifest says is used: an unsigned,
	// changed or foreign manifest refuses here.
	if err := verifyValidatorRestoreSignature(view.signer, encoded, *signature); err != nil {
		return false, err
	}
	if err := manifest.requireIdentity(view.backup.validatorRestoreIdentity, view.signer); err != nil {
		return false, err
	}
	signedBackup, err := json.Marshal(manifest.Backup)
	if err != nil {
		return false, err
	}
	heldBackup, err := json.Marshal(validatorRestoreManifestBackup{Sha256: view.reference.Sha256, Head: view.backup.Head, UnrestoredCustody: view.backup.UnrestoredCustody})
	if err != nil {
		return false, err
	}
	if !bytes.Equal(signedBackup, heldBackup) || manifest.OldHome.Declaration != view.backup.Declaration || manifest.Config != view.backup.Config {
		return false, errors.New("this backup is not the one the manifest names")
	}
	if err := requireValidatorRestoreKeys(view); err != nil {
		return false, err
	}
	old := view.declaration.Volumes[0]
	target, err := observeValidatorRestoreTarget(old.StateRoots, manifest.Target.MountPath, manifest.Target.FilesystemUuid, manifest.Target.FilesystemType, manifest.Target.Declaration)
	if err != nil {
		return false, err
	}
	signedTarget, err := json.Marshal(manifest.Target)
	if err != nil {
		return false, err
	}
	heldTarget, err := json.Marshal(target)
	if err != nil {
		return false, err
	}
	// Where the kernel's facts can be read here, they must be the signed ones.
	if mount, uuid, filesystemType, err := dependencies.detectFilesystem(old.StateRoots[0].Path); err == nil &&
		(mount != target.MountPath || uuid != target.FilesystemUuid || filesystemType != target.FilesystemType) {
		heldTarget = nil
	}
	if !bytes.Equal(signedTarget, heldTarget) {
		return false, errors.New("the target differs from the one the manifest names: its roots were recreated or another filesystem is mounted")
	}
	hotkey, err := canonicalAttemptHex32("manifest hotkey", manifest.Hotkey, false)
	if err != nil {
		return false, err
	}
	observation, err := dependencies.observeChain(ctx, view.cfg, hotkey)
	if err != nil {
		return false, fmt.Errorf("chain: %w", err)
	}
	chain := manifest.Chain
	sameSlot := func(a, b *validatorRestoreSlot) bool {
		if a == nil || b == nil {
			return a == nil && b == nil
		}
		return *a == *b
	}
	switch {
	case observation.Block > manifest.ValidThroughNativeBlock:
		return false, fmt.Errorf("the manifest expired at native block %d (now %d): prepare and sign again", manifest.ValidThroughNativeBlock, observation.Block)
	case observation.Block < chain.ObservedBlock:
		return false, fmt.Errorf("the chain read is at block %d, before prepare's %d", observation.Block, chain.ObservedBlock)
	case observation.AccountNonce != chain.AccountNonce:
		return false, fmt.Errorf("the hotkey signed since prepare (account nonce %d, signed %d): a home is running it, or this restore was applied before", observation.AccountNonce, chain.AccountNonce)
	case !sameSlot(validatorRestoreSlotOf(observation.Slot), chain.SourceSlot):
		return false, errors.New("the hotkey's source slot moved since prepare: a home is deciding with it")
	case observation.Slot != nil && observation.Block < observation.Slot.CommitmentBlock+chain.QuietBlocks:
		return false, fmt.Errorf("the hotkey decided less than %d blocks ago", chain.QuietBlocks)
	}
	if relation, err := validatorRestoreRelationOf(view.backup.Head.Current, observation.Slot); err != nil || relation != chain.Relation {
		return false, errors.Join(errors.New("the backup's relation to the chain differs from the signed one"), err)
	}
	receipt, err := encodeValidatorRestoreDocument(&validatorRestoreReceiptFile{Schema: validatorRestoreReceiptSchema, Manifest: manifest, ApprovalSignature: *signature})
	if err != nil {
		return false, err
	}
	declaration, err := bindValidatorRestore(ctx, view, &manifest, receipt, dependencies.random)
	if err != nil {
		return false, fmt.Errorf("binding stopped before the declaration was published; empty the target roots, remove the new declaration's marker and leases if written, and apply again: %w", err)
	}
	fmt.Fprintf(stdout, "restored: %d roots on %s (UUID %s)\ndeclaration: %s\ndeclaration-sha256: %s\n", len(old.StateRoots), target.MountPath, target.FilesystemUuid, declaration.Path, declaration.Sha256)
	if home != nil {
		result := home.StorageResult()
		if _, err := os.Lstat(result); err == nil {
			if err := os.Rename(result, result+".before-restore-"+manifest.Nonce[2:18]); err != nil {
				return false, err
			}
		}
		if err := writeSetupJSON(result, durablevolume.PreparationResult{Schema: durablevolume.PreparationResultSchema,
			Plan: durablevolume.Reference{Path: *manifestPath, Sha256: *manifestDigest}, Declaration: declaration}); err != nil {
			return false, err
		}
	}
	if err := checkValidatorRestoredHome(ctx, configPath, declaration); err != nil {
		return false, fmt.Errorf("the backup is bound, but the home does not open: %w", err)
	}
	if home != nil {
		fmt.Fprintf(stdout, "next: validator run --home=%s\n", home.Root())
	} else {
		fmt.Fprintf(stdout, "next: validator run --config=%s --durable-volumes=%s --durable-volumes-sha256=%s\n", configPath, declaration.Path, declaration.Sha256)
	}
	return false, nil
}

func runValidatorRestoreCheck(ctx context.Context, args []string, stdout io.Writer) (bool, error) {
	flags := newValidatorRestoreFlags("check")
	homePath := flags.String("home", "", "")
	configFlag := flags.String("config", "", "")
	declarationPath := flags.String("durable-volumes", "", "")
	declarationDigest := flags.String("durable-volumes-sha256", "", "")
	if err := flags.Parse(args); err != nil {
		return true, err
	}
	if flags.NArg() != 0 {
		return true, errors.New("check takes the home or --config with --durable-volumes and --durable-volumes-sha256")
	}
	home, configPath, usage, err := resolveValidatorRestoreConfig(*homePath, *configFlag)
	if err != nil {
		return usage, err
	}
	declaration, usage, err := resolveValidatorRestoreDeclaration(home, *declarationPath, *declarationDigest)
	if err != nil {
		return usage, err
	}
	if err := checkValidatorRestoredHome(ctx, configPath, declaration); err != nil {
		return false, err
	}
	fmt.Fprintf(stdout, "home opens: %s under %s\n", configPath, declaration.Path)
	return false, nil
}
