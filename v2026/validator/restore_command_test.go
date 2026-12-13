//go:build linux || darwin

// Restore through its public command entry on a real home: a signed
// configuration, storage prepared by the real engine, ledgers opened by the
// production opener, a rendered activation and a decided intent. Mount and
// chain facts are synthetic and scripted; every file, attribute, document and
// signature is real. Each test loses the home's filesystem the way a failed
// disk does: the roots vanish, and the mount comes back with a new UUID.
package validator

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/urfoundation/sn/v2026/clientauth"
	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/internal/durablepath"
	"github.com/urnetwork/connect/v2026/durablesys"
	"github.com/urnetwork/connect/v2026/durablevolume"
	"golang.org/x/sys/unix"
)

const (
	validatorRestoreTestEpoch = uint64(26073)
	validatorRestoreTestBlock = uint64(9410050)
	validatorRestoreTestUuid  = "5678-cdef"
)

// Kernel facts for one mount. Replacing its disk gives the mount a new
// generation and UUID; the old UUID then names no device.
type validatorRestoreTestHost struct {
	stateLock      sync.Mutex
	mounts         []durablevolume.Mount
	uuidDevices    map[string]durablevolume.Device
	filesystem     durablevolume.Filesystem
	filesystemUuid string
}

func newValidatorRestoreTestHost(t *testing.T, volume durablevolume.VolumeSpec) *validatorRestoreTestHost {
	t.Helper()
	var stat unix.Stat_t
	if err := unix.Stat(volume.MountPath, &stat); err != nil {
		t.Fatal(err)
	}
	raw := durablesys.StatDevice(&stat)
	device := durablevolume.Device{Major: unix.Major(raw), Minor: unix.Minor(raw)}
	magicKVs := map[string]int64{"apfs": 0x61706673, "ext4": 0xef53}
	magic, ok := magicKVs[volume.FilesystemType]
	if !ok {
		t.Fatalf("no synthetic magic for %s", volume.FilesystemType)
	}
	return &validatorRestoreTestHost{
		mounts: []durablevolume.Mount{
			{Id: 1, ParentId: 1, Root: "/", Path: "/", Device: durablevolume.Device{Major: device.Major ^ 1, Minor: device.Minor}, FilesystemType: volume.FilesystemType},
			{Id: 7, ParentId: 1, Root: "/", Path: volume.MountPath, Device: device, FilesystemType: volume.FilesystemType},
		},
		uuidDevices:    map[string]durablevolume.Device{volume.FilesystemUuid: device},
		filesystem:     durablevolume.Filesystem{Id: [2]int32{37, 41}, Type: magic, AvailableBytes: 1024 * 1024 * 1024, AvailableInodes: 1024 * 1024},
		filesystemUuid: volume.FilesystemUuid,
	}
}

func (self *validatorRestoreTestHost) Mounts() ([]durablevolume.Mount, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.mounts), nil
}

func (self *validatorRestoreTestHost) DeviceUuid(uuid string) (durablevolume.Device, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	device, ok := self.uuidDevices[uuid]
	if !ok {
		return durablevolume.Device{}, errors.Join(durablevolume.ErrIdentity, errors.New("no device has this filesystem uuid"))
	}
	return device, nil
}

func (self *validatorRestoreTestHost) Filesystem(*os.File) (durablevolume.Filesystem, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.filesystem, nil
}

// The facts detection would report for the mount.
func (self *validatorRestoreTestHost) detect(string) (string, string, string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.mounts[1].Path, self.filesystemUuid, self.mounts[1].FilesystemType, nil
}

func (self *validatorRestoreTestHost) replaceDisk(uuid string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.mounts[1].Id++
	self.filesystem.Id = [2]int32{self.filesystem.Id[0] + 6, self.filesystem.Id[1] + 6}
	self.uuidDevices = map[string]durablevolume.Device{uuid: self.mounts[1].Device}
	self.filesystemUuid = uuid
}

// A scripted finalized chain view of the hotkey.
type validatorRestoreTestChain struct {
	stateLock   sync.Mutex
	observation validatorRestoreChainObservation
}

func (self *validatorRestoreTestChain) observe(_ context.Context, _ *ReleaseConfig, _ [32]byte) (validatorRestoreChainObservation, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	observation := self.observation
	if observation.Slot != nil {
		slot := *observation.Slot
		observation.Slot = &slot
	}
	return observation, nil
}

func (self *validatorRestoreTestChain) set(change func(*validatorRestoreChainObservation)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(&self.observation)
}

// One activated home and everything the restore commands need around it.
type validatorRestoreTestHome struct {
	ctx              context.Context
	host             *validatorRestoreTestHost
	chain            *validatorRestoreTestChain
	dependencies     validatorRestoreDependencies
	storage          *validatorStorageCommandTestFixture
	volume           durablevolume.VolumeSpec
	declaration      durablevolume.Reference
	configPath       string
	cfg              *ReleaseConfig
	scratch          string
	intentBytes      []byte
	evidence         string
	evidenceBytes    []byte
	restoreDirectory string
}

