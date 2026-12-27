package main

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	minerpkg "github.com/urfoundation/sn/v2026/miner"
	validatorpkg "github.com/urfoundation/sn/v2026/validator"
	"github.com/urnetwork/server/v2026/controller"
	"github.com/urnetwork/server/v2026/model"
	"gopkg.in/yaml.v3"
)

// Every simulated source must resolve into BestAvailable's US candidate pool
// without changing the raw address used for /29 diversity accounting.
func TestOperatorSimulationSiteSettingsLocateEveryLoopbackPeerInUS(t *testing.T) {
	encoded, err := yaml.Marshal(operatorSimulationSiteSettings())
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		EnvVars     map[string]string `yaml:"env_vars"`
		IPOverrides []struct {
			Subnet      string  `yaml:"subnet"`
			CountryCode string  `yaml:"country_code"`
			Country     string  `yaml:"country"`
			Region      string  `yaml:"region"`
			City        string  `yaml:"city"`
			Latitude    float64 `yaml:"latitude"`
			Longitude   float64 `yaml:"longitude"`
			Timezone    string  `yaml:"timezone"`
			Hosting     bool    `yaml:"hosting"`
			Privacy     bool    `yaml:"privacy"`
			Virtual     bool    `yaml:"virtual"`
		} `yaml:"ip_overrides"`
	}
	if err := yaml.Unmarshal(encoded, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.EnvVars["URNETWORK_ST_PROFILE"] != "testnet" || len(settings.IPOverrides) != 1 {
		t.Fatalf("simulation settings = %+v", settings)
	}
	override := settings.IPOverrides[0]
	prefix, err := netip.ParsePrefix(override.Subnet)
	if err != nil {
		t.Fatal(err)
	}
	if override.CountryCode != "us" || override.Country != "United States" || override.Region == "" || override.City == "" || override.Latitude == 0 || override.Longitude == 0 || override.Timezone == "" || override.Hosting || override.Privacy || override.Virtual {
		t.Fatalf("simulation location is not a complete clean US candidate: %+v", override)
	}
	for miner := 1; miner <= 1_000; miner++ {
		address, parseErr := netip.ParseAddr(minerTestEgressSourceIP(miner))
		if parseErr != nil || !prefix.Contains(address) {
			t.Fatalf("miner %d source %q is outside simulation override %s: %v", miner, address, prefix, parseErr)
		}
	}
	if !prefix.Contains(netip.MustParseAddr("127.0.0.1")) {
		t.Fatal("validator and internal API loopback peer is outside simulation override")
	}
}

func TestRenderOperatorBlobConfigUsesConfiguredArtifactPrefix(t *testing.T) {
	cfg := testResolvedConfig(t)
	cfg.Config.Artifacts.MinioPrefix = "blob/sim-testnet-light/${deployment_id}"
	vault := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vault, "main"), 0o700); err != nil {
		t.Fatal(err)
	}
	source := []byte("authority: minio.example:23900\ntls: true\nbucket: blob\naccess_key: test-access\nsecret_key: test-secret\n")
	if err := atomicWrite(filepath.Join(vault, "main", "minio.yml"), source, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Repos.Vault = vault
	destination := filepath.Join(t.TempDir(), "minio.yml")
	if err := renderOperatorBlobConfig(cfg, 2, destination); err != nil {
		t.Fatal(err)
	}
	var rendered renderedOperatorBlobConfig
	if err := strictYAML(destination, &rendered); err != nil {
		t.Fatal(err)
	}
	want, err := operatorArtifactPrefix(cfg.Config, 2)
	if err != nil {
		t.Fatal(err)
	}
	if rendered.Prefix != want || rendered.Authority != "minio.example:23900" || !rendered.TLS || rendered.Bucket != "blob" {
		t.Fatalf("rendered light artifact store = %+v, want prefix %q", rendered, want)
	}
}

