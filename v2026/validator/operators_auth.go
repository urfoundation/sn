// validator auth --operator: the operator comes from the operator list, and
// its network JWT goes to <state_dir>/operators/<domain>/jwt, where
// --all-operators reads it. --hotkey_seed_file signs in with the hotkey
// instead of an auth code or password. Without --operator, auth signs in at
// --api_url and writes ~/.urnetwork/jwt as before.
package validator

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/docopt/docopt-go"
	"github.com/ethereum/go-ethereum/common"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/hotkeyauth"
	"github.com/urfoundation/sn/v2026/operatorlist"
)

// The key every operator list must be signed by; zero is the subnet owner's
// pinned key (operatorlist.MainnetSigner). Only a test replaces it.
var operatorListSigner common.Address

// Where auth signs in and where it writes the network JWT.
type authTarget struct {
	apiUrl string
	// the listed operator's domain, which the hotkey sign-in binds to; empty
	// for a configured or flag api url with no list entry
	operator       string
	jwtPath        string
	hotkeySeedFile string
	expectedHotkey [32]byte
}

// A domain becomes a path only after the list names it, so an unlisted value
// never selects a directory.
func authTargetFromOpts(ctx context.Context, opts docopt.Opts) (authTarget, error) {
	if configPath, provided := opts["--config"].(string); provided {
		if strings.TrimSpace(configPath) == "" {
			return authTarget{}, errors.New("--config requires a nonempty path")
		}
		noIds := optStringList(opts, "--no_id")
		if len(noIds) != 1 {
			return authTarget{}, errors.New("configured authentication requires exactly one --no_id")
		}
		return configuredAuthTarget(configPath, noIds[0])
	}
	domain := optString(opts, "--operator", "")
	if domain == "" {
		jwtPath, err := networkJwtPath()
		if err != nil {
			return authTarget{}, err
		}
		return authTarget{apiUrl: optString(opts, "--api_url", DefaultApiUrl), jwtPath: jwtPath}, nil
	}
	stateDir, err := operatorStateDirFromOpts(opts)
	if err != nil {
		return authTarget{}, err
	}
	listUrl := optString(opts, "--operators-url", operatorlist.DefaultUrl)
	snapshot, err := operatorlist.Load(ctx, operatorlist.RefreshSettings{Url: listUrl, CachePath: filepath.Join(stateDir, "operators.yml"), Signer: operatorListSigner, Log: logOperatorLine})
	if err != nil {
		return authTarget{}, err
	}
	operator, ok := snapshot.List.Operator(domain)
	if !ok {
		return authTarget{}, fmt.Errorf("operator %q is not in the operator list from %s", domain, listUrl)
	}
	// the operator's credentials go only to the endpoints pinned for it
	if _, err := operatorlist.CheckPin(stateDir, operator, snapshot.Signed); err != nil {
		return authTarget{}, err
	}
	return authTarget{apiUrl: operator.ApiUrl, operator: operator.Domain, jwtPath: filepath.Join(operatorlist.DomainStateDir(stateDir, operator.Domain), "jwt")}, nil
}

// Production authentication uses only the configured endpoint, key and token
// path. A directory-list observation can never enroll another production NO.
func configuredAuthTarget(configPath, rawNoId string) (authTarget, error) {
	noId, err := strconv.ParseUint(rawNoId, 10, 64)
	if err != nil || noId == 0 {
		return authTarget{}, errors.New("--no_id must name a positive configured operator id")
	}
	cfg, err := loadReleaseBootstrapCommandConfig(configPath)
	if err != nil {
		return authTarget{}, err
	}
	var expectedHotkey [32]byte
	if isOwnerRecycleProductionConfig(cfg) {
		approved, err := ownerRecycleProductionApproval(cfg)
		if err != nil {
			return authTarget{}, err
		}
		expectedHotkey = approved.Approval.ValidatorHotkey
	}
	for _, operator := range cfg.Operators {
		if operator.NoID == noId {
			return authTarget{apiUrl: operator.APIURL, jwtPath: operator.NetworkJWTFile, hotkeySeedFile: cfg.HotkeySeedFile, expectedHotkey: expectedHotkey}, nil
		}
	}
	return authTarget{}, fmt.Errorf("--no_id=%d is not a configured operator", noId)
}

// The measurement runner's --state_dir resolution.
func operatorStateDirFromOpts(opts docopt.Opts) (string, error) {
	stateDir := optString(opts, "--state_dir", "")
	if stateDir == "" {
		var err error
		if stateDir, err = defaultStateDir(); err != nil {
			return "", err
		}
	}
	stateDir, err := filepath.Abs(expandHome(stateDir))
	if err != nil {
		return "", err
	}
	return filepath.Clean(stateDir), nil
}

// The given --hotkey_seed_file, or "" for the shared docopt placeholder.
func authHotkeySeedFile(opts docopt.Opts) string {
	path := optString(opts, "--hotkey_seed_file", "")
	if strings.HasPrefix(path, "<state_dir>") {
		return ""
	}
	return expandHome(path)
}

func hotkeyAuthJwt(ctx context.Context, apiUrl string, operator string, seedFile string) (string, error) {
	hotkey, err := loadOperatorHotkey(seedFile)
	if err != nil {
		return "", err
	}
	return hotkeySignInJwt(ctx, apiUrl, operator, hotkey)
}

// The network JWT of the hotkey's network on the operator, created at the
// first sign-in. operator is the listed domain the sign-in binds to, or empty
// for an api url with no list entry (hotkeyauth.Settings.Operator).
func hotkeySignInJwt(ctx context.Context, apiUrl string, operator string, hotkey *crv4.Keypair) (string, error) {
	network, err := hotkeyauth.SignIn(ctx, hotkeyauth.Settings{ApiUrl: apiUrl, Operator: operator, Hotkey: hotkey})
	if err != nil {
		return "", err
	}
	if network == nil || network.ByJwt == "" {
		return "", errors.New("the operator's hotkey sign-in has no network JWT")
	}
	return network.ByJwt, nil
}