func newValidatorRestoreTestHome(t *testing.T) *validatorRestoreTestHome {
	t.Helper()
	storage := newValidatorStorageCommandTestFixture(t)
	prepared := storage.prepare(t)
	declaration, _ := durablevolume.ReferenceFromContext(prepared)
	config, err := durablevolume.Load(declaration)
	if err != nil {
		t.Fatal(err)
	}
	self := &validatorRestoreTestHome{storage: storage, volume: config.Volumes[0], declaration: declaration,
		configPath: renderValidatorRestoreTestActivation(t, storage, prepared)}
	if self.cfg, err = LoadReleaseConfig(self.configPath); err != nil {
		t.Fatal("rendered home does not load", err)
	}
	if !strings.HasPrefix(self.configPath, storage.root+string(filepath.Separator)) {
		t.Fatal("the rendered configuration is expected inside the runtime root, as a home keeps it")
	}
	// The validator's own opener, as a start does, before anything is retained.
	for _, operator := range self.cfg.Operators {
		ledger, err := NewDiskAttemptLedger(prepared, operator.StateDir, validatorRestoreTestLedgerIdentity(t, self.cfg, operator, storage), self.cfg.Coordinator,
			storage.keys[operator.NoID], self.cfg.EvidenceV2.Bounds.Disk)
		if err != nil {
			t.Fatal("prepared ledger does not open", err)
		}
		if err := ledger.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// A decided intent and one retained evidence file.
	intent := nativeGapBridgeTestIntent(validatorRestoreTestEpoch, "applied")
	intent.Prepared = &crv4.PreparedSubmission{SourceCommitment: &crv4.PreparedSourceCommitment{Hash: releaseHex32([32]byte{0x5c})}}
	intent.FinalizedBlock = validatorRestoreTestBlock
	self.intentBytes, err = marshalAttemptSettlementV2JSON(t.Context(), &steeringIntentFile{Schema: steeringIntentSchema, Current: intent, History: []SteeringIntent{}},
		self.cfg.EvidenceV2.Bounds.IntentFileLimit(), true, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeSteeringIntentFileV2(t.Context(), self.intentBytes, self.cfg.EvidenceV2.Bounds.IntentFileLimit()); err != nil {
		t.Fatal("synthetic intent history is not canonical", err)
	}
	if err := os.WriteFile(filepath.Join(self.cfg.StateDir, "steering-intents.json"), self.intentBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(self.cfg.StateDir, "measurements"), 0o700); err != nil {
		t.Fatal(err)
	}
	self.evidence = filepath.Join(self.cfg.StateDir, "measurements", "retained.json")
	self.evidenceBytes = []byte(`{"retained":"exact bytes survive the restore"}` + "\n")
	if err := os.WriteFile(self.evidence, self.evidenceBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	self.host = newValidatorRestoreTestHost(t, self.volume)
	self.ctx = durablepath.WithHost(t.Context(), self.host)
	self.chain = &validatorRestoreTestChain{observation: validatorRestoreChainObservation{Block: validatorRestoreTestBlock + 2000, Hash: [32]byte{0x77},
		AccountNonce: 41, Slot: &crv4.FinalizedCommitment{Hash: [32]byte{0x5c}, CommitmentBlock: validatorRestoreTestBlock}}}
	settings := defaultValidatorRestoreSettings()
	// A fixed seed: nonces, generations, markers and leases need no secrecy here.
	self.dependencies = validatorRestoreDependencies{settings: settings, observeChain: self.chain.observe, detectFilesystem: self.host.detect,
		random: rand.NewChaCha8([32]byte{0x52, 0x45, 0x53, 0x54})}
	self.scratch = t.TempDir()
	self.restoreDirectory = filepath.Join(self.volume.MountPath, "restored")
	if err := os.Mkdir(self.restoreDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	return self
}

// The ledger identity activation published for an operator.
func validatorRestoreTestLedgerIdentity(t *testing.T, cfg *ReleaseConfig, operator OperatorConfig, storage *validatorStorageCommandTestFixture) AttemptLedgerIdentity {
	t.Helper()
	member := ReleaseActivationMemberV2{NoID: operator.NoID, ValidatorUID: 0}
	copy(member.Activation.VPK[:], storage.keys[operator.NoID].Public().(ed25519.PublicKey))
	return releaseActivationLedgerIdentity(cfg, member)
}

// Activation of the prepared home, as the composed storage test performs it,
// with the rendered configuration inside the runtime root as a home keeps it.
func renderValidatorRestoreTestActivation(t *testing.T, f *validatorStorageCommandTestFixture, ctx context.Context) string {
	t.Helper()
	for _, operator := range f.cfg.Operators {
		if err := clientauth.WriteNetworkTokenWithContext(t.Context(), operator.NetworkJWTFile, "synthetic-network-credential"); err != nil {
			t.Fatal(err)
		}
	}
	members := []ReleaseActivationMemberV2{}
	for _, operator := range f.cfg.Operators {
		member := ReleaseActivationMemberV2{NoID: operator.NoID, ValidatorUID: 0}
		copy(member.Activation.VPK[:], f.keys[operator.NoID].Public().(ed25519.PublicKey))
		members = append(members, member)
	}
	hotkey, err := loadReleaseHotkey(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	genesis, err := parseHash32("synthetic genesis", f.cfg.GenesisHash)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := parseHash32("synthetic policy", f.cfg.PolicyHash)
	if err != nil {
		t.Fatal(err)
	}
	deployment := ReleaseActivationDeploymentV2{DeploymentID: f.cfg.DeploymentID, ChainID: f.cfg.ChainID, GenesisHash: genesis,
		Netuid: f.cfg.Netuid, Coordinator: [20]byte(common.HexToAddress(f.cfg.Coordinator)),
		SettlementVault: [20]byte(common.HexToAddress(f.cfg.SettlementVault)), PolicyHash: policy}
	snapshot := ReleaseActivationSnapshotV2{Epoch: 9, NativeBlock: 101, NativeHash: [32]byte{0x68}, EVMBlock: 200, EVMHash: [32]byte{6}}
	for index := range members {
		member := &members[index]
		if member.Activation, err = BuildFreshReleaseActivationV2(deployment, snapshot, hotkey.PublicKey(), member.NoID, member.Activation.VPK); err != nil {
			t.Fatal(err)
		}
		if member.VPKSignature, member.HotkeySignature, err = SignReleaseActivationV2(member.Activation, hotkey, f.keys[member.NoID]); err != nil {
			t.Fatal(err)
		}
	}
	prepared := ReleaseActivationSetupPreparedV2{Schema: ReleaseActivationSetupPreparedSchemaV2, DeploymentID: f.cfg.DeploymentID,
		ValidatorID: f.cfg.ValidatorID, Netuid: f.cfg.Netuid, PolicyHash: f.cfg.PolicyHash, Epoch: snapshot.Epoch,
		Journal: common.Address{0x33}.Hex(), RuntimeHash: attemptHex32([32]byte{8}),
		Native: ReleaseActivationSetupHeadV2{Number: snapshot.NativeBlock, Hash: attemptHex32(snapshot.NativeHash)},
		EVM:    ReleaseActivationSetupHeadV2{Number: snapshot.EVMBlock, Hash: attemptHex32(snapshot.EVMHash)}, Members: members}
	preparedPath, _ := ReleaseActivationSetupPaths(f.cfg)
	encoded, err := writeReleaseActivationSetupV2(ctx, preparedPath, &prepared, f.cfg.EvidenceV2.Bounds.MaxControlBytes)
	if err != nil {
		t.Fatal(err)
	}
	completed := ReleaseActivationSetupCompletedV2{Schema: ReleaseActivationSetupCompletedSchemaV2,
		PreparedHash: attemptHex32(sha256.Sum256(encoded)), Boundary: ReleaseActivationSetupHeadV2{Number: 260, Hash: attemptHex32([32]byte{7})}}
	var output bytes.Buffer
	setup := &releaseActivationSetup{cfg: f.cfg, output: &output, limit: f.cfg.EvidenceV2.Bounds.MaxControlBytes}
	rendered, err := setup.renderInputs(ctx, &prepared, &completed)
	if err != nil {
		t.Fatal(err)
	}
	activation := filepath.Join(f.root, "activation")
	options := ReleaseProductionSuccessorOptions{RenderedConfigPath: filepath.Join(activation, "validator.yml"),
		SuccessorApprovalPath: filepath.Join(activation, "approval.json"), OriginalAuthorityPath: filepath.Join(activation, "initial-authority.json"),
		ApprovalKeyFile: f.approvalKeyPath}
	successor, err := buildReleaseProductionSuccessor(ctx, f.cfg, f.configPath, rendered, options, nil)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := successor.approvalSignature()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := successor.publish(ctx, signature); err != nil {
		t.Fatal(err)
	}
	return options.RenderedConfigPath
}

func (self *validatorRestoreTestHome) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runValidatorRestoreWith(self.ctx, args, &stdout, &stderr, self.dependencies)
	return code, stdout.String(), stderr.String()
}

// The value of a "name: value" output line.
func validatorRestoreTestValue(t *testing.T, output, name string) string {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		if value, found := strings.CutPrefix(line, name+": "); found {
			return value
		}
	}
	t.Fatalf("output has no %s line:\n%s", name, output)
	return ""
}

// A backup of the stopped home.
func (self *validatorRestoreTestHome) export(t *testing.T, name string) (string, string) {
	t.Helper()
	out := filepath.Join(self.scratch, name)
	code, stdout, stderr := self.run(t, "export", "--config="+self.configPath, "--durable-volumes="+self.declaration.Path,
		"--durable-volumes-sha256="+self.declaration.Sha256, "--out="+out)
	if code != 0 {
		t.Fatalf("export failed: %s", stderr)
	}
	return out, validatorRestoreTestValue(t, stdout, "backup-sha256")
}

// The disk fails: every root vanishes, and the mount returns with a new,
// empty filesystem on which the operator recreates the roots empty.
func (self *validatorRestoreTestHome) loseDisk(t *testing.T) {
	t.Helper()
	for _, root := range self.volume.StateRoots {
		if err := os.RemoveAll(root.Path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(root.Path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	self.host.replaceDisk(validatorRestoreTestUuid)
}

func (self *validatorRestoreTestHome) prepare(t *testing.T, backup, backupDigest string) (string, string, string) {
	t.Helper()
	manifest := filepath.Join(self.scratch, "manifest-"+backupDigest[7:19]+".json")
	code, stdout, stderr := self.run(t, "prepare", "--config="+self.configPath, "--declaration="+filepath.Join(self.restoreDirectory, "volumes-"+backupDigest[7:19]+".json"),
		"--backup="+backup, "--backup-sha256="+backupDigest, "--mount-path="+self.volume.MountPath, "--filesystem-uuid="+validatorRestoreTestUuid,
		"--filesystem-type="+self.volume.FilesystemType, "--out="+manifest)
	if code != 0 {
		t.Fatalf("prepare failed: %s", stderr)
	}
	if validatorRestoreTestValue(t, stdout, "manifest") != manifest {
		t.Fatal("prepare named another manifest")
	}
	return manifest, validatorRestoreTestValue(t, stdout, "manifest-sha256"), stdout
}

// The configured approval key signs, through the command an operator runs.
func (self *validatorRestoreTestHome) sign(t *testing.T, manifest, manifestDigest string) string {
	t.Helper()
	code, stdout, stderr := self.run(t, "sign", "--manifest="+manifest, "--manifest-sha256="+manifestDigest, "--approval-key-file="+self.storage.approvalKeyPath)
	if code != 0 {
		t.Fatalf("sign failed: %s", stderr)
	}
	return strings.TrimSpace(stdout)
}

func (self *validatorRestoreTestHome) applyArgs(backup, backupDigest, manifest, manifestDigest, signature string) []string {
	args := []string{"apply", "--config=" + self.configPath, "--backup=" + backup, "--backup-sha256=" + backupDigest,
		"--manifest=" + manifest, "--manifest-sha256=" + manifestDigest}
	if signature != "" {
		args = append(args, "--approval-signature="+signature)
	}
	return args
}

// Every target root is still empty and no declaration was published.
func (self *validatorRestoreTestHome) requireUnbound(t *testing.T, label string) {
	t.Helper()
	for _, root := range self.volume.StateRoots {
		names, err := os.ReadDir(root.Path)
		if err != nil || len(names) != 0 {
			t.Fatalf("%s wrote into target root %s: %d entries %v", label, root.Path, len(names), err)
		}
	}
	names, err := os.ReadDir(self.restoreDirectory)
	if err != nil || len(names) != 0 {
		t.Fatalf("%s published a declaration: %v %v", label, names, err)
	}
}

// The restored home opens as a start opens it: durable directories under the
// new declaration, ledgers with their rebound checkpoints, the receipt, and
// the exact retained bytes.
func TestValidatorRestoreSignedBackupBindsAndStarts(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	backup, backupDigest := home.export(t, "backup")
	home.loseDisk(t)
	// Clone protection: the old declaration names a filesystem that is gone.
	if release, err := retainReleaseDurableDirectories(durablevolume.WithReference(home.ctx, home.declaration), home.cfg); err == nil {
		release()
		t.Fatal("the old declaration admitted the replaced filesystem")
	}
	manifest, manifestDigest, prepared := home.prepare(t, backup, backupDigest)
	if validatorRestoreTestValue(t, prepared, "relation") != validatorRestoreRelationCurrent {
		t.Fatalf("a backup ending at the slot's write is not current:\n%s", prepared)
	}
	digest, err := os.ReadFile(manifest + ".digest")
	if err != nil || hex.EncodeToString(digest) != validatorRestoreTestValue(t, prepared, "signing-digest") {
		t.Fatal("the digest file is not the printed signing digest", err)
	}
	signature := home.sign(t, manifest, manifestDigest)
	code, stdout, stderr := home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, signature)...)
	if code != 0 {
		t.Fatalf("signed restore was refused: %s", stderr)
	}
	declaration := durablevolume.Reference{Path: validatorRestoreTestValue(t, stdout, "declaration"), Sha256: validatorRestoreTestValue(t, stdout, "declaration-sha256")}
	code, _, stderr = home.run(t, "check", "--config="+home.configPath, "--durable-volumes="+declaration.Path, "--durable-volumes-sha256="+declaration.Sha256)
	if code != 0 {
		t.Fatalf("restored home does not open: %s", stderr)
	}
	restored, err := durablevolume.Load(declaration)
	if err != nil || restored.Volumes[0].FilesystemUuid != validatorRestoreTestUuid {
		t.Fatal("restored declaration does not name the new filesystem", err)
	}
	for path, want := range map[string][]byte{filepath.Join(home.cfg.StateDir, "steering-intents.json"): home.intentBytes, home.evidence: home.evidenceBytes} {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s was not restored byte for byte: %v", path, err)
		}
	}
	cfg, err := LoadReleaseConfig(home.configPath)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := loadValidatorRestoreReceipt(cfg)
	if err != nil || receipt == nil || receipt.relation != validatorRestoreRelationCurrent {
		t.Fatal("the restored state does not hold its verified receipt", err)
	}
	if receipt.admitsSourceSlot(&crv4.FinalizedCommitment{Hash: [32]byte{0x5c}, CommitmentBlock: validatorRestoreTestBlock}) {
		t.Fatal("a current restore admitted a source slot write it does not need")
	}
	// Still clone protected: the old declaration refuses the restored roots.
	if release, err := retainReleaseDurableDirectories(durablevolume.WithReference(home.ctx, home.declaration), cfg); err == nil {
		release()
		t.Fatal("the old declaration admitted the restored roots")
	}
}

// Without the approval key's signature nothing is bound, and a copy made by
// hand is refused by the custody the restore would have rebound.
func TestValidatorRestoreRefusesUnsignedRestoresAndPlainCopies(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	backup, backupDigest := home.export(t, "backup")
	home.loseDisk(t)
	manifest, manifestDigest, _ := home.prepare(t, backup, backupDigest)
	code, _, stderr := home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, "")...)
	if code != 1 || !strings.Contains(stderr, "an unsigned restore is refused") {
		t.Fatalf("an unsigned restore was not refused: %d %s", code, stderr)
	}
	home.requireUnbound(t, "an unsigned restore")
	code, _, stderr = home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, strings.Repeat("ab", 64))...)
	if code != 1 || !strings.Contains(stderr, "does not verify") {
		t.Fatalf("a malformed signature was not refused: %d %s", code, stderr)
	}
	home.requireUnbound(t, "a malformed signature")
	// The backup's files copied by hand into the new filesystem.
	view, err := loadValidatorRestoreBackup(home.ctx, home.configPath, backup, backupDigest, home.dependencies.settings)
	if err != nil {
		t.Fatal(err)
	}
	root := home.volume.StateRoots[0]
	_, err = readValidatorRestoreInventory(validatorRestoreInventoryPath(backup, 0), view.backup.Roots[0].InventorySha256,
		newValidatorRestoreRootScan(root.Path, home.configPath, home.dependencies.settings), func(entry validatorRestoreEntry) error {
			path := filepath.Join(root.Path, entry.Path)
			if entry.Path == "" {
				return nil
			}
			if entry.Kind == "directory" {
				return os.Mkdir(path, 0o700)
			}
			raw, err := os.ReadFile(filepath.Join(validatorRestoreRootDirectory(backup, 0), entry.Path))
			if err != nil {
				return err
			}
			return os.WriteFile(path, raw, os.FileMode(entry.Mode&0o777))
		})
	if err != nil {
		t.Fatal(err)
	}
	if release, err := retainReleaseDurableDirectories(durablevolume.WithReference(home.ctx, home.declaration), home.cfg); err == nil {
		release()
		t.Fatal("the old declaration admitted a plain copy")
	}
	// Even a declaration written by hand for the copy leaves every ledger's
	// custody refusing it.
	generation := bytes.Repeat([]byte{0x61}, durablevolume.RootGenerationBytes)
	if err := unix.Setxattr(root.Path, durablevolume.RootGenerationAttribute, generation, unix.XATTR_CREATE); err != nil {
		t.Fatal(err)
	}
	var stat unix.Stat_t
	if err := unix.Stat(root.Path, &stat); err != nil {
		t.Fatal(err)
	}
	marker, lease := filepath.Join(home.restoreDirectory, "hand.marker"), filepath.Join(home.restoreDirectory, "hand.lease")
	for _, path := range []string{marker, lease} {
		if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	volume := home.volume
	volume.FilesystemUuid, volume.MarkerPath, volume.MarkerSha256 = validatorRestoreTestUuid, marker, validatorRestoreDigest([]byte(marker))
	volume.StateRoots = []durablevolume.StateRootSpec{{Path: root.Path, LeasePath: lease, LeaseSha256: validatorRestoreDigest([]byte(lease)),
		RootInode: uint64(stat.Ino), GenerationSha256: validatorRestoreDigest(generation)}}
	handRaw, err := json.Marshal(durablevolume.Config{Schema: durablevolume.Schema, Volumes: []durablevolume.VolumeSpec{volume}})
	if err != nil {
		t.Fatal(err)
	}
	hand := durablevolume.Reference{Path: filepath.Join(home.restoreDirectory, "hand.json"), Sha256: validatorRestoreDigest(handRaw)}
	if err := os.WriteFile(hand.Path, handRaw, 0o444); err != nil {
		t.Fatal(err)
	}
	ctx := durablevolume.WithReference(home.ctx, hand)
	release, err := retainReleaseDurableDirectories(ctx, home.cfg)
	if err != nil {
		t.Fatal("the hand-written declaration was expected to admit the roots themselves", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	for _, operator := range home.cfg.Operators {
		ledger, err := NewDiskAttemptLedger(ctx, operator.StateDir, validatorRestoreTestLedgerIdentity(t, home.cfg, operator, home.storage), home.cfg.Coordinator,
			home.storage.keys[operator.NoID], home.cfg.EvidenceV2.Bounds.Disk)
		if err == nil {
			ledger.Close()
			t.Fatal("a hand-copied ledger opened without its custody checkpoint")
		}
	}
}

// Only the configured approval key's signature over the exact manifest binds.
func TestValidatorRestoreRefusesAnotherApprovalKeyOrAChangedManifest(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	backup, backupDigest := home.export(t, "backup")
	home.loseDisk(t)
	manifest, manifestDigest, _ := home.prepare(t, backup, backupDigest)
	digest, err := os.ReadFile(manifest + ".digest")
	if err != nil {
		t.Fatal(err)
	}
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x44}, ed25519.SeedSize))
	code, _, stderr := home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, hex.EncodeToString(ed25519.Sign(other, digest)))...)
	if code != 1 || !strings.Contains(stderr, "does not verify") {
		t.Fatalf("another key's signature was not refused: %d %s", code, stderr)
	}
	otherKey := filepath.Join(home.scratch, "other-approval.key")
	if err := os.WriteFile(otherKey, other.Seed(), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := home.run(t, "sign", "--manifest="+manifest, "--manifest-sha256="+manifestDigest, "--approval-key-file="+otherKey); code != 1 || !strings.Contains(stderr, "not the approval signer") {
		t.Fatalf("sign used a key that is not the approval signer: %d %s", code, stderr)
	}
	signature := home.sign(t, manifest, manifestDigest)
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*validatorRestoreManifest){
		"target inode": func(value *validatorRestoreManifest) { value.Target.Roots[0].Inode++ },
		"relation":     func(value *validatorRestoreManifest) { value.Chain.Relation = validatorRestoreRelationStale },
		"expiry":       func(value *validatorRestoreManifest) { value.ValidThroughNativeBlock += 7200 },
		"quiet bound":  func(value *validatorRestoreManifest) { value.Chain.QuietBlocks = 1 },
		"approval key": func(value *validatorRestoreManifest) {
			value.ApprovalSigner = attemptHex32([32]byte(other.Public().(ed25519.PublicKey)))
		},
		"backup head":   func(value *validatorRestoreManifest) { value.Backup.Head.Current.NativeEpoch++ },
		"declaration":   func(value *validatorRestoreManifest) { value.Target.Declaration += ".other" },
		"account nonce": func(value *validatorRestoreManifest) { value.Chain.AccountNonce++ },
	} {
		var changed validatorRestoreManifest
		if err := decodeValidatorRestoreDocument(raw, &changed); err != nil {
			t.Fatal(err)
		}
		change(&changed)
		encoded, err := encodeValidatorRestoreDocument(&changed)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home.scratch, "changed-"+strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(path, encoded, 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := home.run(t, home.applyArgs(backup, backupDigest, path, validatorRestoreDigest(encoded), signature)...)
		if code != 1 || !strings.Contains(stderr, "does not verify") {
			t.Fatalf("a manifest with a changed %s was not refused: %d %s", name, code, stderr)
		}
	}
	home.requireUnbound(t, "a refused manifest")
	if code, _, stderr := home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, signature)...); code != 0 {
		t.Fatalf("the signed manifest was refused after the faults: %s", stderr)
	}
}