// Private mode follows block cadence within the supported range; public mode
// reserves the remaining shared request budget for settlement and claims.
func TestWorkloadPollSecondsFitOperationalRPCMode(t *testing.T) {
	cfg := testResolvedConfig(t)
	cfg.Public.Chain.ExpectedBlockSeconds = 12
	if got := validatorPollSeconds(cfg); got != 15 {
		t.Fatalf("12-second chain poll = %d, want 15", got)
	}
	cfg.Public.Chain.ExpectedBlockSeconds = 30
	if got := validatorPollSeconds(cfg); got != 30 {
		t.Fatalf("30-second chain poll = %d, want 30", got)
	}
	cfg.Public.Chain.ExpectedBlockSeconds = 90
	if got := validatorPollSeconds(cfg); got != 60 {
		t.Fatalf("long chain poll = %d, want supported maximum 60", got)
	}
	if got := claimPollSeconds(cfg); got != 10 {
		t.Fatalf("private claim poll = %d, want 10", got)
	}
	cfg.OperationalRPCMode = rpcModePublicOverride
	if got := validatorPollSeconds(cfg); got != 60 {
		t.Fatalf("public validator poll = %d, want 60", got)
	}
	if got := claimPollSeconds(cfg); got != 60 {
		t.Fatalf("public claim poll = %d, want 60", got)
	}
}

func TestFinalSemanticDeploymentBoundaryRuntimeConfigsAreAcceptedByReleaseLoaders(t *testing.T) {
	t.Parallel()
	testRuntimeConfigsAcceptedByReleaseLoaders(t, false)
}

func TestProvisionalRuntimeConfigsAllowUnsignedTestnetWallet(t *testing.T) {
	t.Parallel()
	testRuntimeConfigsAcceptedByReleaseLoaders(t, true)
}

