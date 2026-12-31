//go:build linux || darwin

// A restore rebinds one backed-up home to one new, empty filesystem
// (RESTORE.md). Its only authority is the configured approval key's signature
// over a manifest that names the old home, the backup's state head, the target
// and the chain as observed. The manifest grants nothing by itself: apply
// checks every field again, and at run time a verified receipt admits only the
// one source slot write the owner signed for a stale backup.
//
// Documents are canonical JSON (two-space indent, field order as declared,
// one final newline), so a decoded document re-encodes to its exact bytes and
// every pin covers exactly what a person reviewed.
package validator

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urnetwork/connect/v2026/durablevolume"
)

const (
	validatorRestoreBackupSchema   = "urnetwork-validator-restore-backup-v1"
	validatorRestoreManifestSchema = "urnetwork-validator-restore-manifest-v1"
	validatorRestoreReceiptSchema  = "urnetwork-validator-restore-receipt-v1"
	// The approval key signs SHA-256 of this domain and the canonical manifest
	// without its final newline, as raw bytes, like the other approvals.
	validatorRestoreSignatureDomain = "urnetwork-validator-restore-approval-signature-v1\n"
	// Beside native-gap-edges.json in the state directory.
	validatorRestoreReceiptName = "restore-receipt.json"
	// Backup, manifest and receipt documents. A head names a few files per
	// ledger and segment, far below this.
	validatorRestoreDocumentMaximumBytes = 4 * 1024 * 1024
)

// A backup's last decision against the hotkey's source commitment slot.
const (
	// No decided intent, and the slot is empty.
	validatorRestoreRelationFresh = "fresh"
	// The slot holds exactly the backup's last decision.
	validatorRestoreRelationCurrent = "current"
	// The slot holds a later write: the hotkey decided after the backup.
	validatorRestoreRelationStale = "stale"
)

// Policy for prepare and apply. The chosen values are copied into the manifest
// the owner signs, so a later change cannot alter a signed restore.
type validatorRestoreSettings struct {
	// Blocks that must pass after the source slot's write before a restore
	// binds. A running home decides every native epoch of 360 blocks, so two
	// epochs without a decision mean no home is signing.
	QuietBlocks uint64
	// Blocks after the observed finalized block through which a signed manifest
	// applies: about a day of 12-second blocks, time to sign offline, short
	// enough that an unused manifest expires.
	ValidForBlocks uint64
	// Entries one root may hold. A home gains a few dozen files every native
	// epoch, tens of thousands a month; four million leaves wide room for a
	// home's whole approval window. A larger root is refused, never cut short.
	MaxEntries uint64
	// Bytes one root may hold: the history budget and the ledger and scratch
	// bounds fit well inside.
	MaxBytes uint64
	// Directory depth below a root.
	MaxDepth uint64
}

func defaultValidatorRestoreSettings() *validatorRestoreSettings {
	return &validatorRestoreSettings{QuietBlocks: 720, ValidForBlocks: 7200, MaxEntries: 4 * 1000 * 1000, MaxBytes: 1024 * 1024 * 1024 * 1024, MaxDepth: 32}
}

// The validator a backup, manifest or receipt belongs to, from its signed
// configuration and approval.
type validatorRestoreIdentity struct {
	ChainId      uint64 `json:"chain_id"`
	GenesisHash  string `json:"genesis_hash"`
	Netuid       uint16 `json:"netuid"`
	DeploymentId string `json:"deployment_id"`
	ValidatorId  uint64 `json:"validator_id"`
	Hotkey       string `json:"hotkey"`
}

// One retained file the head names, by its absolute path in the home.
type validatorRestoreFile struct {
	Path   string `json:"path"`
	Bytes  uint64 `json:"bytes"`
	Sha256 string `json:"sha256"`
}

// The decided intent a backup ends with.
type validatorRestoreIntent struct {
	NativeEpoch             uint64 `json:"native_epoch"`
	Status                  string `json:"status"`
	MeasurementArtifactHash string `json:"measurement_artifact_hash"`
	SourceCommitmentHash    string `json:"source_commitment_hash"`
	FinalizedBlock          uint64 `json:"finalized_block"`
}