// A signature binds one backup and one target: another backup of the same
// home, recreated roots and another filesystem are each refused.
func TestValidatorRestoreRefusesAnotherBackupOrTarget(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	backup, backupDigest := home.export(t, "backup")
	if err := os.WriteFile(filepath.Join(home.cfg.StateDir, "measurements", "later.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	later, laterDigest := home.export(t, "later")
	if laterDigest == backupDigest {
		t.Fatal("two different states exported one backup")
	}
	home.loseDisk(t)
	manifest, manifestDigest, _ := home.prepare(t, backup, backupDigest)
	signature := home.sign(t, manifest, manifestDigest)
	code, _, stderr := home.run(t, home.applyArgs(later, laterDigest, manifest, manifestDigest, signature)...)
	if code != 1 || !strings.Contains(stderr, "not the one the manifest names") {
		t.Fatalf("another backup was not refused: %d %s", code, stderr)
	}
	home.requireUnbound(t, "another backup")
	// The operator recreated a root after signing: another directory.
	root := home.volume.StateRoots[0].Path
	if err := os.Rename(root, root+".signed"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, signature)...)
	if code != 1 || !strings.Contains(stderr, "target differs") {
		t.Fatalf("a recreated target root was not refused: %d %s", code, stderr)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+".signed", root); err != nil {
		t.Fatal(err)
	}
	// Another disk under the same mount.
	home.host.replaceDisk("9abc-def0")
	code, _, stderr = home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, signature)...)
	if code != 1 || !strings.Contains(stderr, "target differs") {
		t.Fatalf("another filesystem was not refused: %d %s", code, stderr)
	}
	home.requireUnbound(t, "another target")
	home.host.replaceDisk(validatorRestoreTestUuid)
	if code, _, stderr := home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, signature)...); code != 0 {
		t.Fatalf("the signed target was refused after the faults: %s", stderr)
	}
}