func testRuntimeConfigsAcceptedByReleaseLoaders(t *testing.T, provisional bool) {
	t.Helper()
	cfg := testResolvedConfig(t)
	if provisional {
		// Provisional namespace reuse requires the original V2 setup. Use
		// the existing launch fixture's explicit provisioning template.
		cfg = runtimeEvidenceLaunchConfigTest(t)
	}
	// Explicit owned test capacity, never a fallback for the live profile.
	budget, err := requiredRuntimeClientKeyUploadBudget(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Config.Artifacts.AttemptUpload = &budget
	// Exercise real rendering without reading the developer's platform assets,
	// wallet or vault. These inert sources belong only to this test owner.
	cfg.Repos.PlatformConfig = testOperatorConfigSources(t)
	cfg.Repos.Vault = filepath.Join(t.TempDir(), "vault")
	sourceFiles := []struct{ name, contents string }{
		// st/pg are overwritten by the renderer, but their source inventory
		// entries are required by the exact runtime-file manifest.
		{name: "local/st.yml", contents: "profile: fixture-overwritten\n"},
		{name: "local/pg.yml", contents: "authority: fixture-overwritten.invalid\n"},
		{name: "local/provider_egress.yml", contents: "ingest_secret: fixture-must-not-survive\n"},
		{name: "main/minio.yml", contents: "authority: fixture.invalid:23900\ntls: true\nbucket: blob\naccess_key: fixture-access\nsecret_key: fixture-secret\n"},
	}
	for _, source := range sourceFiles {
		path := filepath.Join(cfg.Repos.Vault, filepath.FromSlash(source.name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source.contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Authority = "http://127.0.0.1:9944"
	cfg.OperationalRPCMode = rpcModePublicOverride
	cfg.Public.Chain.EVMPublicReadEndpoint = "https://test.chain.opentensor.ai"
	stateDir := t.TempDir()
	if !provisional {
		configureRuntimeEvidenceV2Test(t, cfg, stateDir)
	}
	roles, err := BuildRoleSecrets(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for label, client := range roles.Clients {
		client.ClientIDHex = strings.Repeat("01", 16)
		roles.Clients[label] = client
	}
	for i := 1; i <= cfg.Config.Topology.Miners; i++ {
		state := filepath.Join(stateDir, "runtime", "miner-"+strconv.Itoa(i), "state")
		if err := os.MkdirAll(state, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, fixture := range []struct{ name, contents string }{
			{name: "jwt", contents: "fixture-network-jwt\n"},
			{name: ".provider.jwt", contents: fmt.Sprintf("fixture-provider-jwt-miner-%d\n", i)},
			{name: ".provider.key", contents: strings.Repeat("01", 32) + "\n"},
		} {
			// These are immutable prerequisites, not the rendered outputs whose
			// production atomic-write path this test exercises below.
			if err := os.WriteFile(filepath.Join(state, fixture.name), []byte(fixture.contents), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	reserved := prepareRuntimeReservedRenderTest(t, cfg, stateDir, roles)
	deployment := reserved.deployment
	if provisional {
		retainRuntimeEvidenceLaunchInputsTest(t, cfg, stateDir, roles, reserved.plan)
		cfg.provisionalResume = &provisionalResumeState{Record: &provisionalResumeRecord{Provisional: true, PlanHash: reserved.plan.PlanHash}}
	}
	expectedEvidence, err := runtimeEvidenceV2ResolvedConfig(cfg, stateDir)
	if err != nil {
		t.Fatalf("fixture has no retained activation inputs: %v", err)
	}
	var expectedActivationContexts []validatorpkg.ReleaseEvidenceV2File
	if provisional {
		for _, validator := range expectedEvidence.Config.ValidatorEvidenceV2 {
			for _, operator := range validator.Evidence.Operators {
				expectedActivationContexts = append(expectedActivationContexts, operator.Context)
			}
		}
		if len(expectedActivationContexts) != cfg.Config.Topology.Operators*cfg.Config.Topology.Validators {
			t.Fatal("provisional fixture omitted an authenticated retained activation context")
		}
	}
	expectedReservedUploads, err := runtimeReservedAttemptUploads(cfg, stateDir, &deployment)
	if err != nil {
		t.Fatalf("fixture has no retained upload authority: %v", err)
	}
	if err := RenderRuntimeConfigs(cfg, stateDir, roles); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyRuntimeConfigManifest(cfg, stateDir); err != nil {
		t.Fatalf("rendered runtime manifest: %v", err)
	}
	if err := validateOperatorConfigOverlays(cfg, stateDir); err != nil {
		t.Fatalf("runtime config escaped its private source owner: %v", err)
	}
	for _, source := range sourceFiles {
		path := filepath.Join(cfg.Repos.Vault, filepath.FromSlash(source.name))
		data, err := os.ReadFile(path)
		if err != nil || string(data) != source.contents {
			t.Fatalf("rendering changed private source %s: %v", source.name, err)
		}
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
			t.Fatalf("private source %s lost its regular 0600 owner: %v", source.name, err)
		}
	}
	for operator := 1; operator <= cfg.Config.Topology.Operators; operator++ {
		root := filepath.Join(stateDir, "runtime", "operator-"+strconv.Itoa(operator))
		var blob renderedOperatorBlobConfig
		if err := strictYAML(filepath.Join(root, "vault", "minio.yml"), &blob); err != nil {
			t.Fatal(err)
		}
		prefix, err := operatorArtifactPrefix(cfg.Config, operator)
		if err != nil || blob.Authority != "fixture.invalid:23900" || !blob.TLS || blob.Bucket != "blob" || blob.AccessKey != "fixture-access" || blob.SecretKey != "fixture-secret" || blob.Prefix != prefix {
			t.Fatalf("operator %d did not retain its inert scoped object-store input: %+v %v", operator, blob, err)
		}
		var coordinatorSettings struct {
			DeployBlock                  uint64                                    `yaml:"testnet-deploy-block"`
			AttemptUpload                *model.StAttemptUploadBudget              `yaml:"testnet-attempt-upload"`
			MainnetAttemptUpload         *model.StAttemptUploadBudget              `yaml:"attempt_upload"`
			ReservedAttemptUpload        *controller.StReservedAttemptUploadConfig `yaml:"testnet-reserved-attempt-upload"`
			MainnetReservedAttemptUpload *controller.StReservedAttemptUploadConfig `yaml:"reserved_attempt_upload"`
		}
		encoded, err := os.ReadFile(filepath.Join(root, "vault", "st.yml"))
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(encoded, &coordinatorSettings); err != nil {
			t.Fatalf("operator %d coordinator config: %v", operator, err)
		}
		if coordinatorSettings.DeployBlock != deployment.CoordinatorEventStartBlock {
			t.Fatalf("operator %d event start=%d, want %d", operator, coordinatorSettings.DeployBlock, deployment.CoordinatorEventStartBlock)
		}
		if coordinatorSettings.AttemptUpload == nil || *coordinatorSettings.AttemptUpload != *cfg.Config.Artifacts.AttemptUpload || coordinatorSettings.MainnetAttemptUpload != nil {
			t.Fatalf("operator %d did not render its exact testnet-only attempt upload budget", operator)
		}
		expectedReserved := expectedReservedUploads[operator-1]
		if coordinatorSettings.ReservedAttemptUpload == nil || !reflect.DeepEqual(*coordinatorSettings.ReservedAttemptUpload, expectedReserved) || coordinatorSettings.MainnetReservedAttemptUpload != nil {
			t.Fatalf("operator %d did not render its exact approved protected staging capacity and authority", operator)
		}
		admission := coordinatorSettings.ReservedAttemptUpload.Admission
		if !slices.Equal(admission.ActivationContexts, expectedActivationContexts) || admission.ProvisionalSeededDiscoveryOnly != provisional || admission.ProvisionalRetainedContextAuthority != provisional {
			t.Fatalf("operator %d staging authority differs from its retained activation inputs and mode", operator)
		}
		if admission.Deployment.DeploymentBlock > reserved.creation.BlockNumber {
			t.Fatal("renderer omitted the retained creation boundary")
		}
		path := filepath.Join(root, "config", "provider_egress_probe.yml")
		var settings struct {
			Enabled bool `yaml:"enabled"`
		}
		if err := strictYAML(path, &settings); err != nil {
			t.Fatalf("operator %d provider egress probe config: %v", operator, err)
		}
		info, err := os.Lstat(path)
		mode := os.FileMode(0)
		if info != nil {
			mode = info.Mode()
		}
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || settings.Enabled {
			t.Fatalf("operator %d provider egress probe isolation mode=%v settings=%+v err=%v", operator, mode, settings, err)
		}
		// the copied credential is gone, and the simulator's own evidence
		// secret is in its place
		var credential struct {
			IngestSecret string `yaml:"ingest_secret"`
		}
		credentialPath := filepath.Join(root, "vault", "provider_egress.yml")
		if err := strictYAML(credentialPath, &credential); err != nil || credential.IngestSecret != operatorEvidenceSecret(cfg, operator) {
			t.Fatalf("operator %d holds no evidence secret of the simulator's own: %v", operator, err)
		}
		if info, err := os.Lstat(credentialPath); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
			t.Fatalf("operator %d evidence secret is not a private regular file: %v", operator, err)
		}
	}
	for i := 1; i <= cfg.Config.Topology.Validators; i++ {
		path := filepath.Join(stateDir, "runtime", "validator-"+strconv.Itoa(i), "validator.yml")
		loaded, err := validatorpkg.LoadReleaseConfig(path)
		if err != nil {
			t.Fatalf("validator %d rendered config: %v", i, err)
		}
		if !reflect.DeepEqual(loaded.EvidenceV2, expectedEvidence.Config.ValidatorEvidenceV2[i-1].Evidence) {
			t.Fatal("rendered validator changed explicit V2 bounds or references")
		}
		if len(loaded.Operators) != cfg.Config.Topology.Operators || loaded.PolicyHash != cfg.PolicyHash || loaded.Policy.ProductionCadence.EpochBlocks != 360 || loaded.Policy.Settlement.CloseGraceBlocks != 5 || loaded.PollSeconds != validatorPollSeconds(cfg) {
			t.Fatalf("validator %d config incomplete: %+v", i, loaded)
		}
		if loaded.DeployBlock != deployment.CoordinatorEventStartBlock {
			t.Fatalf("validator %d event start=%d, want %d", i, loaded.DeployBlock, deployment.CoordinatorEventStartBlock)
		}
		if len(loaded.RPC) != 1 || loaded.RPC[0] != "http://"+workloadRPCAuthority() || len(loaded.Substrate) != 1 || loaded.Substrate[0] != "ws://"+workloadSubstrateRPCAuthority() {
			t.Fatalf("validator %d bypasses the simulator-owned RPC proxy: rpc=%v substrate=%v", i, loaded.RPC, loaded.Substrate)
		}
		wantControlled := controlledNOIDsForValidator(i)
		if len(loaded.ControlledNOIDs) != len(wantControlled) || (len(wantControlled) != 0 && loaded.ControlledNOIDs[0] != wantControlled[0]) {
			t.Fatalf("validator %d controlled NOs = %v, want %v", i, loaded.ControlledNOIDs, wantControlled)
		}
		for _, operator := range loaded.Operators {
			if operator.APIURL != cfg.OperatorAPIOrigins[int(operator.NoID)-1] {
				t.Fatalf("validator %d operator %d changed its approved API origin", i, operator.NoID)
			}
			wantConnectURL := "ws://" + operatorConnectHostIP(int(operator.NoID)) + ":" + strconv.Itoa(19080+int(operator.NoID))
			if operator.ConnectURL != wantConnectURL {
				t.Fatalf("validator %d operator %d connect URL = %q, want %q", i, operator.NoID, operator.ConnectURL, wantConnectURL)
			}
		}
	}
	for swarm := 1; swarm <= cfg.Config.Topology.MinerSwarmProcesses; swarm++ {
		path := filepath.Join(stateDir, "runtime", "miner-swarm-"+strconv.Itoa(swarm), "swarm.json")
		loaded, err := minerpkg.LoadProviderSwarmConfig(path)
		if err != nil {
			t.Fatalf("provider swarm %d rendered config: %v", swarm, err)
		}
		for _, member := range loaded.Members {
			miner, parseErr := strconv.Atoi(strings.TrimPrefix(member.ID, "miner-"))
			if parseErr != nil || miner < 1 || miner > cfg.Config.Topology.Miners {
				t.Fatalf("provider swarm %d member id = %q", swarm, member.ID)
			}
			operator := operatorForMiner(cfg, miner)
			if member.WalletSeedFile != minerPayoutSeedPath(stateDir, miner) || member.Wallet != roles.Substrate[fmt.Sprintf("miner-%d-payout", miner)].SS58 {
				t.Fatalf("provider %s changed its provisioned payout seed or wallet", member.ID)
			}
			if member.APIURL != cfg.OperatorAPIOrigins[operator-1] {
				t.Fatalf("provider %s changed its approved API origin", member.ID)
			}
			wantConnectURL := "ws://" + operatorConnectHostIP(operator) + ":" + strconv.Itoa(19080+operator)
			if member.ConnectURL != wantConnectURL {
				t.Fatalf("provider %s connect URL = %q, want %q", member.ID, member.ConnectURL, wantConnectURL)
			}
			if member.DNSPumpHost != operatorConnectHostIP(operator) {
				t.Fatalf("provider %s DNS pump host = %q, want provisioned ingress %q", member.ID, member.DNSPumpHost, operatorConnectHostIP(operator))
			}
		}
	}
	for i := 1; i <= cfg.Config.Topology.Miners; i++ {
		path := filepath.Join(stateDir, "runtime", "miner-"+strconv.Itoa(i), "claim-daemon.yml")
		loaded, err := minerpkg.LoadClaimDaemonConfig(path)
		if err != nil {
			t.Fatalf("miner %d claim daemon rendered config: %v", i, err)
		}
		if loaded.LookbackEpochs == 0 || len(loaded.RPC) != 1 || loaded.RPC[0] != "http://"+workloadRPCAuthority() || loaded.JWTFile == "" || loaded.PollSeconds != claimPollSeconds(cfg) {
			t.Fatalf("miner %d claim config incomplete: %+v", i, loaded)
		}
		wantJWT := filepath.Join(stateDir, "runtime", "miner-"+strconv.Itoa(i), "state", ".provider.jwt")
		if loaded.JWTFile != wantJWT {
			t.Fatalf("miner %d claim selects %q instead of its own frozen provider identity %q", i, loaded.JWTFile, wantJWT)
		}
		jwtBytes, err := os.ReadFile(loaded.JWTFile)
		if err != nil || string(jwtBytes) != fmt.Sprintf("fixture-provider-jwt-miner-%d\n", i) {
			t.Fatalf("miner %d claim selected a shared network or another provider credential: %v", i, err)
		}
		operator := operatorForMiner(cfg, i)
		if loaded.APIURL != cfg.OperatorAPIOrigins[operator-1] {
			t.Fatalf("miner %d claim daemon changed its approved API origin", i)
		}
		wantKey := filepath.Join(stateDir, "secrets", "operator-"+strconv.Itoa(operator)+"-claim-relayer.key")
		if loaded.KeyFile != wantKey {
			t.Fatalf("miner %d claim key = %q, want %q", i, loaded.KeyFile, wantKey)
		}
		keyBytes, readErr := os.ReadFile(wantKey)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if strings.TrimSpace(string(keyBytes)) != "0x"+roles.EVM["operator-"+strconv.Itoa(operator)+"-claim-relayer"].PrivateKeyHex {
			t.Fatalf("miner %d does not use its operator-scoped claim relayer", i)
		}
	}
	for operator := 1; operator <= cfg.Config.Topology.Operators; operator++ {
		path := filepath.Join(stateDir, "runtime", "claim-relayer-"+strconv.Itoa(operator), "swarm.json")
		loaded, err := minerpkg.LoadClaimSwarmConfig(path)
		if err != nil {
			t.Fatalf("operator %d claim swarm rendered config: %v", operator, err)
		}
		wantMembers := 0
		for miner := 1; miner <= cfg.Config.Topology.Miners; miner++ {
			if operatorForMiner(cfg, miner) == operator {
				wantMembers++
			}
		}
		if len(loaded.Members) != wantMembers || loaded.ListenAddress != "127.0.0.1:"+strconv.Itoa(22080+operator) {
			t.Fatalf("operator %d claim swarm = %+v, want %d members", operator, loaded, wantMembers)
		}
	}
	stPath := filepath.Join(stateDir, "runtime", "operator-1", "vault", "st.yml")
	b, err := os.ReadFile(stPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, "testnet-coordinator-address") || !strings.Contains(text, "testnet-deposit-tiers") || !strings.Contains(text, "rate_numerator_rao_per_gib") || !strings.Contains(text, workloadRPCAuthority()) || strings.Contains(text, cfg.Authority) || strings.Contains(text, "\ndeposit_key:") || strings.Contains(text, "\nops_key:") {
		t.Fatalf("operator st config did not stay testnet-scoped:\n%s", text)
	}
	var st map[string]any
	if err := strictYAML(stPath, &st); err != nil {
		t.Fatal(err)
	}
	if st["testnet-public-rpc-url"] != cfg.Public.Chain.EVMPublicReadEndpoint {
		t.Fatalf("operator public testnet RPC = %v, want %q", st["testnet-public-rpc-url"], cfg.Public.Chain.EVMPublicReadEndpoint)
	}
	if unsigned, ok := st["testnet-wallet-allow-unsigned"]; !ok || unsigned != provisional {
		t.Fatalf("operator unsigned testnet wallet policy = %v, present=%t, provisional=%t", unsigned, ok, provisional)
	}
	for _, key := range []string{"public_rpc_url", "wallet_allow_unsigned"} {
		if _, ok := st[key]; ok {
			t.Fatalf("operator testnet config contains mainnet key %q", key)
		}
	}
	minio, err := os.ReadFile(filepath.Join(stateDir, "runtime", "operator-1", "vault", "minio.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(minio), "blob/sim-testnet/"+cfg.Config.Deployment.DeploymentID+"/operator-1") {
		t.Fatalf("operator MinIO prefix is not deployment-isolated: %s", minio)
	}
	plan, err := loadPersistedPlan(cfg, stateDir)
	if err != nil || plan.PlanHash != reserved.plan.PlanHash {
		t.Fatalf("rendering changed its actual approved setup plan: %v", err)
	}
}

// Missing or non-canonical manifest endpoints fail before host values or
// partially rendered state can influence an operator.
func TestRenderRuntimeConfigsRejectInvalidPublicRPCWithoutHostFallback(t *testing.T) {
	t.Setenv("BRINGYOUR_SUBTENSOR_HOSTNAME", "host-private-rpc.example:9944")
	t.Setenv("URNETWORK_TESTNET_PUBLIC_RPC_URL", "https://host-public-rpc.example")
	for _, endpoint := range []string{"", " https://test.chain.opentensor.ai"} {
		cfg := testResolvedConfig(t)
		cfg.Public.Chain.EVMPublicReadEndpoint = endpoint
		stateDir := t.TempDir()
		err := RenderRuntimeConfigs(cfg, stateDir, nil)
		if err == nil || !strings.Contains(err.Error(), "public testnet EVM RPC URL") {
			t.Errorf("manifest public RPC %q used a host fallback: %v", endpoint, err)
		}
		if _, err := os.Lstat(filepath.Join(stateDir, "runtime")); !os.IsNotExist(err) {
			t.Errorf("invalid public RPC %q mutated runtime state: %v", endpoint, err)
		}
	}
}

func TestOperatorEnvironmentUsesDiscoveredPlatformConfig(t *testing.T) {
	cfg := testResolvedConfig(t)
	cfg.Repos.PlatformConfig = filepath.Join(t.TempDir(), "portable-config")
	stateDir := t.TempDir()
	t.Setenv("WARP_DOMAIN", "host-value-must-not-leak.example")
	env := operatorBaseEnv(cfg, stateDir, 1, "127.0.0.11")
	want := operatorConfigHome(stateDir, 1)
	if env["WARP_CONFIG_HOME"] != want {
		t.Fatalf("WARP_CONFIG_HOME = %q, want %q", env["WARP_CONFIG_HOME"], want)
	}
	if env["WARP_ENV"] != operatorEnvironment(1) || env["WARP_ENV"] == "local" {
		t.Fatalf("operator environment lost its isolated non-local identity: %q", env["WARP_ENV"])
	}
	if env["URNETWORK_ST_PROFILE"] != "testnet" || env["URNETWORK_SIM_TESTNET"] != "1" {
		t.Fatalf("operator environment lost its explicit simulator scope: %+v", env)
	}
	if env["WARP_DOMAIN"] != "bringyour.com" {
		t.Fatalf("operator inherited host WARP_DOMAIN: %q", env["WARP_DOMAIN"])
	}
	if env["BRINGYOUR_SUBTENSOR_HOSTNAME"] != workloadRPCAuthority() {
		t.Fatalf("operator bypasses workload RPC proxy: %q", env["BRINGYOUR_SUBTENSOR_HOSTNAME"])
	}
}

// A copied production credential is removed because disabled workers and API
// ingest routes need no shared secret in the simulation runtime.
func TestRenderOperatorProviderEgressProbeIsolationRemovesCopiedCredential(t *testing.T) {
	root := t.TempDir()
	secretPath := filepath.Join(root, "vault", "provider_egress.yml")
	if err := atomicWrite(secretPath, []byte("ingest_secret: must-not-survive\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := renderOperatorProviderEgressProbeIsolation(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(secretPath); !os.IsNotExist(err) {
		t.Fatalf("copied provider egress credential survived isolation: %v", err)
	}
	path := filepath.Join(root, "config", "provider_egress_probe.yml")
	var settings struct {
		Enabled bool `yaml:"enabled"`
	}
	if err := strictYAML(path, &settings); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	mode := os.FileMode(0)
	if info != nil {
		mode = info.Mode()
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || settings.Enabled {
		t.Fatalf("provider egress probe isolation mode=%v settings=%+v err=%v", mode, settings, err)
	}
}

// A directory or symlink cannot be mistaken for the optional copied secret
// and then escape the immutable runtime inventory.
func TestRenderOperatorProviderEgressProbeIsolationRejectsNonRegularCredential(t *testing.T) {
	tests := []struct {
		name string
		make func(string) error
	}{
		{name: "directory", make: func(path string) error { return os.MkdirAll(path, 0o700) }},
		{name: "symlink", make: func(path string) error {
			target := filepath.Join(filepath.Dir(filepath.Dir(path)), "foreign-secret")
			if err := os.WriteFile(target, []byte("secret\n"), 0o600); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			return os.Symlink(target, path)
		}},
	}
	for _, test := range tests {
		root := t.TempDir()
		path := filepath.Join(root, "vault", "provider_egress.yml")
		if err := test.make(path); err != nil {
			t.Fatal(err)
		}
		err := renderOperatorProviderEgressProbeIsolation(root)
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("%s provider egress credential was accepted: %v", test.name, err)
		}
		if _, err := os.Lstat(filepath.Join(root, "config", "provider_egress_probe.yml")); !os.IsNotExist(err) {
			t.Errorf("%s provider egress credential failure still rendered config: %v", test.name, err)
		}
	}
}

func TestOperatorVerifyConfigRotatesWithoutDroppingHistoricalKey(t *testing.T) {
	cfg := testResolvedConfig(t)
	type key struct {
		ServerKeyID int    `yaml:"server_key_id"`
		Seed        string `yaml:"seed"`
	}
	decode := func(rotated bool) ([]key, map[byte]string) {
		b, public, err := operatorVerifyConfig(cfg, 1, rotated)
		if err != nil {
			t.Fatal(err)
		}
		var value struct {
			Keys []key `yaml:"keys"`
		}
		if err := yaml.Unmarshal(b, &value); err != nil {
			t.Fatal(err)
		}
		return value.Keys, public
	}
	initial, initialPublic := decode(false)
	rotated, rotatedPublic := decode(true)
	if len(initial) != 1 || initial[0].ServerKeyID != 0 || len(initialPublic) != 1 {
		t.Fatalf("initial keys = %+v public=%v", initial, initialPublic)
	}
	if len(rotated) != 2 || rotated[0].ServerKeyID != 1 || rotated[1].ServerKeyID != 0 || rotated[1].Seed != initial[0].Seed || rotated[0].Seed == rotated[1].Seed || rotatedPublic[0] != initialPublic[0] || rotatedPublic[1] == "" {
		t.Fatalf("rotated keys = %+v public=%v", rotated, rotatedPublic)
	}
}