// One operator ledger's acknowledged head, from its custody checkpoint.
type validatorRestoreLedger struct {
	NoId      uint64            `json:"no_id"`
	Directory string            `json:"directory"`
	Committed AttemptLedgerHead `json:"committed"`
	Pending   bool              `json:"pending"`
}

// The state a backup holds: the intent history's file and segments, its
// current intent, and every ledger's head.
type validatorRestoreHead struct {
	Intents  *validatorRestoreFile    `json:"intents"`
	Segments []validatorRestoreFile   `json:"segments"`
	Current  *validatorRestoreIntent  `json:"current"`
	Ledgers  []validatorRestoreLedger `json:"ledgers"`
}

// One declared root in a backup. Its inventory's name follows from the
// root's index; the whole file is pinned by SHA-256.
type validatorRestoreBackupRoot struct {
	Path            string `json:"path"`
	Entries         uint64 `json:"entries"`
	Bytes           uint64 `json:"bytes"`
	InventorySha256 string `json:"inventory_sha256"`
}

// backup.json. Its SHA-256 is the backup's identity. The identity and
// approval signer come from the old host's fully loaded configuration, whose
// exact bytes Config pins.
type validatorRestoreBackup struct {
	Schema string `json:"schema"`
	validatorRestoreIdentity
	ApprovalSigner string                       `json:"approval_signer"`
	Config         durablevolume.Reference      `json:"config"`
	Declaration    durablevolume.Reference      `json:"declaration"`
	Roots          []validatorRestoreBackupRoot `json:"roots"`
	Head           validatorRestoreHead         `json:"head"`
	// Custody kept in the backup that a restore does not write.
	UnrestoredCustody []validatorRestoreCustody `json:"unrestored_custody"`
}

type validatorRestoreOldHome struct {
	Declaration durablevolume.Reference `json:"declaration"`
}

type validatorRestoreManifestBackup struct {
	Sha256            string                    `json:"sha256"`
	Head              validatorRestoreHead      `json:"head"`
	UnrestoredCustody []validatorRestoreCustody `json:"unrestored_custody"`
}

// A target root is the old root's absolute path on the new filesystem, empty,
// with the inode it had when prepare observed it.
type validatorRestoreTargetRoot struct {
	Path  string `json:"path"`
	Inode uint64 `json:"inode"`
}

type validatorRestoreTarget struct {
	MountPath      string                       `json:"mount_path"`
	FilesystemUuid string                       `json:"filesystem_uuid"`
	FilesystemType string                       `json:"filesystem_type"`
	Roots          []validatorRestoreTargetRoot `json:"roots"`
	Declaration    string                       `json:"declaration"`
}

// The hotkey's source commitment slot: the source hash and the block that
// wrote it.
type validatorRestoreSlot struct {
	Hash            string `json:"hash"`
	CommitmentBlock uint64 `json:"commitment_block"`
}

type validatorRestoreChain struct {
	ObservedBlock uint64                `json:"observed_block"`
	ObservedHash  string                `json:"observed_hash"`
	AccountNonce  uint64                `json:"account_nonce"`
	SourceSlot    *validatorRestoreSlot `json:"source_slot"`
	Relation      string                `json:"relation"`
	QuietBlocks   uint64                `json:"quiet_blocks"`
}

// What the approval key signs.
type validatorRestoreManifest struct {
	Schema string `json:"schema"`
	validatorRestoreIdentity
	ApprovalSigner          string                         `json:"approval_signer"`
	Config                  durablevolume.Reference        `json:"config"`
	OldHome                 validatorRestoreOldHome        `json:"old_home"`
	Backup                  validatorRestoreManifestBackup `json:"backup"`
	Target                  validatorRestoreTarget         `json:"target"`
	Chain                   validatorRestoreChain          `json:"chain"`
	Nonce                   string                         `json:"nonce"`
	ValidThroughNativeBlock uint64                         `json:"valid_through_native_block"`
}

// restore-receipt.json: the applied manifest and its signature.
type validatorRestoreReceiptFile struct {
	Schema            string                   `json:"schema"`
	Manifest          validatorRestoreManifest `json:"manifest"`
	ApprovalSignature string                   `json:"approval_signature"`
}