// A manifest is good until its expiry, and once: a second apply, or any apply
// after the restored home has signed, is refused.
func TestValidatorRestoreRefusesAnExpiredOrReplayedManifest(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	backup, backupDigest := home.export(t, "backup")
	home.loseDisk(t)
	manifest, manifestDigest, _ := home.prepare(t, backup, backupDigest)
	signature := home.sign(t, manifest, manifestDigest)
	var signed validatorRestoreManifest
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := decodeValidatorRestoreDocument(raw, &signed); err != nil {
		t.Fatal(err)
	}
	observed := home.chain.observation.Block
	home.chain.set(func(value *validatorRestoreChainObservation) { value.Block = signed.ValidThroughNativeBlock + 1 })
	code, _, stderr := home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, signature)...)
	if code != 1 || !strings.Contains(stderr, "expired") {
		t.Fatalf("an expired manifest was not refused: %d %s", code, stderr)
	}
	home.requireUnbound(t, "an expired manifest")
	home.chain.set(func(value *validatorRestoreChainObservation) { value.Block = observed + 10 })
	args := home.applyArgs(backup, backupDigest, manifest, manifestDigest, signature)
	if code, _, stderr := home.run(t, args...); code != 0 {
		t.Fatalf("the signed restore was refused: %s", stderr)
	}
	code, _, stderr = home.run(t, args...)
	if code != 1 || !strings.Contains(stderr, "already exists") && !strings.Contains(stderr, "not empty") {
		t.Fatalf("a replayed manifest was not refused: %d %s", code, stderr)
	}
	// The restored home signs. Its target is then emptied in place, so the
	// same roots and declaration path are offered the same manifest again.
	home.chain.set(func(value *validatorRestoreChainObservation) { value.AccountNonce++ })
	for _, root := range home.volume.StateRoots {
		entries, err := os.ReadDir(root.Path)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if err := os.RemoveAll(filepath.Join(root.Path, entry.Name())); err != nil {
				t.Fatal(err)
			}
		}
		if err := unix.Removexattr(root.Path, durablevolume.RootGenerationAttribute); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(home.restoreDirectory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.Remove(filepath.Join(home.restoreDirectory, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
	code, _, stderr = home.run(t, args...)
	if code != 1 || !strings.Contains(stderr, "signed since prepare") {
		t.Fatalf("a manifest was replayed after the restored home signed: %d %s", code, stderr)
	}
	home.requireUnbound(t, "a replay after signing")
}

// A backup older than the hotkey's last decision: without a signed restore it
// holds, as today; with one, exactly the signed write is bridged; a write
// after signing still holds, and a slot that moved before apply is refused.
func TestValidatorRestoreStaleBackupBridgesOnlyTheSignedWrite(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	later := &crv4.FinalizedCommitment{Hash: [32]byte{0x5d}, CommitmentBlock: validatorRestoreTestBlock + 360}
	home.chain.set(func(value *validatorRestoreChainObservation) {
		value.Slot, value.Block, value.AccountNonce = later, later.CommitmentBlock+2000, 42
	})
	backup, backupDigest := home.export(t, "backup")
	home.loseDisk(t)
	manifest, manifestDigest, prepared := home.prepare(t, backup, backupDigest)
	if !strings.HasPrefix(validatorRestoreTestValue(t, prepared, "relation"), validatorRestoreRelationStale) {
		t.Fatalf("a backup behind the slot is not stale:\n%s", prepared)
	}
	signature := home.sign(t, manifest, manifestDigest)
	// The slot moves after signing: a home is still deciding.
	home.chain.set(func(value *validatorRestoreChainObservation) {
		value.Slot = &crv4.FinalizedCommitment{Hash: [32]byte{0x5e}, CommitmentBlock: later.CommitmentBlock + 360}
	})
	code, _, stderr := home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, signature)...)
	if code != 1 || !strings.Contains(stderr, "slot moved") {
		t.Fatalf("a slot that moved after signing was not refused: %d %s", code, stderr)
	}
	home.requireUnbound(t, "a moved slot")
	home.chain.set(func(value *validatorRestoreChainObservation) { value.Slot = later })
	if code, _, stderr := home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, signature)...); code != 0 {
		t.Fatalf("the signed stale restore was refused: %s", stderr)
	}
	cfg, err := LoadReleaseConfig(home.configPath)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := loadValidatorRestoreReceipt(cfg)
	if err != nil || receipt == nil {
		t.Fatal("the stale restore left no verified receipt", err)
	}
	file, err := decodeSteeringIntentFileV2(t.Context(), home.intentBytes, cfg.EvidenceV2.Bounds.IntentFileLimit())
	if err != nil {
		t.Fatal(err)
	}
	current := file.Current
	approved := func(uint64) bool { return true }
	native := validatorRestoreTestEpoch + 40
	if refusal := releaseNativeGapOwnEdgeRefusalRestored(true, current, native, approved, later, nil); refusal != nativeGapEdgeSourceSlot {
		t.Fatalf("without a signed restore the stale state did not hold: %q", refusal)
	}
	if refusal := releaseNativeGapOwnEdgeRefusalRestored(true, current, native, approved, later, receipt); refusal != "" {
		t.Fatalf("the signed stale restore did not bridge: %q", refusal)
	}
	moved := &crv4.FinalizedCommitment{Hash: [32]byte{0x5e}, CommitmentBlock: later.CommitmentBlock + 360}
	if refusal := releaseNativeGapOwnEdgeRefusalRestored(true, current, native, approved, moved, receipt); refusal != nativeGapEdgeSourceSlot {
		t.Fatalf("a write after signing was bridged: %q", refusal)
	}
	other := *current
	other.SubnetEpoch++
	if refusal := releaseNativeGapOwnEdgeRefusalRestored(true, &other, native, approved, later, receipt); refusal != nativeGapEdgeSourceSlot {
		t.Fatalf("the receipt bridged from another decision than the backup's: %q", refusal)
	}
	if refusal := releaseNativeGapOwnEdgeRefusalRestored(true, current, validatorRestoreTestEpoch+releaseNativeGapOwnEdgeMaximumEpochs+1, approved, later, receipt); refusal != nativeGapEdgeTooLong {
		t.Fatalf("the receipt lifted the gap bound: %q", refusal)
	}
}

// Before each commit the validator requires the source slot to hold a write
// it can account for. A home revived beside a restored one, either side,
// stops there instead of racing.
func TestValidatorRestoreFencesASecondHomeAtTheSourceSlot(t *testing.T) {
	m := newSourceRoleMirrorTestV2(t)
	m.steerer.sourceRolePredecessorV2 = nil
	zero := make([]byte, 96)
	decision := func(hash [32]byte, block uint64) *SteeringIntent {
		return &SteeringIntent{Status: "applied", FinalizedBlock: block, Prepared: &crv4.PreparedSubmission{SourceCommitment: &crv4.PreparedSourceCommitment{Hash: releaseHex32(hash)}}}
	}
	backupLast := decision([32]byte{0x6e, 0x01}, m.headNumber-1)
	oldLater := [32]byte{0x6e, 0x02}
	m.setHeadSlot(t, oldLater, m.headNumber)
	if err := m.check(t, zero, m.head, backupLast); err == nil || !strings.Contains(err.Error(), "unretained write") {
		t.Fatalf("a stale state committed over the old home's later write: %v", err)
	}
	m.steerer.restoreReceipt = &validatorRestoreReceipt{relation: validatorRestoreRelationStale, slotHash: oldLater, slotAt: m.headNumber}
	if err := m.check(t, zero, m.head, backupLast); err != nil {
		t.Fatalf("the signed stale restore could not commit over the write it names: %v", err)
	}
	// Someone decided after signing: the old home is alive.
	m.setHeadSlot(t, [32]byte{0x6e, 0x03}, m.headNumber)
	if err := m.check(t, zero, m.head, backupLast); err == nil || !strings.Contains(err.Error(), "unretained write") {
		t.Fatalf("the restored home committed beside a live home: %v", err)
	}
	// A current restore's receipt admits no write at all.
	m.setHeadSlot(t, oldLater, m.headNumber)
	m.steerer.restoreReceipt.relation = validatorRestoreRelationCurrent
	if err := m.check(t, zero, m.head, backupLast); err == nil {
		t.Fatal("a current restore admitted an unretained write")
	}
	// The old home comes back after the restored home committed.
	m.steerer.restoreReceipt = nil
	restoredWrite := [32]byte{0x6e, 0x04}
	m.setHeadSlot(t, restoredWrite, m.headNumber)
	oldHomeLast := decision(oldLater, m.headNumber-1)
	if err := m.check(t, zero, m.head, oldHomeLast); err == nil || !strings.Contains(err.Error(), "unretained write") {
		t.Fatalf("the old home committed after the restored home: %v", err)
	}
	if err := m.check(t, zero, m.head, decision(restoredWrite, m.headNumber)); err != nil {
		t.Fatalf("the restored home could not continue from its own write: %v", err)
	}
}