// The canonical bytes of a restore document.
func encodeValidatorRestoreDocument(value any) ([]byte, error) {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

// Strict decoding: no unknown field, no trailing data, and the bytes must be
// the canonical encoding of what they decode to.
func decodeValidatorRestoreDocument(encoded []byte, value any) error {
	if len(encoded) == 0 || len(encoded) > validatorRestoreDocumentMaximumBytes {
		return errors.New("restore document is empty or exceeds its bound")
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.Join(errors.New("restore document has trailing data"), err)
	}
	canonical, err := encodeValidatorRestoreDocument(value)
	if err != nil || !bytes.Equal(canonical, encoded) {
		return errors.Join(errors.New("restore document is not canonical JSON: two-space indent, schema field order, one final newline"), err)
	}
	return nil
}

// The 32 bytes the approval key signs, over the canonical manifest bytes.
func validatorRestoreSigningDigest(manifest []byte) [32]byte {
	body := bytes.TrimSuffix(manifest, []byte("\n"))
	return sha256.Sum256(append([]byte(validatorRestoreSignatureDomain), body...))
}

// The identity and approval signer of a signed production configuration. The
// hotkey comes from the approval, so no key file is read.
func validatorRestoreIdentityOf(cfg *ReleaseConfig) (validatorRestoreIdentity, [32]byte, [32]byte, error) {
	if cfg == nil || !isOwnerRecycleProductionConfig(cfg) {
		return validatorRestoreIdentity{}, [32]byte{}, [32]byte{}, errors.New("restore needs a signed production configuration")
	}
	envelope, err := ownerRecycleProductionApproval(cfg)
	if err != nil {
		return validatorRestoreIdentity{}, [32]byte{}, [32]byte{}, err
	}
	selection := productionEconomicSelection(cfg)
	if selection == nil {
		return validatorRestoreIdentity{}, [32]byte{}, [32]byte{}, errors.New("restore configuration has no approval signer")
	}
	signer, err := canonicalAttemptHex32("restore approval signer", selection.Signer, false)
	if err != nil {
		return validatorRestoreIdentity{}, [32]byte{}, [32]byte{}, err
	}
	hotkey := envelope.Approval.ValidatorHotkey
	if hotkey == ([32]byte{}) {
		return validatorRestoreIdentity{}, [32]byte{}, [32]byte{}, errors.New("restore configuration's approval names no validator hotkey")
	}
	identity := validatorRestoreIdentity{ChainId: cfg.ChainID, GenesisHash: cfg.GenesisHash, Netuid: cfg.Netuid, DeploymentId: cfg.DeploymentID,
		ValidatorId: cfg.ValidatorID, Hotkey: releaseHex32(hotkey)}
	return identity, hotkey, signer, nil
}

// The signature must verify under the configuration's own approval signer.
// A key the manifest names is compared, never trusted.
func verifyValidatorRestoreSignature(signer [32]byte, manifest []byte, signatureHex string) error {
	if signatureHex == "" {
		return errors.New("restore needs the approval key's signature (--approval-signature); an unsigned restore is refused")
	}
	signature, err := decodeReleaseProductionSuccessorSignature(signatureHex)
	if err != nil {
		return err
	}
	digest := validatorRestoreSigningDigest(manifest)
	if !ed25519.Verify(signer[:], digest[:], signature) {
		return errors.New("--approval-signature does not verify the restore manifest under the configured approval key")
	}
	return nil
}

// Checks a decoded manifest belongs to this configuration before anything
// else reads it.
func (self *validatorRestoreManifest) requireIdentity(identity validatorRestoreIdentity, signer [32]byte) error {
	if self.Schema != validatorRestoreManifestSchema {
		return errors.New("restore manifest schema differs")
	}
	if self.validatorRestoreIdentity != identity {
		return fmt.Errorf("restore manifest names chain %d, deployment %q, validator %d, hotkey %s; the configuration has chain %d, deployment %q, validator %d, hotkey %s",
			self.ChainId, self.DeploymentId, self.ValidatorId, self.Hotkey, identity.ChainId, identity.DeploymentId, identity.ValidatorId, identity.Hotkey)
	}
	if self.ApprovalSigner != releaseHex32(signer) {
		return errors.New("restore manifest names another approval signer than the configuration")
	}
	switch self.Chain.Relation {
	case validatorRestoreRelationFresh, validatorRestoreRelationCurrent, validatorRestoreRelationStale:
	default:
		return errors.New("restore manifest relation is unknown")
	}
	if (self.Chain.SourceSlot == nil) != (self.Chain.Relation == validatorRestoreRelationFresh) {
		return errors.New("restore manifest relation and source slot disagree")
	}
	return nil
}

// A verified receipt: what the owner signed about the chain when the backup
// was bound. Nil admits nothing.
type validatorRestoreReceipt struct {
	relation string
	current  *validatorRestoreIntent
	slotHash [32]byte
	slotAt   uint64
}

// Reads restore-receipt.json from the state directory. Absent is ordinary; a
// present receipt that does not verify under the configured approval signer
// refuses startup rather than admitting or dropping its slot.
func loadValidatorRestoreReceipt(cfg *ReleaseConfig) (*validatorRestoreReceipt, error) {
	if cfg == nil {
		return nil, errors.New("restore receipt has no configuration")
	}
	// A configuration without a state directory has no restored state.
	if cfg.StateDir == "" {
		return nil, nil
	}
	if !filepath.IsAbs(cfg.StateDir) {
		return nil, errors.New("restore receipt has no absolute state directory")
	}
	path := filepath.Join(cfg.StateDir, validatorRestoreReceiptName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("restore receipt: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > validatorRestoreDocumentMaximumBytes {
		return nil, errors.New("restore receipt is not a bounded regular file")
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("restore receipt: %w", err)
	}
	var file validatorRestoreReceiptFile
	if err := decodeValidatorRestoreDocument(encoded, &file); err != nil {
		return nil, fmt.Errorf("restore receipt: %w", err)
	}
	if file.Schema != validatorRestoreReceiptSchema {
		return nil, errors.New("restore receipt schema differs")
	}
	identity, _, signer, err := validatorRestoreIdentityOf(cfg)
	if err != nil {
		return nil, fmt.Errorf("restore receipt: %w", err)
	}
	if err := file.Manifest.requireIdentity(identity, signer); err != nil {
		return nil, fmt.Errorf("restore receipt: %w", err)
	}
	manifest, err := encodeValidatorRestoreDocument(&file.Manifest)
	if err != nil {
		return nil, err
	}
	if err := verifyValidatorRestoreSignature(signer, manifest, file.ApprovalSignature); err != nil {
		return nil, fmt.Errorf("restore receipt: %w", err)
	}
	receipt := &validatorRestoreReceipt{relation: file.Manifest.Chain.Relation, current: file.Manifest.Backup.Head.Current}
	if slot := file.Manifest.Chain.SourceSlot; slot != nil {
		if receipt.slotHash, err = canonicalAttemptHex32("restore receipt source slot", slot.Hash, false); err != nil {
			return nil, err
		}
		receipt.slotAt = slot.CommitmentBlock
	}
	return receipt, nil
}

// Only a stale restore admits a write its history lacks, and only the exact
// write the owner signed: the same hash at the same block.
func (self *validatorRestoreReceipt) admitsSourceSlot(observed *crv4.FinalizedCommitment) bool {
	return self != nil && self.relation == validatorRestoreRelationStale && observed != nil && self.slotAt != 0 &&
		observed.Hash == self.slotHash && observed.CommitmentBlock == self.slotAt
}

// The bridge edge from the backup's last decision over the signed write.
func (self *validatorRestoreReceipt) admitsGapEdge(current *SteeringIntent, observed *crv4.FinalizedCommitment) bool {
	return self.admitsSourceSlot(observed) && current != nil && self.current != nil &&
		current.SubnetEpoch == self.current.NativeEpoch && current.MeasurementArtifactHash == self.current.MeasurementArtifactHash
}

// "sha256:<hex>" of exact bytes, the spelling of every restore pin.
func validatorRestoreDigest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:])
}

// The 32-byte source hash in the spelling intents and receipts use.
func validatorRestoreSlotOf(observed *crv4.FinalizedCommitment) *validatorRestoreSlot {
	if observed == nil {
		return nil
	}
	return &validatorRestoreSlot{Hash: releaseHex32(observed.Hash), CommitmentBlock: observed.CommitmentBlock}
}

// Path containment on whole segments; every absolute path is within "/".
func validatorRestoreWithin(parent, path string) bool {
	if parent == string(filepath.Separator) {
		return filepath.IsAbs(path)
	}
	return path == parent || strings.HasPrefix(path, parent+string(filepath.Separator))
}