// A running validator holds its roots, so a hot copy cannot be exported; and
// custody this restore cannot rebind is refused when the backup is taken, as
// is a root past the entry bound, each with a message that names it.
func TestValidatorRestoreExportRefusesARunningHomeUnknownCustodyAndTooManyEntries(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	ctx := durablevolume.WithReference(home.ctx, home.declaration)
	release, err := retainReleaseDurableDirectories(ctx, home.cfg)
	if err != nil {
		t.Fatal(err)
	}
	export := func(name string) (int, string) {
		code, _, stderr := home.run(t, "export", "--config="+home.configPath, "--durable-volumes="+home.declaration.Path,
			"--durable-volumes-sha256="+home.declaration.Sha256, "--out="+filepath.Join(home.scratch, name))
		if _, err := os.Lstat(filepath.Join(home.scratch, name)); code != 0 && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a refused export left %s behind", name)
		}
		return code, stderr
	}
	if code, stderr := export("hot"); code != 1 || !strings.Contains(stderr, "stop the validator before export") {
		t.Fatalf("export of a running home was not refused: %d %s", code, stderr)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	custody := filepath.Join(home.cfg.StateDir, "custody")
	if err := os.Mkdir(custody, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ProviderAttemptPublicationNamespaceAttribute, ProviderAttemptRequestAttribute, "user.urnetwork.native-journal-custody",
		attemptLedgerCustodyAttribute, durablevolume.PreparationAttribute, "user.urnetwork.snapshot.not-a-digest"} {
		if err := unix.Setxattr(custody, name, []byte(`{"schema":"synthetic"}`), unix.XATTR_CREATE); err != nil {
			t.Fatal(err)
		}
		code, stderr := export("custody")
		if code != 1 || !strings.Contains(stderr, name) {
			t.Fatalf("custody %s the restore cannot rebind was exported: %d %s", name, code, stderr)
		}
		if err := unix.Removexattr(custody, name); err != nil {
			t.Fatal(err)
		}
	}
	home.dependencies.settings.MaxEntries = 8
	if code, stderr := export("crowded"); code != 1 || !strings.Contains(stderr, "more than 8 entries") {
		t.Fatalf("a root past the entry bound was exported: %d %s", code, stderr)
	}
}

// A snapshot head written by the mainnet tooling stays in the backup, is named
// in the manifest the owner signs, and is not written to the restored home.
func TestValidatorRestoreKeepsSnapshotHeadsInTheBackupOnly(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	members := filepath.Join(home.cfg.StateDir, "successor")
	if err := os.Mkdir(members, 0o700); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("mainnet-successor-local-members/.successor-local-members.json"))
	name := validatorRestoreSnapshotAttributePrefix + hex.EncodeToString(digest[:])
	head := []byte(`{"directory_inode":1,"members":[]}`)
	if err := unix.Setxattr(members, name, head, unix.XATTR_CREATE); err != nil {
		t.Fatal(err)
	}
	backup, backupDigest := home.export(t, "backup")
	home.loseDisk(t)
	manifest, manifestDigest, prepared := home.prepare(t, backup, backupDigest)
	if !strings.Contains(prepared, "not restored: "+members+" "+name) {
		t.Fatalf("prepare did not name the custody it will not restore:\n%s", prepared)
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var signed validatorRestoreManifest
	if err := decodeValidatorRestoreDocument(raw, &signed); err != nil {
		t.Fatal(err)
	}
	if len(signed.Backup.UnrestoredCustody) != 1 || signed.Backup.UnrestoredCustody[0] != (validatorRestoreCustody{Path: members, Name: name, Sha256: validatorRestoreDigest(head)}) {
		t.Fatalf("the manifest does not name the unrestored custody: %+v", signed.Backup.UnrestoredCustody)
	}
	if code, _, stderr := home.run(t, home.applyArgs(backup, backupDigest, manifest, manifestDigest, home.sign(t, manifest, manifestDigest))...); code != 0 {
		t.Fatalf("a backup with a snapshot head was not restored: %s", stderr)
	}
	if _, err := os.Stat(members); err != nil {
		t.Fatal("the directory itself was not restored", err)
	}
	if n, err := unix.Getxattr(members, name, make([]byte, 4096)); err == nil || n > 0 {
		t.Fatal("a snapshot head was written to the restored home")
	}
}

// Snapshot heads are dropped only because the validator never reads them:
// no validator source imports the package that writes and reads them.
func TestValidatorRestoreUnrestoredCustodyIsNeverReadByTheValidator(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	files := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(files, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			if strings.Contains(spec.Path.Value, "internal/durablehead") {
				t.Fatalf("%s imports durablehead: snapshot heads in a home may matter to the validator, so the restore must rebind them", path)
			}
		}
	}
}

// A copy is checked byte for byte, including files that ride along.
func TestValidatorRestoreVerifyChecksEveryByte(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	backup, backupDigest := home.export(t, "backup")
	if code, _, stderr := home.run(t, "verify", "--config="+home.configPath, "--backup="+backup, "--backup-sha256="+backupDigest); code != 0 {
		t.Fatalf("a fresh backup does not verify: %s", stderr)
	}
	retained := filepath.Join(validatorRestoreRootDirectory(backup, 0), strings.TrimPrefix(home.evidence, home.volume.StateRoots[0].Path+string(filepath.Separator)))
	raw, err := os.ReadFile(retained)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(raw)
	changed[len(changed)-1] = 'x'
	if err := os.WriteFile(retained, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := home.run(t, "verify", "--config="+home.configPath, "--backup="+backup, "--backup-sha256="+backupDigest); code != 1 || !strings.Contains(stderr, "differs from its inventory") {
		t.Fatalf("a changed file verified: %d %s", code, stderr)
	}
	if err := os.WriteFile(retained, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(validatorRestoreRootDirectory(backup, 0), "extra.json")
	if err := os.WriteFile(extra, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := home.run(t, "verify", "--config="+home.configPath, "--backup="+backup, "--backup-sha256="+backupDigest); code != 1 || !strings.Contains(stderr, "does not name") {
		t.Fatalf("an extra file verified: %d %s", code, stderr)
	}
}

// A home restores through its own paths: its run configuration and storage
// result in, a new declaration in config/storage and a new result out, which
// validator run --home then reads.
func TestValidatorRestoreHomeRestoresThroughItsOwnPaths(t *testing.T) {
	home := newValidatorRestoreTestHome(t)
	homeRoot := filepath.Dir(home.storage.root)
	if (validatorHome{root: homeRoot}).RunConfig() != home.configPath {
		t.Fatal("the fixture's runtime root is not laid out as a home")
	}
	storageDirectory := filepath.Join(homeRoot, "config", "storage")
	if err := os.MkdirAll(storageDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeSetupJSON(filepath.Join(storageDirectory, "result.json"), durablevolume.PreparationResult{Schema: durablevolume.PreparationResultSchema,
		Plan: home.declaration, Declaration: home.declaration}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(home.scratch, "backup")
	code, stdout, stderr := home.run(t, "export", "--home="+homeRoot, "--out="+out)
	if code != 0 {
		t.Fatalf("home export failed: %s", stderr)
	}
	backupDigest := validatorRestoreTestValue(t, stdout, "backup-sha256")
	home.loseDisk(t)
	manifest := filepath.Join(home.scratch, "manifest.json")
	code, stdout, stderr = home.run(t, "prepare", "--home="+homeRoot, "--backup="+out, "--backup-sha256="+backupDigest,
		"--mount-path="+home.volume.MountPath, "--filesystem-uuid="+validatorRestoreTestUuid, "--filesystem-type="+home.volume.FilesystemType, "--out="+manifest)
	if code != 0 {
		t.Fatalf("home prepare failed: %s", stderr)
	}
	manifestDigest := validatorRestoreTestValue(t, stdout, "manifest-sha256")
	signature := home.sign(t, manifest, manifestDigest)
	code, stdout, stderr = home.run(t, "apply", "--home="+homeRoot, "--backup="+out, "--backup-sha256="+backupDigest,
		"--manifest="+manifest, "--manifest-sha256="+manifestDigest, "--approval-signature="+signature)
	if code != 0 {
		t.Fatalf("home apply failed: %s", stderr)
	}
	declaration, err := readSetupStorageDeclaration(validatorHome{root: homeRoot})
	if err != nil || declaration.Path != validatorRestoreTestValue(t, stdout, "declaration") || filepath.Dir(declaration.Path) != storageDirectory {
		t.Fatal("the home's storage result does not name the restored declaration", err)
	}
	if code, _, stderr := home.run(t, "check", "--home="+homeRoot); code != 0 {
		t.Fatalf("the restored home does not open through its own paths: %s", stderr)
	}
	if !strings.Contains(stdout, "next: validator run --home="+homeRoot) {
		t.Fatalf("apply did not name the home's run:\n%s", stdout)
	}
}
