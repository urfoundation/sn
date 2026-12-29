package miner

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/proxy"
	"golang.org/x/term"

	"github.com/docopt/docopt-go"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"

	"github.com/urfoundation/sn/v2026/clientauth"
	"github.com/urfoundation/sn/v2026/operatorlist"
)

const DefaultApiUrl = "https://api.bringyour.com"
const DefaultConnectUrl = "wss://connect.bringyour.com"

// this value is set via the linker, e.g.
// -ldflags "-X main.Version=$WARP_VERSION-$WARP_VERSION_CODE"
var Version string

func init() {
	// debug.SetGCPercent(10)

	initGlog()

	// initPprof()
}

func initGlog() {
	flag.Set("logtostderr", "true")
	flag.Set("stderrthreshold", "INFO")
	flag.Set("v", "0")
}

// mainUsage returns the docopt usage string. Package-level (rather than
// inline in `main`) so tests can parse argv against the real usage.
// Docopt needs two spaces between an option declaration and its description.
func mainUsage() string {
	return fmt.Sprintf(
		`Connect provider.

The default URLs are:
    api_url: %s
    connect_url: %s

A network saved with "provider choose_network" replaces these defaults;
"provider choose_network --show" prints the network actually in effect.
"provide --all-operators" ignores both and mines every operator in the
operator list, by default %[3]s.

Usage:
    provider setup [--auth-code-file=<path>] [--yes] [--no-service] [--system] [-v...]
    provider status [--json] [-v...]
    provider doctor [-v...]
    provider service install [--system [--as=<user>]] [-v...]
    provider service uninstall [--system] [-v...]
    provider service (start | stop | restart | status) [--system] [-v...]
    provider service logs [--follow] [--system] [-v...]
    provider update [--check | --status | --on | --off | --auto] [-v...]
    provider check-release (--probe | --release=<version> --name=<file_name> --file=<path> --sums=<path> [--sig=<path>] [--sigs=<path>]) [-v...]
    provider auth ([<auth_code>] | --user_auth=<user_auth> [--password=<password>]) [-f]
    	[--api_url=<api_url>]
    	[--max-memory=<mem>]
    	[-v...]
    provider auth --operator=<domain> ([<auth_code>] | --user_auth=<user_auth> [--password=<password>] | --hotkey_seed_file=<path>) [-f]
        [--operators-url=<url>]
        [-v...]
    provider provide --all-operators [--operators-url=<url>] [--operators-refresh=<duration>]
        [--auto-register --hotkey_seed_file=<path> | --hotkey_seed_file=<path>]
        [--port=<port>] [--max-memory=<mem>] [--allow-client-registration]
        [--no-port-mapping] [--no-fleet-auto-sign]
        [--max-share-speed=<mbps>] [--monthly-share-limit=<size>]
        [-v...]
    provider operators [--operators-url=<url>] [-v...]
    provider provide [--port=<port>]
		[--close-report-domain=<path>]
		[--whole-work-capture=<path> --whole-work-capture-sha256=<hash>]
		[--require-whole-work-capture]
		[--original-contract-capture=<path> --original-contract-capture-sha256=<hash>]
		[--require-original-contract-capture]
		[--allow-client-registration | --adopt-legacy-provider-key]
		[--quarantine-rejected-sign-in]
        [--no-port-mapping] [--no-fleet-auto-sign]
        [--api_url=<api_url>]
        [--connect_url=<connect_url>]
        [--wallet=<coldkey_ss58> [--provider-jwt=<path>] [--wallet-from-epoch=<epoch> --wallet-through-epoch=<epoch>] [--coldkey_seed_file=<path> | --message=<text> --signature=<hex>]]
		[--test-egress-source-ip=<source_ip>]
        [--max-memory=<mem>]
        [--max-share-speed=<mbps>] [--monthly-share-limit=<size>]
        [--pprof=<addr>]
        [-v...]
    provider auth-provide ([<auth_code>] | --user_auth=<user_auth> [--password=<password>]) [-f]
		[--close-report-domain=<path>]
		[--whole-work-capture=<path> --whole-work-capture-sha256=<hash>]
		[--require-whole-work-capture]
		[--original-contract-capture=<path> --original-contract-capture-sha256=<hash>]
		[--require-original-contract-capture]
		[--allow-client-registration | --adopt-legacy-provider-key]
		[--no-fleet-auto-sign]
    	[--port=<port>]
        [--no-port-mapping]
        [--api_url=<api_url>]
        [--connect_url=<connect_url>]
        [--wallet=<coldkey_ss58> [--provider-jwt=<path>] [--wallet-from-epoch=<epoch> --wallet-through-epoch=<epoch>] [--coldkey_seed_file=<path> | --message=<text> --signature=<hex>]]
		[--test-egress-source-ip=<source_ip>]
        [--max-memory=<mem>]
        [--max-share-speed=<mbps>] [--monthly-share-limit=<size>]
        [--pprof=<addr>]
        [-v...]
    provider wallet set <coldkey_ss58> [--provider-jwt=<path> | --legacy-network-wallet] [--wallet-from-epoch=<epoch> --wallet-through-epoch=<epoch>] [--coldkey_seed_file=<path> | (--message=<text> | --message-file=<path>) --signature=<hex>]
        [--api_url=<api_url>]
        [-v...]
    provider wallet challenge <coldkey_ss58> [--provider-jwt=<path> | --legacy-network-wallet] [--wallet-from-epoch=<epoch> --wallet-through-epoch=<epoch>]
        [--api_url=<api_url>]
        [-v...]
    provider wallet hotkey challenge <coldkey_ss58> --hotkey_seed_file=<path>
        [--wallet-from-epoch=<epoch> --wallet-through-epoch=<epoch>] [--operators-url=<url>]
        [-v...]
    provider wallet hotkey set <coldkey_ss58> --hotkey_seed_file=<path>
        [--coldkey_seed_file=<path> | (--message=<text> | --message-file=<path>) --signature=<hex>]
        [--wallet-from-epoch=<epoch> --wallet-through-epoch=<epoch>] [--operators-url=<url>]
        [-v...]
    provider wallet hotkey status [--hotkey_seed_file=<path>] [--operators-url=<url>] [-v...]
    provider claim [--provider-jwt=<path> | --legacy-coldkey=<coldkey_ss58>] [--epoch=<epoch>] [--rpc=<rpc_url>]... [--key_file=<key_file>] [--dry-run]
        [--api_url=<api_url>]
        [-v...]
    provider claim-daemon --config=<path>
        [--durable-volumes=<path> --durable-volumes-sha256=<hash>]
        [-v...]
    provider claim-daemon-v2 --config=<path> [--v1-config=<path>] [--threshold-rao=<rao>] [--claim-now]
        [--durable-volumes=<path> --durable-volumes-sha256=<hash>]
        [-v...]
    provider fleet init --chain_id=<n> --coordinator=<0xhex> --hotkey=<hotkey> [--netuid=<n>] [--fleet_id=<0xhex>] [--generation=<n>] [--client_seed_file=<path>] [--client_id=<hex>] [--member=<client_id>:<client_key>]...
        [-v...]
    provider fleet manifest --manifest=<path>
        [-v...]
    provider fleet register --manifest=<path> --hotkey_seed_file=<path> --coldkey_seed_file=<path> --substrate=<ws_url>...
        [--burn_limit_rao=<n>] [--fee_limit_rao=<n>] [--register-anyway] [--apply | --dry-run]
        [--provisional-runtime-compatibility=<profile> --runtime-observation-dir=<path>]
        [--mainnet-runtime-authority=<path> --mainnet-runtime-authority-sha256=<hex>]
        [--durable-volumes=<path> --durable-volumes-sha256=<hash>]
        [-v...]
    provider fleet publish --manifest=<path> --substrate=<ws_url>... --hotkey_seed_file=<path>
        [--provisional-runtime-compatibility=<profile> --runtime-observation-dir=<path>]
        [--mainnet-runtime-authority=<path> --mainnet-runtime-authority-sha256=<hex>]
        [--durable-volumes=<path> --durable-volumes-sha256=<hash>]
        [-v...]
    provider fleet bind --manifest=<path> --client_id=<hex> --client_seed_file=<path> --hotkey_seed_file=<path> --valid_from_epoch=<e> --valid_to_epoch=<e> --rpc=<rpc_url>... --relayer_key_file=<path> [--dry-run]
        [--mainnet-runtime-authority=<path> --mainnet-runtime-authority-sha256=<hex>]
        [--durable-volumes=<path> --durable-volumes-sha256=<hash>]
        [-v...]
    provider fleet sign --manifest=<path> [--client_id=<hex>] [--client_seed_file=<path>] [--hotkey_seed_file=<path>] --valid_from_epoch=<e> --valid_to_epoch=<e>
        [-v...]
    provider fleet status --manifest=<path> --client_id=<hex> --substrate=<ws_url>... --rpc=<rpc_url>...
        [--provisional-runtime-compatibility=<profile> --runtime-observation-dir=<path>]
        [--mainnet-runtime-authority=<path> --mainnet-runtime-authority-sha256=<hex>]
        [--durable-volumes=<path> --durable-volumes-sha256=<hash>]
        [-v...]
    provider fleet revoke --manifest=<path> --client_id=<hex> --client_seed_file=<path> --effective_epoch=<e> --rpc=<rpc_url>... --relayer_key_file=<path> [--dry-run]
        [--mainnet-runtime-authority=<path> --mainnet-runtime-authority-sha256=<hex>]
        [--durable-volumes=<path> --durable-volumes-sha256=<hash>]
        [-v...]
    provider fleet storage request --mount_path=<path> --filesystem_uuid=<uuid> --filesystem_type=<type>
        --former-writers-stopped --no-previous-owner-state --evidence=<text>
        [-v...]
    provider fleet storage plan --request=<path> --request-sha256=<hash>
        [-v...]
    provider fleet storage apply --plan=<path> --plan-sha256=<hash>
        [-v...]
    provider fleet leave [--api_url=<api_url>]
        [-v...]
    provider fleet reset
        [-v...]
    provider proxy auth add [<key>] <proxy_user> <proxy_password> [-f]
    provider proxy auth remove [<key>] [--all]
    provider proxy add [<key_address>...] [--proxy_file=<proxy_file>] [-f]
    provider proxy remove [<key_address>...] [--all]
    provider choose_network <api_url> <connect_url>
    provider choose_network --reset
    provider choose_network --show

Options:
	--close-report-domain=<path>       Optional original client-key policy domain for signed close evidence; absence or refusal leaves evidence unknown without stopping providing.
	--whole-work-capture=<path>        Exact public launch profile for independently signed whole-work requests and retained private outboxes.
	--whole-work-capture-sha256=<hash>  Independently reviewed sha256: digest of that original launch profile.
	--require-whole-work-capture       Refuse startup without the complete original capture profile; never allocate replacement client keys.
	--original-contract-capture=<path>  Exact approved original request/admission source profile with prepared private custody.
	--original-contract-capture-sha256=<hash>  Independently reviewed sha256: digest of the original contract source profile.
	--require-original-contract-capture  Refuse startup without the complete original contract source profile and retained provider identity.
    --durable-volumes=<path>          Exact external storage declaration; fleet writes require the owner-local schema,
                                      which provider fleet storage prepares.
    --durable-volumes-sha256=<hash>   Reviewed sha256: digest; claim daemons require the daemon-volume schema.
    --auth-code-file=<path>          With setup, read the auth code from this file instead of asking.
    --yes                            With setup, take the default answer to every question (no prompts).
    --no-service                     With setup, don't install the background service.
    --system                         With setup and service, a system-wide service run as root, with its
                                     state in /var/lib/urnetwork. Needs sudo.
    --as=<user>                      With service install --system (Linux), run the system service as this
                                     user, with their state folder and binary and only the right to bind
                                     ports below 1024, such as the extender's TCP 443. Needs sudo.
    --json                           With status, print JSON for scripts and monitoring.
    --follow                         With service logs, keep printing new lines.
    --check                          With update, only say whether a newer release is out.
    --status                         With update, show the automatic update settings.
    --on                             With update, turn automatic updates on (the default).
    --off                            With update, turn automatic updates off.
    --auto                           With update, one automatic update check, as the service timer runs it.
    --probe                          With check-release, only say that this provider has the command.
    --release=<version>              With check-release, the release's version, such as 2026.12.4-1112000000.
    --name=<file_name>               With check-release, the file's name in the release's SHA256SUMS.
    --file=<path>                    With check-release, the downloaded file to check.
    --sums=<path>                    With check-release, the release's SHA256SUMS.
    --sig=<path>                     With check-release, the release's SHA256SUMS.sig, if it has one.
    --sigs=<path>                    With check-release, the release's SHA256SUMS.sigs, if it has one.
    -h --help                        Show this help and exit.
    --version                        Show version.
    -v                               Enable verbose mode. Repeat for higher levels:
                                     one -v means level 1, -vv means level 2, and so on.
    -f                               Force overwrite the JWT token store file or proxy value, if exists.
                                     By default, existing values will not be overwritten.
    --api_url=<api_url>              Specify a custom API URL to use.
	--allow-client-registration       Explicitly permit a new durable provider client operation; never replaces retained identity.
	--adopt-legacy-provider-key       Assert the retained legacy provider key is original; refresh only, no new client allocation.
	--config=<path>                    Strict release-1.0 daemon/component configuration.
	--v1-config=<path>                 claim-daemon-v2: also run the unchanged v1 claim daemon of this configuration in
	                                   the same process; both use one relayer key and share its nonce admission.
	--threshold-rao=<rao>              claim-daemon-v2: claim an account once its claimable balance reaches this many
	                                   rao. Default 1900000000 (1.9 α, so a claim's planning gas is at most 10%% of it);
	                                   never below the 15200000-rao (0.0152 α) transfer floor.
	--claim-now                        claim-daemon-v2: on start, claim every account with anything claimable, once.
    --connect_url=<connect_url>      Specify a custom connect URL to use.
    <api_url>                        API URL to save (https://, or http:// only for an explicit loopback host).
    <connect_url>                    Connect URL to save (wss://, or ws:// only for an explicit loopback host).
    --reset                          With choose_network, clear the saved network and revert to the main network.
    --show                           With choose_network, print the network currently in effect and exit.
    --user_auth=<user_auth>	         Login with a username.
    --password=<password>            Login with a password. If --user_auth is used, you will be prompted for your
    				                 password anyways, if you don't specify it using this option.
    -p --port=<port>                 Status server port [default: 0].
    --max-memory=<mem>               Set the maximum amount of memory in bytes, or the suffixes b, kib, mib, gib may be used [This is a soft limit].
    --max-share-speed=<mbps>         The fastest this host shares, in megabits per second, split evenly over the
                                     run's provider slots (and over the operators with --all-operators); 0 removes
                                     the cap. Kept in the state folder, so later runs and the service keep it.
                                     A cap lowers how much this host shares, which can lower its reliability
                                     ranking and its earnings.
    --monthly-share-limit=<size>     The most data this host shares in a calendar month (UTC), in bytes or with
                                     the suffixes b, kib, mib, gib, tib, split and kept as --max-share-speed is;
                                     0 removes it. Providing to others pauses when the month's data reaches it
                                     and resumes when the next month starts. The same cost as a speed cap.
    --pprof=<addr>                   Serve Go profiles at http://<addr>/debug/pprof/ (CPU profile, goroutine,
                                     heap and more) to diagnose CPU and memory use. Off by default. A bare port
                                     such as 6060 listens on 127.0.0.1 only; another host, such as 0.0.0.0:6060,
                                     must be given, and anyone who can reach it can read the profiles.
                                     Separately, on Linux and macOS, kill -USR1 <pid> writes a goroutine dump to
                                     stderr (miner.log when provider start runs in a terminal) and the miner
                                     keeps running.
    --wallet-from-epoch=<epoch>     First prospective earning epoch in the signed provider mapping.
    --wallet-through-epoch=<epoch>  Last inclusive earning epoch; at most 65536 epochs.
                                     Omit both to use the next epoch through the finite 65536-epoch window.
                                     With wallet hotkey: the global consent's epochs. Omitted, generation 1 earns
                                     from epoch 0 and a later one from the operators' current epoch plus 1, each
                                     through 65535 epochs later.
    --provider-jwt=<path>           Select one retained provider JWT; default: .provider.jwt in the provider state directory.
    --legacy-network-wallet         Explicit network-wallet compatibility; never selects a provider wallet.
    --legacy-coldkey=<coldkey_ss58>   Read a legacy network-only proof for this original committed coldkey.
                                     Uses the network JWT; never substitutes the current network wallet.
    --wallet=<coldkey_ss58>          Also set the subnet claim wallet at startup, same as provider wallet set.
                                     A failure is logged and does not block providing.
    --coldkey_seed_file=<path>       With --wallet / wallet set / wallet hotkey set: the coldkey's 32-byte sr25519 seed (raw, or 64 hex
                                     chars with an optional 0x prefix) in a private file that is never created here.
                                     The CLI fetches the wallet challenge and signs it, proving the coldkey; refused
                                     unless the seed derives <coldkey_ss58>. The seed never leaves the host.
                                     With fleet register: the same seed grammar for the fleet coldkey that signs
                                     register_limit (the hotkey's owner); keep it off the mining hosts.
    --message=<text>                 With --wallet / wallet set: the challenge printed by "provider wallet challenge",
                                     signed elsewhere (a literal \n stands for a newline). Needs --signature.
                                     With wallet hotkey set: the statement "provider wallet hotkey challenge" printed.
    --message-file=<path>            With wallet set / wallet hotkey set: read the message from this file, the one
                                     "provider wallet challenge" or "provider wallet hotkey challenge" saves it in,
                                     so no shell changes it on the way. Instead of --message; needs --signature.
    --signature=<hex>                The coldkey's 64-byte sr25519 signature over --message, hex (0x optional), made
                                     in the "substrate" signing context over the exact UTF-8 text (LF line endings,
                                     no trailing newline) or over that text wrapped in <Bytes>...</Bytes> (what a
                                     Polkadot extension signRaw of type "bytes" signs). Without --coldkey_seed_file
                                     or --message/--signature the set is sent unsigned, which the main network refuses.
    --burn_limit_rao=<n>             fleet register: maximum registration burn in rao passed to register_limit;
                                     the runtime rejects a higher live burn. Omitted: the burn observed at the read.
    --fee_limit_rao=<n>              fleet register: maximum native transaction fee in rao, checked with
                                     payment_queryInfo before broadcast [default: 10000000].
    --register-anyway                fleet register: with --apply, register this hotkey although a device of the
                                     fleet has a binding to another one, or that couldn't be checked. The burn
                                     isn't refunded, and such a device can't be bound to this hotkey until its
                                     binding ends or is revoked.
    --apply                          fleet register: sign, journal and broadcast. Without it the command is a dry
                                     run that reads the live burn economics and quotes the signed extrinsic.
	--no-fleet-auto-sign                 provide: this device never signs a Top 200 fleet binding by itself, and
	                                     never asks for one. It stays in the pool. Without it, a device signs only
	                                     a binding of its own client id and key, under a hotkey its network's
	                                     coldkey authorized. The same as URNETWORK_FLEET_AUTO_SIGN=0, which a
	                                     service keeps when it's installed with it. provider fleet leave ends a
	                                     binding the device already signed.
	--quarantine-rejected-sign-in        When the network rejects the saved sign-in, set it aside and exit 75 so
	                                     the --all-operators supervisor signs in again and restarts this provider.
	--no-port-mapping                    Don't ask the router (UPnP, NAT-PMP or PCP) to forward the extender's
	                                     TCP 443, UDP 443 and UDP 4053 to this device, which the miner does by
	                                     default behind a router. The same as URNETWORK_PORT_MAPPING=0.
	--test-egress-source-ip=<source_ip>  Integration-harness-only IPv4 loopback source bound to both
	                                     platform control and provider exit sockets.
    <coldkey_ss58>                   Subnet claim wallet: an ss58 coldkey address (prefix 42).
    --epoch=<epoch>                  Epoch to fetch the subnet pool claim for. Defaults to the last
                                     finalized epoch, which is the epoch before the current one.
    --rpc=<rpc_url>                  EVM json-rpc endpoint used to check the payout root on-chain.
                                     May be repeated; endpoints are tried in order until one answers.
	--substrate=<ws_url>               Substrate websocket endpoint; repeatable ordered failover.
	--provisional-runtime-compatibility=<profile>  Explicit testnet consumed-runtime profile.
	--runtime-observation-dir=<path>   Absolute durable directory required with the provisional profile.
	--mainnet-runtime-authority=<path>  Independently reviewed exact mainnet fleet runtime authority document.
	--mainnet-runtime-authority-sha256=<hex>  Approved SHA-256 of the exact authority bytes (64 lowercase hex digits).
	--manifest=<path>                  Canonical urnetwork-fleet-manifest-v1 JSON file; fleet init prints one.
	--chain_id=<n>                     fleet init: EVM chain id of the fleet coordinator.
	--coordinator=<0xhex>              fleet init: 20-byte fleet coordinator contract address.
	--hotkey=<hotkey>                  fleet init: fleet hotkey public key as 0x 32-byte hex or ss58.
	--netuid=<n>                       fleet init: subnet netuid; default 25.
	--fleet_id=<0xhex>                 fleet init: 32-byte fleet id; default 32 random bytes.
	--generation=<n>                   fleet init: manifest generation; default 1.
	--member=<client_id>:<client_key>  fleet init: one member, the client id as 16-byte hex or uuid and the
	                                   client key as a 0x 32-byte Ed25519 public key; repeatable. Also
	                                   with --client_seed_file and --client_id it adds this device.
	                                   fleet init reads only local files and sends nothing. Its stdout is the
	                                   manifest alone, to save as the --manifest file (fleet init ... > fleet.json);
	                                   the commitment_sha256 and members lines go to stderr.
	--client_id=<hex>                  Stable 16-byte UR client identity from the fleet manifest. fleet sign:
	                                   optional with --client_seed_file (the member holding that key).
	--client_seed_file=<path>          Raw or hex 32-byte Ed25519 client key seed (a provider's is
	                                   .provider.key in its state directory, e.g. ~/.urnetwork/.provider.key).
	                                   fleet sign signs locally and prints the {binding, client_signature}
	                                   payload the ur.io Top 200 page takes, plus hotkey_signature with
	                                   --hotkey_seed_file; it sends nothing and never prints a seed.
	--hotkey_seed_file=<path>          Hex/raw 32-byte sr25519 hotkey seed in a private file that is never created
	                                   here: the fleet hotkey, or the miner hotkey that signs in to operators
	                                   as a TAO wallet (--auto-register, auth --operator) and signs the hotkey
	                                   wallet consent and each operator's delegation (wallet hotkey).
	--all-operators                    provide: run one provider per operator in the operator list, each in its
	                                   own state directory operators/<domain> below the provider state directory.
	                                   Excludes --api_url, --connect_url, --provider-jwt, the wallet, capture,
	                                   close-report and test egress flags, and --adopt-legacy-provider-key.
	                                   With --hotkey_seed_file and a hotkey wallet chain, every authenticated
	                                   operator gets the chain and a delegation to its head at start and hourly.
	--operators-url=<url>              The operator list (https, or http only for loopback); default %[3]s.
	                                   Only a list signed by the subnet owner's key is taken, never one older than
	                                   the list held. The last good copy is kept as operators.yml in the provider
	                                   state directory, and each operator's endpoints are pinned at first use.
	--operators-refresh=<duration>     How often --all-operators refetches the operator list, as a Go duration
	                                   of at least 1m; default 1h. Providers follow the list as it changes.
	--auto-register                    With --all-operators: sign in with the hotkey of --hotkey_seed_file to each
	                                   operator that has no jwt, creating the hotkey's network there at the first
	                                   sign-in; no chain transaction. New operator directories need a new provider
	                                   client, so every provider also gets --allow-client-registration.
	--operator=<domain>                auth: authenticate to this operator from the operator list and write its
	                                   jwt in operators/<domain> below the provider state directory.
	--valid_from_epoch=<e>             First settlement epoch in which a binding is active: the next one, or the one
	                                   after the client's binding. It is not the chain's own epoch number.
	--valid_to_epoch=<e>               Last settlement epoch in which a binding is active.
	--effective_epoch=<e>              Future epoch at which a fleet revocation takes effect.
	--relayer_key_file=<path>          EVM transaction relayer key; it receives no binding ownership.
	--mount_path=<path>                fleet storage request: the exact mount point of the filesystem holding the
	                                   state directory. On macOS the data volume is /System/Volumes/Data, so set
	                                   URNETWORK_STATE_DIR to the physical path below it.
	--filesystem_uuid=<uuid>           fleet storage request: that filesystem's uuid, in lowercase.
	--filesystem_type=<type>           fleet storage request: ext4 or xfs on Linux, apfs on macOS.
	--former-writers-stopped           fleet storage request: you state that nothing else writes these journal
	                                   directories and no other machine signs with this fleet's keys.
	--no-previous-owner-state          fleet storage request: you state that these signers have no earlier mainnet
	                                   fleet journal anywhere. A retained journal can't be prepared as new.
	--evidence=<text>                  fleet storage request: what you checked to say both; kept in the request files.
	--request=<path>                   fleet storage plan: the request file fleet storage request printed.
	--request-sha256=<hash>            fleet storage plan: its sha256: digest, as printed.
	--plan=<path>                      fleet storage apply: the plan file fleet storage plan printed.
	--plan-sha256=<hash>               fleet storage apply: its sha256: digest, as printed.
    --key_file=<key_file>            Path to a hex-encoded 32-byte secp256k1 EVM private key. When given,
                                     claim signs and submits the settlement-vault claim (via the
                                     sn/miner/onchain path) instead of only printing the calldata.
    --dry-run                        With --key_file / --relayer_key_file, stop at the eth_call preflight and
                                     send nothing; for fleet register the explicit dry run (the default).
                                     Without a key the claim command only verifies, so it has no effect.
    <key>                            Authentication key
    <proxy_user>                     SOCKS5 user
    <proxy_password>                 SOCKS5 password
    <key_address>                    SOCKS5 server as host:port, host:port:user:pass, host:port::, or key@host:port
    --proxy_file=<proxy_file>        A path to a file where each line contains on entry as host:port, host:port:user:pass, host:port::, or key@host:port`,
		DefaultApiUrl,
		DefaultConnectUrl,
		operatorlist.DefaultUrl,
	)
}

// Run is the miner CLI entry point (the executable lives at cli/miner). It takes
// the argument slice (os.Args[1:]) so it can be driven from tests. The miner is
// the subnet's provider: it runs the provide/proxy/auth flows plus the on-chain
// wallet / claim / fleet actions (formerly connect/provider).
// selectedFrontCommand names the operator command the parsed arguments choose,
// or "" for the rest of the command line. docopt sets one flag per word, so a
// longer command that reuses a word sets that word's flag too: service status,
// fleet status and wallet hotkey status all set "status". Each of those goes to
// its own command, never to the provider's status screen.
func selectedFrontCommand(opts docopt.Opts) string {
	if service, _ := opts.Bool("service"); service {
		return "service"
	}
	for _, owner := range []string{"fleet", "wallet"} {
		if chosen, _ := opts.Bool(owner); chosen {
			return ""
		}
	}
	for _, name := range []string{"setup", "status", "doctor", "update", "check-release"} {
		if chosen, _ := opts.Bool(name); chosen {
			return name
		}
	}
	return ""
}

func Run(args []string) {
	defer recoverCliPanic(args, os.Stderr)
	if code, done := minerServiceRun(args); done {
		os.Exit(code)
	}
	typed := args
	args, done, code := cliFront(args, os.Stdout, os.Stderr)
	if done {
		os.Exit(code)
	}
	// docopt alone would answer these with the whole usage text
	if err := operatorArgsError(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	opts, err := cliParser(args, typed, os.Stdout, os.Stderr).ParseArgs(mainUsage(), args, RequireVersion())

	if err != nil {
		panic(err)
	}
	providing, _ := opts.Bool("provide")
	authProviding, _ := opts.Bool("auth-provide")
	if providing || authProviding {
		path, _ := opts.String("--whole-work-capture")
		digest, _ := opts.String("--whole-work-capture-sha256")
		required, _ := opts.Bool("--require-whole-work-capture")
		profile, err := ReadProviderWorkCaptureProfile(context.Background(), path, digest, required)
		allowRegistration, _ := opts.Bool("--allow-client-registration")
		if err != nil || profile != nil && allowRegistration {
			// Complete-profile refusal precedes auth-provide authentication and
			// the optional startup wallet write as well as provider allocation.
			fmt.Fprintln(os.Stderr, "whole-work launch requires its reviewed profile, original provider identity and private outbox; no provider started")
			os.Exit(1)
		}
		contractPath, _ := opts.String("--original-contract-capture")
		contractDigest, _ := opts.String("--original-contract-capture-sha256")
		contractRequired, _ := opts.Bool("--require-original-contract-capture")
		contractProfile, err := ReadProviderContractCaptureProfile(context.Background(), contractPath, contractDigest, contractRequired)
		if err != nil || contractProfile != nil && allowRegistration {
			fmt.Fprintln(os.Stderr, "original contract launch requires its approved source profile and retained provider identity; no provider started")
			os.Exit(1)
		}
	}

	switch selectedFrontCommand(opts) {
	case "service":
		os.Exit(serviceCmd(opts, os.Stdout, os.Stderr))
	case "setup":
		os.Exit(setupCmd(opts, os.Stdout, os.Stderr))
	case "status":
		os.Exit(statusCmd(opts, os.Stdout))
	case "doctor":
		os.Exit(doctorCmd(opts, os.Stdout))
	case "update":
		os.Exit(updateCmd(opts, os.Stdout, os.Stderr))
	case "check-release":
		os.Exit(checkReleaseCmd(opts, os.Stdout, os.Stderr))
	}

	if proxy, _ := opts.Bool("proxy"); proxy {
		if auth, _ := opts.Bool("auth"); auth {
			if add, _ := opts.Bool("add"); add {
				proxyAuthAdd(opts)
			} else if remove, _ := opts.Bool("remove"); remove {
				proxyAuthRemove(opts)
			}
		} else if add, _ := opts.Bool("add"); add {
			proxyAdd(opts)
		} else if remove, _ := opts.Bool("remove"); remove {
			proxyRemove(opts)
		}
	} else if wallet, _ := opts.Bool("wallet"); wallet {
		if hotkey, _ := opts.Bool("hotkey"); hotkey {
			hotkeyWalletCmd(opts)
		} else if set, _ := opts.Bool("set"); set {
			walletSet(opts)
		} else if challenge, _ := opts.Bool("challenge"); challenge {
			walletChallenge(opts)
		}
	} else if claim_, _ := opts.Bool("claim"); claim_ {
		claim(opts)
	} else if claimDaemon, _ := opts.Bool("claim-daemon"); claimDaemon {
		if err := runClaimDaemon(minerStorageContext(context.Background(), opts), fleetOpt(opts, "--config")); err != nil {
			panic(err)
		}
	} else if claimDaemonV2, _ := opts.Bool("claim-daemon-v2"); claimDaemonV2 {
		if err := runClaimDaemonV2Command(minerStorageContext(context.Background(), opts), opts); err != nil {
			panic(err)
		}
	} else if fleet_, _ := opts.Bool("fleet"); fleet_ {
		// a refusal is an answer, not a crash: its message and exit 1, whatever
		// stderr is. As a panic it became a stack trace off a terminal
		if err := fleetCommand(opts); err != nil {
			writeCliError(os.Stderr, err.Error())
			os.Exit(1)
		}
	} else if auth_, _ := opts.Bool("auth"); auth_ {
		if _, err := opts.String("--operator"); err == nil {
			operatorAuthCmd(opts)
		} else {
			if err := auth(opts); err != nil {
				fmt.Printf("%s\n", err)
				os.Exit(1)
			}
		}
	} else if provide_, _ := opts.Bool("provide"); provide_ {
		if allOperators, _ := opts.Bool("--all-operators"); allOperators {
			provideAllOperatorsCmd(opts)
		} else {
			provideWith(opts, 0 < len(typed) && typed[0] == "start")
		}
	} else if authProvide, _ := opts.Bool("auth-provide"); authProvide {
		if err := auth(opts); err != nil {
			fmt.Printf("%s\n", err)
			os.Exit(1)
		}
		provide(opts)
	} else if chooseNetwork, _ := opts.Bool("choose_network"); chooseNetwork {
		if err := chooseNetworkCmd(opts); err != nil {
			fmt.Printf("%s\n", err)
			os.Exit(1)
		}
	} else if operators, _ := opts.Bool("operators"); operators {
		operatorsCmd(opts)
	}
}

// Authentication shares the selected state directory with provider startup and claims.
// A custody refusal is the host's directory, not an invariant: it is returned
// as a command failure with the store's own actionable message.
func auth(opts docopt.Opts) error {
	jwtPath, err := providerStatePath("jwt")
	if err != nil {
		panic(err)
	}
	if !confirmJwtOverwrite(opts, jwtPath) {
		return nil
	}

	apiUrl, err := resolveApiUrl(opts)
	if err != nil {
		return fmt.Errorf("network config error: %s", err)
	}

	// auth is short lived: only an explicit --max-memory sizes it
	applyProviderProcessMemory(newProviderAuthMemoryPlan(parseProviderMaxMemory(opts)))

	event := connect.NewEventWithContext(context.Background())
	event.SetOnSignals(syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM)

	ctx, cancel := context.WithCancel(event.Ctx())
	defer cancel()

	byJwt, err := networkLogin(ctx, opts, apiUrl, terminalLoginPrompts())
	if err != nil {
		panic(err)
	}
	if byJwt != "" {
		if err := clientauth.WriteNetworkTokenWithContext(ctx, jwtPath, byJwt); err != nil {
			return fmt.Errorf("network token was not written: %w", err)
		}
		fmt.Printf("Jwt written to %s\n", jwtPath)
		terminal := cliIsTerminal(os.Stdout)
		if signIn := readMinerSignIn(); terminal && signIn.networkName != "" {
			fmt.Printf("Signed in to network %q.\n", signIn.networkName)
		}
		if err := setAsideSignedOutProvider(opts, jwtPath, os.Stdout); err != nil {
			return err
		}
		if terminal {
			fmt.Println("Next: provider start")
		}
	}
	return nil
}

// Without -f, an existing jwt is replaced only when the user answers y.
func confirmJwtOverwrite(opts docopt.Opts, jwtPath string) bool {
	if _, err := os.Stat(jwtPath); errors.Is(err, os.ErrNotExist) {
		return true
	}
	if force, _ := opts.Bool("-f"); force {
		return true
	}
	fmt.Printf("%s exists. Overwrite? [yN]\n", jwtPath)
	reader := bufio.NewReader(os.Stdin)
	confirm, _ := reader.ReadString('\n')
	return strings.ToLower(strings.TrimSpace(confirm)) == "y"
}

// Reads what the command line left out of a login. Tests replace the terminal.
type loginPrompts struct {
	password func() (string, error)
	authCode func() (string, error)
}

func terminalLoginPrompts() loginPrompts {
	stdin := int(syscall.Stdin)
	return loginPrompts{
		password: func() (string, error) {
			fmt.Print("Enter password: ")
			passwordBytes, err := readHiddenInterruptible(stdin)
			if err != nil {
				return "", err
			}
			fmt.Printf("\n")
			return string(passwordBytes), nil
		},
		authCode: func() (string, error) {
			return readAuthCode(os.Stdin, os.Stdout, term.IsTerminal(stdin), func() ([]byte, error) {
				return readHiddenInterruptible(stdin)
			})
		},
	}
}

// The network jwt from a user and password, or else from an auth code,
// prompting for the password or code when the command line has none.
func networkLogin(ctx context.Context, opts docopt.Opts, apiUrl string, prompts loginPrompts) (string, error) {
	clientStrategy := connect.NewClientStrategyWithDefaults(ctx)
	defer clientStrategy.Close()
	api := sdk.NewApi(ctx, clientStrategy, apiUrl)
	defer func() {
		_ = api.CloseAndWait(context.Background())
	}()

	if userAuth, err := opts.String("--user_auth"); err == nil {
		// an absent --password is not a string, so it prompts too
		password, err := opts.String("--password")
		if err != nil || password == "" {
			password, err = prompts.password()
			if err != nil {
				return "", err
			}
		}
		loginResult, err := api.AuthLoginWithPasswordSyncWithContext(ctx, &sdk.AuthLoginWithPasswordArgs{
			UserAuth: userAuth,
			Password: password,
		})
		if err != nil {
			return "", err
		}
		if loginResult.Error != nil {
			return "", fmt.Errorf("%s", loginResult.Error.Message)
		}
		if loginResult.VerificationRequired != nil {
			return "", fmt.Errorf("Verification required for %s. Use the app or web to complete account setup.", loginResult.VerificationRequired.UserAuth)
		}
		if loginResult.Network == nil {
			return "", errors.New("login returned no network")
		}
		return loginResult.Network.ByJwt, nil
	}

	authCode, _ := opts.String("<auth_code>")
	if authCode == "" {
		var err error
		authCode, err = prompts.authCode()
		if err != nil {
			return "", err
		}
	}
	authCodeLoginResult, err := api.AuthCodeLoginSyncWithContext(ctx, &sdk.AuthCodeLoginArgs{
		AuthCode: authCode,
	})
	if err != nil {
		return "", err
	}
	if authCodeLoginResult.Error != nil {
		return "", fmt.Errorf("%s", authCodeLoginResult.Error.Message)
	}
	return authCodeLoginResult.Jwt, nil
}

// testEgressDialContext returns the narrow source-bind seam used by
// sim-testnet to run several independently attributable provider exits on one
// Linux host. Requiring an IPv4 loopback address makes the flag incapable of
// selecting a production interface or exporting traffic outside the host.
func testEgressDialContext(opts docopt.Opts) (*connect.DialContextSettings, error) {
	raw, err := opts.String("--test-egress-source-ip")
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	settings, err := testEgressDialContextForIP(raw)
	if err != nil {
		return nil, fmt.Errorf("--test-egress-source-ip must be an IPv4 loopback address")
	}
	return settings, nil
}

// applyProviderMemoryTarget installs one provider's device target (see
// newProviderMemoryPlan). A nonpositive target deliberately preserves the
// SDK's positive per-device default: replacing it with zero would make
// unrelated SOCKS-backed providers share Connect's process-wide transport
// budget.
func applyProviderMemoryTarget(
	settings *sdk.DeviceLocalSettings,
	deviceMemoryTargetByteCount connect.ByteCount,
) {
	if deviceMemoryTargetByteCount <= 0 {
		return
	}
	settings.MemoryTargetByteCount = sdk.ByteCount(deviceMemoryTargetByteCount)
}

func provide(opts docopt.Opts) {
	provideWith(opts, false)
}

// provideWith is provide, or provider start when start is set: start asks
// before registering a new device and, in a terminal, reports in plain lines.
func provideWith(opts docopt.Opts, start bool) {
	if !providePreflight(opts, start, os.Stdin, os.Stdout, os.Stderr) {
		os.Exit(minerExitNeedsSetup)
	}
	// opt-in diagnostics (provider_pprof.go): --pprof, and SIGUSR1 dumps
	pprofServer := startProvidePprof(opts)
	defer pprofServer.close()
	defer startGoroutineDumpSignal(os.Stderr)()
	var ui *startTerminalUi
	if start && cliIsTerminal(os.Stdout) && cliIsTerminal(os.Stderr) && cliVerbosity(os.Args[1:]) == 0 && os.Getenv("PROVIDER_DEBUG") == "" {
		ui = newStartTerminalUi(os.Stdout)
	}
	var out io.Writer = os.Stdout
	if ui != nil {
		out = ui
	}
	port, _ := opts.Int("--port")

	apiUrl, err := resolveApiUrl(opts)
	if err != nil {
		fmt.Printf("network config error: %s\n", err)
		os.Exit(1)
	}

	connectUrl, err := resolveConnectUrl(opts)
	if err != nil {
		fmt.Printf("network config error: %s\n", err)
		os.Exit(1)
	}
	testEgressDialer, err := testEgressDialContext(opts)
	if err != nil {
		panic(err)
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM)
	defer stopSignals()
	// on Windows, the service's supervisor asks through an inherited event
	ctx, stopService := minerServiceStopContext(ctx)
	defer stopService()

	allProxySettings := readProxySettings()
	providerCount := len(allProxySettings)
	if providerCount == 0 {
		providerCount = 1
	}

	// sized per provider (provider_memory.go); an absent --max-memory has no
	// ceiling: the target is derived from the host memory
	memoryPlan := newProviderMemoryPlan(
		parseProviderMaxMemory(opts),
		hostMemoryByteCount(),
		providerCount,
	)
	applyProviderProcessMemory(memoryPlan)

	// the extender's router port mapping (connect/EXTENDER.md S10) and signing
	// a Top 200 binding (fleet_auto.go) are on unless this run or its
	// environment turns them off
	applyProvideSwitches(opts)
	allowClientRegistration, _ := opts.Bool("--allow-client-registration")
	adoptLegacyProviderKey, _ := opts.Bool("--adopt-legacy-provider-key")
	// internal: an operator child of provide --all-operators --auto-register
	quarantineRejectedSignIn, _ := opts.Bool("--quarantine-rejected-sign-in")
	domainPath, _ := opts.String("--close-report-domain")
	domainHash, domainErr := ReadProviderCloseReportDomain(domainPath)
	if domainErr != nil {
		fmt.Fprintf(os.Stderr, "signed close evidence unavailable: %v\n", domainErr)
	}
	settings := providerRunSettings{apiUrl: apiUrl, connectUrl: connectUrl, port: port, proxySettings: allProxySettings, memoryPlan: memoryPlan, testEgressDialer: testEgressDialer, allowClientRegistration: allowClientRegistration, adoptLegacyProviderKey: adoptLegacyProviderKey, quarantineRejectedSignIn: quarantineRejectedSignIn}
	settings.shareFlags, err = parseProvideShareFlags(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	settings.wallet, _ = opts.String("--wallet")
	if settings.wallet != "" {
		settings.walletProof, err = snWalletProofFromOpts(opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "subnet wallet not set: %v; continuing to provide\n", err)
			settings.wallet = ""
		}
	} else if misuse := snProvideWalletMisuse(opts); misuse != "" {
		fmt.Fprintln(os.Stderr, misuse)
	}
	settings.closeReportDomainHash = domainHash
	// the checks of how this miner runs here (miner_findings.go); an operator
	// child leaves the release check to its supervisor
	settings.hostRoot = minerHostRoot
	settings.findingLog = os.Stderr
	if ui != nil && cliTerminal != nil {
		// provider start in a terminal sent stderr to its log: tell the person
		// too
		settings.findingLog = io.MultiWriter(os.Stderr, cliTerminal)
	}
	settings.operatorChild = os.Getenv(operatorChildMarkerEnv) != ""
	if !settings.operatorChild {
		settings.releaseCheck = defaultMinerReleaseCheckSettings()
		settings.exitDnsCheck = defaultMinerExitDnsCheckSettings()
	}
	settings.workCapturePath, _ = opts.String("--whole-work-capture")
	settings.workCaptureSha256, _ = opts.String("--whole-work-capture-sha256")
	settings.requireWorkCapture, _ = opts.Bool("--require-whole-work-capture")
	settings.contractCapturePath, _ = opts.String("--original-contract-capture")
	settings.contractCaptureSha256, _ = opts.String("--original-contract-capture-sha256")
	settings.requireContractCapture, _ = opts.Bool("--require-original-contract-capture")
	// A complete-profile launch must report refusal to its supervisor, and a
	// child that set its rejected network sign-in aside says so by its exit
	// code. The owned run has joined every child before this exit decision.
	if ui != nil {
		ui.begin()
	}
	err = settings.run(ctx, out)
	if ui != nil {
		ui.finish(err, ctx.Err() != nil)
	}
	if code, ok := providerRunExitCode(err); ok {
		stopSignals()
		os.Exit(code)
	}
	if err != nil && ctx.Err() == nil && (settings.requireWorkCapture || settings.workCapturePath != "" || settings.workCaptureSha256 != "" || settings.requireContractCapture || settings.contractCapturePath != "" || settings.contractCaptureSha256 != "") {
		stopSignals()
		fmt.Fprintln(os.Stderr, "provider original capture launch refused; restore approved profiles, retained identity and prepared custody")
		os.Exit(1)
	}
	if start && err != nil && ctx.Err() == nil {
		// provide has always exited 0 here; start tells a service it failed
		stopSignals()
		os.Exit(1)
	}
}

// Each invocation owns its output, status server and provider children. The
// finite CLI setup above retains its existing output and validation behavior.
func (self providerRunSettings) run(parent context.Context, writer io.Writer) (returnErr error) {
	output, err := newProviderDiagnostics(parent, writer)
	if err != nil {
		return err
	}
	hooks, _ := parent.Value(providerDiagnosticHooksKey{}).(providerDiagnosticHooks)
	defer func() {
		closeErr := output.close()
		returnErr = errors.Join(returnErr, closeErr)
		if hooks.afterClose != nil {
			hooks.afterClose(output, closeErr)
		}
	}()
	if hooks.afterCreate != nil {
		hooks.afterCreate(output)
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if err := validateProviderRegistrationSlots(self.proxySettings); err != nil {
		output.observe(providerStartupRecoveryRequired, 0, false, err, 0, nil)
		return err
	}
	providers := self.proxySettings
	if len(providers) == 0 {
		providers = []*connect.ProxySettings{nil}
	}
	workProfile, err := ReadProviderWorkCaptureProfile(ctx, self.workCapturePath, self.workCaptureSha256, self.requireWorkCapture)
	if err != nil {
		output.observe(providerWorkCaptureRequired, 0, false, err, 0, nil)
		return err
	}
	contractProfile, err := ReadProviderContractCaptureProfile(ctx, self.contractCapturePath, self.contractCaptureSha256, self.requireContractCapture)
	if err != nil {
		output.observe(providerContractCaptureRequired, 0, false, err, 0, nil)
		return err
	}
	captureEvent := providerWorkCaptureRequired
	if contractProfile != nil {
		captureEvent = providerContractCaptureRequired
	}
	if workProfile != nil || contractProfile != nil {
		slots := make([]string, 0, len(providers))
		for _, proxy := range providers {
			slots = append(slots, providerRegistrationSlot(proxy))
		}
		if err := workProfile.validateRole(self.apiUrl, slots, self.closeReportDomainHash); err != nil {
			output.observe(providerWorkCaptureRequired, 0, false, err, 0, nil)
			return err
		}
		if err := contractProfile.validateRole(self.apiUrl, slots, self.closeReportDomainHash, workProfile); err != nil {
			output.observe(providerContractCaptureRequired, 0, false, err, 0, nil)
			return err
		}
		if self.allowClientRegistration {
			err := errors.New("original capture launch requires retained provider identity and cannot allocate registration")
			output.observe(captureEvent, 0, false, err, 0, nil)
			return err
		}
	}
	progressMembers := make([]providerProgressConfigMember, 0, len(providers))
	for _, proxy := range providers {
		progressMembers = append(progressMembers, providerProgressConfigMember{Slot: providerRegistrationSlot(proxy), ApiUrl: self.apiUrl, ConnectUrl: self.connectUrl})
	}
	progress, err := newProviderProgressOwner("standalone", progressMembers)
	if err != nil {
		return err
	}
	defer progress.close()
	// provider status reads this; it stops before progress closes
	extenderStandings := newMinerExtenderStandings()
	extenderBindFix := minerExtenderBindFix()
	// what the extender slot's router port mapping comes to (S10)
	portMapping := newMinerPortMappingHolder(minerPortMappingEnabled())
	findings := newMinerFindings()
	defer startMinerStatusFile(ctx, progress, extenderStandings, portMapping, findings)()
	facts := minerHostFacts{}
	if self.hostRoot != "" {
		facts = readMinerHostFacts(self.hostRoot, os.Getenv)
	}
	if self.releaseCheck != nil {
		defer self.newReleaseCheck(output, findings, facts.container).start(ctx)()
	}
	if self.exitDnsCheck != nil && len(self.proxySettings) == 0 {
		exitDns := &minerExitDnsCheck{settings: self.exitDnsCheck, dohUrls: connect.DefaultDnsResolverSettings().RemoteDohUrlsIpv4, findings: findings, report: func(finding minerFinding) {
			output.observeGuided(providerExitDnsBlocked, 0, false, nil, 0, nil, "", finding.guidance())
			writeMinerFindingBlock(self.findingLog, finding)
		}}
		defer exitDns.start(ctx)()
	}
	status, err := newProviderStatusServer(self.port, output, cancel, progress)
	if err != nil {
		output.observe(providerStatusFailed, 0, false, err, 0, nil)
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, status.close()) }()
	keyPath, err := providerStatePath(".provider.key")
	if err != nil {
		output.observe(providerStartupRecoveryRequired, 0, false, err, 0, nil)
		return err
	}
	// A signed-in device that never sent a registration registers by itself
	// (owner 2026-12-10; clientauth ProviderClientKeyOptions.SelfRegister). A
	// capture launch needs its retained identity, and legacy adoption
	// allocates nothing, so neither does.
	selfRegister := !self.allowClientRegistration && !self.adoptLegacyProviderKey && workProfile == nil && contractProfile == nil
	keyOwner, err := clientauth.OpenProviderClientKey(ctx, keyPath, clientauth.ProviderClientKeyOptions{AllowCreate: self.allowClientRegistration, AdoptLegacyKey: self.adoptLegacyProviderKey, SelfRegister: selfRegister})
	if err != nil {
		if ctx.Err() == nil {
			output.observe(providerStartupRecoveryRequired, 0, false, err, 0, nil)
		}
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, keyOwner.Close()) }()
	allowRegistration := self.allowClientRegistration || keyOwner.SelfRegistering()
	// a state directory lost with its container makes the next start a new
	// device again (state_persistence.go)
	if self.hostRoot != "" {
		self.checkStatePersistence(facts, output, findings, keyOwner.Created())
	}
	networkJwtPath, err := providerStatePath("jwt")
	if err != nil {
		output.observe(providerStartupRecoveryRequired, 0, false, err, 0, nil)
		return err
	}
	var quarantined atomic.Bool
	stopRenewal := startNetworkTokenRenewal(ctx, self.apiUrl, providers[0], self.testEgressDialer, networkJwtPath, output, self.quarantineRejectedSignIn, func(clientauth.NetworkTokenQuarantine) {
		// the supervisor signs in again once this child has exited
		quarantined.Store(true)
		cancel()
	})
	defer func() { returnErr = errors.Join(returnErr, stopRenewal()) }()

	extenderSlot := providerExtenderSlot(providers)
	// The client strategy settings of one slot: its proxy, and a test's egress
	// dialer in place of every dial.
	slotStrategySettings := func(proxySettings *connect.ProxySettings) *connect.ClientStrategySettings {
		clientStrategySettings := connect.DefaultClientStrategySettings()
		clientStrategySettings.ProxySettings = proxySettings
		clientStrategySettings.DialContextSettings = self.testEgressDialer
		return clientStrategySettings
	}
	// The run's one extender stack (connect#227): the extender slot's space
	// runs it -- the directory, the network client that samples it, the gossip
	// node and the reports -- through that slot's proxy, and every other
	// slot's space reads it (sdk.NewNetworkSpaceWithUrlsOnExtenderHost) rather
	// than running a stack of its own. The run owns the space, so the stack
	// serves every slot until all of them have joined, even past an extender
	// slot that ends early.
	var extenderHost *sdk.NetworkSpace
	for _, proxySettings := range providers {
		if providerRegistrationSlot(proxySettings) == extenderSlot {
			extenderHost = sdk.NewNetworkSpaceWithUrls(ctx, self.apiUrl, self.connectUrl, slotStrategySettings(proxySettings))
			break
		}
	}
	defer func() {
		if extenderHost != nil {
			extenderHost.Close()
		}
	}()
	provideWithProxy := func(index uint64, proxySettings *connect.ProxySettings) (returnErr error) {
		defer func() {
			// Registered first, this runs after every real cleanup below.
			// Keep cleanup causes even when an SDK/operation panics.
			if cause := recover(); cause != nil {
				if original, ok := cause.(error); ok {
					returnErr = errors.Join(returnErr, original)
				} else {
					returnErr = errors.Join(returnErr, errors.New("provider worker panicked"))
				}
			}
		}()
		proxyCtx, proxyCancel := context.WithCancel(ctx)
		defer proxyCancel()

		clientStrategySettings := slotStrategySettings(proxySettings)
		extenderNode := providerRegistrationSlot(proxySettings) == extenderSlot
		networkSpace := extenderHost
		if !extenderNode {
			networkSpace = sdk.NewNetworkSpaceWithUrlsOnExtenderHost(proxyCtx, self.apiUrl, self.connectUrl, clientStrategySettings, extenderHost)
			defer networkSpace.Close()
		}
		api := networkSpace.GetApi()
		// Authentication refusal also joins the API before the shared key owner
		// is released; later callback cleanup may join this same owner again.
		defer func() {
			returnErr = errors.Join(returnErr, api.CloseAndWait(context.Background()))
			if hook, ok := ctx.Value(providerRegistrationHooksKey{}).(providerRegistrationHooks); ok && hook.afterApiJoined != nil {
				hook.afterApiJoined()
			}
		}()

		networkJwtPath, err := providerStatePath("jwt")
		if err != nil {
			panic(err)
		}
		clientJwtPath, err := providerClientJwtPath(proxySettings)
		if err != nil {
			panic(err)
		}

		seed := keyOwner.Seed()
		byClientJwt, clientId, err := authenticateProvider(proxyCtx, api, networkJwtPath, clientJwtPath, keyOwner, providerRegistrationSlot(proxySettings), allowRegistration, self.registrationRetry, output, index)
		if err != nil {
			if proxyCtx.Err() == nil {
				output.observe(providerAuthenticationRecoveryEvent(err, networkJwtPath), index, true, err, 0, nil)
			}
			return err
		}

		// Each authenticated slot owns its optional wallet set. A fresh or
		// proxy provider never borrows the direct provider's credential.
		if self.wallet != "" {
			proof := snWalletProof{}
			if self.walletProof != nil {
				proof = *self.walletProof
			}
			if proof.credentials.jwtFile == "" {
				proof.credentials.jwtFile = clientJwtPath
			}
			proof.credentials.original = byClientJwt
			walletStrategy := connect.NewClientStrategy(proxyCtx, clientStrategySettings)
			walletErr := snSetWallet(proxyCtx, walletStrategy, self.apiUrl, self.wallet, &proof)
			walletStrategy.Close()
			if hooks, ok := proxyCtx.Value(providerRegistrationHooksKey{}).(providerRegistrationHooks); ok && hooks.afterWallet != nil {
				if err := hooks.afterWallet(walletErr); err != nil {
					return errors.Join(walletErr, err)
				}
			}
			if walletErr != nil {
				fmt.Fprintf(os.Stderr, "provider %d subnet wallet not set: %v; continuing to provide\n", index, walletErr)
			}
		}

		callbacks := &providerAuthenticationCallbacks{diagnostics: output, provider: index, clientJwtPath: clientJwtPath, networkJwtPath: networkJwtPath, cancel: cancel, custody: keyOwner}
		boundRefresh := &providerBoundRefresh{original: byClientJwt, callbacks: callbacks}
		refreshSub := api.AddJwtRefreshListener(boundRefresh)
		integritySub := api.AddClientRefreshIntegrityListener(boundRefresh)
		logoutSub := api.AddAuthLogoutListener(callbacks)
		defer func() {
			// Callbacks can cancel, but only this enclosing owner joins them.
			returnErr = errors.Join(returnErr, api.CloseAndWait(context.Background()))
			refreshSub.Close()
			integritySub.Close()
			logoutSub.Close()
			returnErr = errors.Join(returnErr, callbacks.failure())
		}()

		certPem, keyPem, _ := readProviderTlsCertAndKey()
		// only the run's one gossip node has an extender identity: the
		// extender slot's, kept under its own client id
		var extenderKeySeed []byte
		var extenderKeyClientId connect.Id
		if extenderNode {
			extenderKeySeed, _ = readProviderExtenderKeySeed(clientId)
			extenderKeyClientId = clientId
		}
		// the provider extender role is asked for on the direct slot alone: it
		// binds and forwards on this host, outside a proxy slot's proxy, so a
		// run of proxy slots runs none (connect#227, owner 2026-11-18). The sdk
		// holds it off in a proxied space whatever is asked.
		extenderRole := extenderNode && proxySettings == nil
		settings := providerSlotDeviceSettings(self.closeReportDomainHash, extenderRole)
		settings.KeyMaterial = providerDeviceKeyMaterial(seed, certPem, keyPem, extenderKeySeed, extenderNode)
		applyProviderMemoryTarget(settings, self.memoryPlan.DeviceMemoryTargetByteCount)
		settings.ProviderDialContextSettings = self.testEgressDialer
		if proxySettings != nil {
			// the exit's udp through the slot's proxy, where the proxy carries
			// udp, and nowhere else (proxy_slot_udp.go)
			var dialContext connect.DialContextFunction
			if self.testEgressDialer != nil {
				dialContext = self.testEgressDialer.DialContext
			}
			slotUdp := newProxySlotUdp(proxyCtx, proxySettings, self.proxySlotUdpSettings(), dialContext, func(mode proxySlotUdpMode, cause error, retry time.Duration) {
				reportProxySlotUdp(output, index, proxySettings, mode, cause, retry)
			})
			defer slotUdp.close()
			settings.ProviderDialContextSettings = slotUdp.providerDialContextSettings(self.testEgressDialer)
		}
		// the slot's share limits and month's data outlive this run
		// (provide_share.go); without the folder they last the run
		if shareDir, err := providerShareStorageDir(proxySettings); err == nil {
			settings.ProvideShareStorageDir = shareDir
		} else {
			fmt.Fprintf(os.Stderr, "provider %d share limits kept for this run only: %v\n", index, err)
		}
		if hooks, ok := proxyCtx.Value(providerRegistrationHooksKey{}).(providerRegistrationHooks); ok && hooks.beforeDevice != nil {
			if err := hooks.beforeDevice(providerRegistrationSlot(proxySettings), settings); err != nil {
				return err
			}
		}
		device, err := newProviderDeviceLocal(
			proxyCtx,
			networkSpace,
			clientStrategySettings,
			byClientJwt,
			fmt.Sprintf("provider %s %s", runtime.GOOS, RequireVersion()),
			settings,
			workProfile,
			providerRegistrationSlot(proxySettings),
			clientId,
			contractProfile,
		)
		if err != nil {
			if workProfile != nil || contractProfile != nil {
				output.observe(captureEvent, index, true, err, 0, nil)
			}
			return err
		}
		defer func() {
			returnErr = errors.Join(returnErr, device.CloseAndWait(context.Background()))
		}()

		// the host's share limits, split over the slots, over what the slot
		// keeps; a run without the flags keeps those (provide_share.go)
		if self.shareFlags.set() {
			device.SetProvideShareLimits(self.shareFlags.slotLimits(device.GetProvideShareLimits(), len(providers)))
		}
		// Always-on public mode includes network and friends/family service,
		// matching the SDK's hierarchical provide contract.
		device.SetProvideControlMode(sdk.ProvideControlModeAlways)
		// the device's own registration requirement, which a capture profile
		// turned on above (newProviderDeviceLocal) and a plain launch leaves off
		progressGeneration, err := progress.attachWithKeyRegistration(proxyCtx, providerRegistrationSlot(proxySettings), device, settings.ClientKeyRegistrationRequired)
		if err != nil {
			return err
		}
		defer progress.retire(providerRegistrationSlot(proxySettings), progressGeneration)

		keyMaterial := device.GetKeyMaterial()
		if !bytes.Equal(keyMaterial.GetClientKeySeed(), seed) {
			return errors.New("provider device changed its retained registration key")
		}
		persistProviderAuxiliaryKeyMaterial(output, index, keyMaterial, extenderKeyClientId)
		observeProviderExtenderIdentity(output, index, keyMaterial.GetExtenderKeySeed())
		// a reviewed capture launch runs only what its profile names
		if minerFleetAutoSignEnabled() && workProfile == nil && contractProfile == nil {
			stopFleetAutoSign := startProviderFleetAutoSign(proxyCtx, device.GetApi(), clientId, seed, index, os.Stderr)
			defer stopFleetAutoSign()
		}
		// one line per change, so the activation prints once it settles and
		// nothing repeats while it holds (connect/EXTENDER.md F3, G3)
		extenderStatusListener := newProviderExtenderStatusListener(output, index).withStanding(extenderStandings, extenderBindFix)
		if extenderRole {
			extenderStatusListener.portMapping = portMapping
		}
		extenderStatusSub := device.AddExtenderProvideStatusChangeListener(extenderStatusListener)
		defer extenderStatusSub.Close()

		if hooks, ok := proxyCtx.Value(providerRegistrationHooksKey{}).(providerRegistrationHooks); ok && hooks.afterDevice != nil {
			hooks.afterDevice()
		}
		select {
		case <-proxyCtx.Done():
		}
		return nil
	}

	var wg sync.WaitGroup
	results := make(chan error, len(providers))
	for index, proxySettings := range providers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var result error
			defer func() {
				if cause := recover(); cause != nil {
					if original, ok := cause.(error); ok {
						result = original
					} else {
						result = errors.New("provider worker panicked")
					}
				}
				if result != nil {
					if workProfile != nil || contractProfile != nil {
						// A complete launch cannot leave its other declared members
						// running after one actual owner failed admission.
						cancel()
					}
					output.observe(providerWorkerFailed, uint64(index), true, result, 0, nil)
				}
				results <- result
			}()
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(index) * 100 * time.Millisecond):
			}
			if ctx.Err() != nil {
				return
			}
			output.observe(providerStarted, uint64(index), true, nil, 0, nil)
			result = provideWithProxy(uint64(index), proxySettings)
		}()
	}
	wg.Wait()
	cancel()
	close(results)
	for result := range results {
		returnErr = errors.Join(returnErr, result)
	}
	if quarantined.Load() {
		returnErr = errors.Join(returnErr, errProviderNetworkSignInQuarantined)
	}
	return returnErr
}

// errProviderNetworkSignInQuarantined ends a run whose rejected network
// sign-in was set aside (--quarantine-rejected-sign-in).
var errProviderNetworkSignInQuarantined = errors.New("the rejected network sign-in was set aside")

// providerQuarantinedExitCode tells the supervisor that this child set its
// rejected network sign-in aside (EX_TEMPFAIL): it signs in again and starts
// the child, without the crash backoff.
const providerQuarantinedExitCode = 75

// providerRunExitCode is the process exit code a run's error asks for, if any.
func providerRunExitCode(err error) (int, bool) {
	if errors.Is(err, errProviderNetworkSignInQuarantined) {
		return providerQuarantinedExitCode, true
	}
	return 0, false
}

// Resolves the shared auth, network, proxy and provider state directory.
// URNETWORK_STATE_DIR overrides ~/.urnetwork; resolution creates no files.
func providerStateDir() (string, error) {
	if override := strings.TrimSpace(os.Getenv("URNETWORK_STATE_DIR")); override != "" {
		absolute, err := filepath.Abs(override)
		if err != nil {
			return "", err
		}
		return filepath.Clean(absolute), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".urnetwork"), nil
}

// Resolves one file in the selected state directory without creating it.
func providerStatePath(name string) (string, error) {
	dir, err := providerStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// providerClientJwtPath gives each independently connected proxy provider a
// stable renewable client identity without placing proxy credentials in a
// filename. The direct (non-proxy) provider keeps the simple legacy-adjacent
// name.
func providerClientJwtPath(proxySettings *connect.ProxySettings) (string, error) {
	return providerStatePath(providerClientJwtName(proxySettings))
}

// providerClientJwtName is the file name of a slot's client credential in its
// state directory.
func providerClientJwtName(proxySettings *connect.ProxySettings) string {
	if proxySettings == nil {
		return ".provider.jwt"
	}
	key := proxySettings.Network + "\x00" + proxySettings.Address
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf(".provider-%x.jwt", sum[:8])
}

// readProviderClientKeySeed loads the Ed25519 seed for the provider
// client's long-lived identity key from `~/.urnetwork/.provider.key`.
// Returns (nil, nil) when the file does not exist — a fresh install.
// The file is the raw 32-byte seed; no encoding.
func readProviderClientKeySeed() ([]byte, error) {
	p, err := providerStatePath(".provider.key")
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// writeProviderClientKeySeed persists the Ed25519 seed to
// `~/.urnetwork/.provider.key` with 0600 permissions (sensitive
// material — anyone with this file can impersonate the provider
// against the platform identity layer).
func writeProviderClientKeySeed(seed []byte) error {
	p, err := providerStatePath(".provider.key")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, seed, 0600)
}

// providerDeviceKeyMaterial is the identity material the provider device is
// built with. The space keeps no local state, so the extender's keys live in
// the provider state directory and ride the key material of the one slot whose
// space runs the run's gossip node, and the provider extender role when that
// slot is the direct one (`extenderNode`, the extender slot):
//   - the extender identity seed (connect/EXTENDER.md B1, G2): without it the
//     role would activate under a new key every launch and the operator would
//     revoke the old one as fast as it publishes it.
//   - the file the lag.dev measurement key is kept in (lag.dev/PLAN.md C4),
//     which the role creates at its first start and asks the operator to
//     certify. Without it the role serves no measurement name, which left
//     lag.dev with no extender to offer.
//
// Every other slot's space reads the extender slot's stack and runs no node,
// so its material carries neither (connect#227).
func providerDeviceKeyMaterial(clientKeySeed []byte, certPem []byte, keyPem []byte, extenderKeySeed []byte, extenderNode bool) *sdk.DeviceLocalKeyMaterial {
	keyMaterial := sdk.NewDeviceLocalKeyMaterial(clientKeySeed, certPem, keyPem)
	if !extenderNode {
		return keyMaterial
	}
	keyMaterial.SetExtenderKeySeed(extenderKeySeed)
	if measurementKeyFile, err := providerStatePath(providerExtenderMeasurementKeyFileName); err == nil {
		keyMaterial.SetExtenderMeasurementKeyFile(measurementKeyFile)
	}
	return keyMaterial
}

// The provider state file of the extender's lag.dev measurement key: a PEM
// private key the sdk role writes 0600 when it is absent.
const providerExtenderMeasurementKeyFileName = ".provider.extender.measurement.key"

// The provider state file every slot of a run read and wrote its extender
// identity seed through, before each gossip node kept its own
// (providerExtenderKeyFileName). readProviderExtenderKeySeed hands it to the
// first node that needs a key.
const providerLegacyExtenderKeyFileName = ".provider.extender.key"

// The provider state file of the extender identity seed of the gossip node
// that provider client `clientId` runs (connect/EXTENDER.md B1): one file per
// node, so no two nodes present one key and one peer id (connect#227). The
// seed is also the identity the node's provider extender role activates.
func providerExtenderKeyFileName(clientId connect.Id) string {
	return fmt.Sprintf(".provider.extender.%s.key", clientId)
}

// readProviderExtenderKeySeed loads the extender identity seed of the gossip
// node that provider client `clientId` runs. Returns (nil, nil) when it has
// none -- a node that has not run before -- and its space makes one, which the
// run writes back (writeProviderExtenderKeySeed). The file is the raw 32-byte
// seed; no encoding, exactly as the client key seed beside it.
//
// An install from before nodes kept their own keys has one
// `.provider.extender.key`, which every slot of a run read and wrote. The first
// node to find its own file missing adopts that one, renamed to its own name,
// so an install that ran one node keeps its peer id and its extender record.
// The rename is the claim: once it is done no other node, of this process or
// another on the same state directory, can find the file, and a node that
// finds neither file starts on a new key rather than reuse one.
func readProviderExtenderKeySeed(clientId connect.Id) ([]byte, error) {
	p, err := providerStatePath(providerExtenderKeyFileName(clientId))
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if !errors.Is(err, os.ErrNotExist) {
		return b, err
	}
	legacyPath, err := providerStatePath(providerLegacyExtenderKeyFileName)
	if err != nil {
		return nil, err
	}
	if err := os.Rename(legacyPath, p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return os.ReadFile(p)
}

// writeProviderExtenderKeySeed persists the extender identity seed of the
// gossip node that provider client `clientId` runs, with 0600 permissions
// (sensitive material -- anyone with this file can present the node's
// extender identity to the mesh and to the operator).
func writeProviderExtenderKeySeed(clientId connect.Id, extenderKeySeed []byte) error {
	p, err := providerStatePath(providerExtenderKeyFileName(clientId))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, extenderKeySeed, 0600)
}

// readProviderTlsCertAndKey loads the sequence-level TLS server cert
// chain and matching private key from `~/.urnetwork/.provider.cert`
// (PEM, leaf first, possibly chained) and the private key from the
// same file (the PEM blocks are concatenated: cert blocks first,
// then a single `PRIVATE KEY` block). Returns (nil, nil, nil) when
// the file does not exist.
func readProviderTlsCertAndKey() (certPem []byte, keyPem []byte, returnErr error) {
	p, err := providerStatePath(".provider.cert")
	if err != nil {
		return nil, nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	// Split into cert blocks and the private key block.
	rest := b
	for {
		block, next := pem.Decode(rest)
		if block == nil {
			break
		}
		// re-encode the block so the output is canonical PEM (one
		// trailing newline per block).
		blockPem := pem.EncodeToMemory(block)
		if block.Type == "CERTIFICATE" {
			certPem = append(certPem, blockPem...)
		} else {
			// First non-cert block (typically `PRIVATE KEY` or
			// `EC PRIVATE KEY`) is treated as the key. Stop after
			// the first key block.
			keyPem = blockPem
			break
		}
		rest = next
	}
	return certPem, keyPem, nil
}

// writeProviderTlsCertAndKey persists the sequence-level TLS server
// cert and private key to `~/.urnetwork/.provider.cert` with 0600
// permissions. The cert blocks are written first, then the private
// key block, so the on-disk file is a self-contained PEM bundle.
func writeProviderTlsCertAndKey(certPem, keyPem []byte) error {
	p, err := providerStatePath(".provider.cert")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	out := make([]byte, 0, len(certPem)+len(keyPem))
	out = append(out, certPem...)
	out = append(out, keyPem...)
	return os.WriteFile(p, out, 0600)
}

type Status struct {
	diagnostics *providerDiagnostics
	progress    *providerProgressOwner
}

func (self *Status) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/provider-progress" {
		serveProviderProgress(w, r, self.progress)
		return
	}
	type WarpStatusResult struct {
		Version       string                    `json:"version,omitempty"`
		ConfigVersion string                    `json:"config_version,omitempty"`
		Status        string                    `json:"status"`
		ClientAddress string                    `json:"client_address,omitempty"`
		Host          string                    `json:"host"`
		Diagnostics   *providerDiagnosticStatus `json:"diagnostics,omitempty"`
	}

	result := &WarpStatusResult{
		Version: RequireVersion(),
		// ConfigVersion: RequireConfigVersion(),
		Status:      "ok",
		Host:        RequireHost(),
		Diagnostics: self.diagnostics.snapshot(),
	}

	responseJson, err := json.Marshal(result)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(responseJson)
}

func Host() (string, error) {
	host := os.Getenv("WARP_HOST")
	if host != "" {
		return host, nil
	}
	host, err := os.Hostname()
	if err == nil {
		return host, nil
	}
	return "", errors.New("WARP_HOST not set")
}

func RequireHost() string {
	host, err := Host()
	if err != nil {
		panic(err)
	}
	return host
}

func RequireVersion() string {
	if version := os.Getenv("WARP_VERSION"); version != "" {
		return version
	}
	return Version
}

func proxyAuthAdd(opts docopt.Opts) {
	proxyConfig := readProxyConfig()

	key, _ := opts.String("key")
	user, _ := opts.String("proxy_user")
	password, _ := opts.String("proxy_password")

	if proxyConfig.Auths == nil {
		proxyConfig.Auths = map[string]*ProxyAuth{}
	}

	if _, ok := proxyConfig.Auths[key]; ok {
		if force, _ := opts.Bool("-f"); !force {
			fmt.Printf("auth key \"%s\" exists. Overwrite? [yN]\n", key)

			reader := bufio.NewReader(os.Stdin)
			confirm, _ := reader.ReadString('\n')
			if strings.ToLower(strings.TrimSpace(confirm)) != "y" {
				return
			}
		}
	}

	proxyConfig.Auths[key] = &ProxyAuth{
		User:     user,
		Password: password,
	}

	writeProxyConfig(proxyConfig)
}

func proxyAuthRemove(opts docopt.Opts) {
	proxyConfig := readProxyConfig()

	if all, _ := opts.Bool("--all"); all {
		clear(proxyConfig.Auths)
	} else {

		key, _ := opts.String("key")

		if proxyConfig.Auths == nil {
			proxyConfig.Auths = map[string]*ProxyAuth{}
		}

		delete(proxyConfig.Auths, key)
	}

	writeProxyConfig(proxyConfig)
}

func proxyAdd(opts docopt.Opts) {
	proxyConfig := readProxyConfig()

	allKeyAddress := []string{}
	if allKeyAddressAny, ok := opts["<key_address>"]; ok {
		allKeyAddress = append(allKeyAddress, allKeyAddressAny.([]string)...)
	}
	if proxyPath, _ := opts.String("--proxy_file"); proxyPath != "" {
		b, err := os.ReadFile(proxyPath)
		if err != nil {
			panic(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && line[0] != '#' {
				allKeyAddress = append(allKeyAddress, line)
			}
		}
	}

	if proxyConfig.Servers == nil {
		proxyConfig.Servers = map[string]string{}
	}

	for _, keyAddress := range allKeyAddress {
		var key string
		var proxyAddress string
		i := strings.Index(keyAddress, "@")
		if 0 <= i {
			key = keyAddress[:i]
			proxyAddress = keyAddress[i+1:]
		} else {
			key = ""
			proxyAddress = keyAddress
		}

		address, user, password := parseProxyAddress(proxyAddress)
		if proxyConfig.Auths != nil {
			proxyAuth, ok := proxyConfig.Auths[key]
			if ok {
				user = proxyAuth.User
				password = proxyAuth.Password
			}
		}

		if currentKey, ok := proxyConfig.Servers[proxyAddress]; ok && currentKey != key {
			if force, _ := opts.Bool("-f"); !force {
				fmt.Printf(
					"server %s (%s/%s) exists with different key. Change key? [yN]\n",
					address,
					obfuscateUser(user),
					obfuscatePassword(password),
				)

				reader := bufio.NewReader(os.Stdin)
				confirm, _ := reader.ReadString('\n')
				if strings.ToLower(strings.TrimSpace(confirm)) != "y" {
					return
				}
			}
		}

		fmt.Printf(
			"added server %s (%s/%s)\n",
			address,
			obfuscateUser(user),
			obfuscatePassword(password),
		)

		proxyConfig.Servers[proxyAddress] = key
	}

	writeProxyConfig(proxyConfig)
}

func proxyRemove(opts docopt.Opts) {
	proxyConfig := readProxyConfig()

	if all, _ := opts.Bool("--all"); all {
		clear(proxyConfig.Servers)
	} else {

		allKeyAddress := []string{}
		if allKeyAddressAny, ok := opts["<key_address>"]; ok {
			allKeyAddress = append(allKeyAddress, allKeyAddressAny.([]string)...)
		}

		if proxyConfig.Servers == nil {
			proxyConfig.Servers = map[string]string{}
		}

		for _, keyAddress := range allKeyAddress {
			var key string
			var address string
			i := strings.Index(keyAddress, "@")
			if 0 <= i {
				key = keyAddress[:i]
				address = keyAddress[i+1:]
			} else {
				key = ""
				address = keyAddress
			}

			if key == "" || proxyConfig.Servers[address] == key {
				delete(proxyConfig.Servers, address)
			}
		}
	}

	writeProxyConfig(proxyConfig)
}

type ProxyConfig struct {
	Auths map[string]*ProxyAuth `json:"auths"`
	// TODO is there a use case for multiple keys to the same address?
	// address -> key
	Servers map[string]string `json:"servers"`
}

type ProxyAuth struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

func readProxySettings() []*connect.ProxySettings {
	return proxySettingsOf(readProxyConfig())
}

// proxySettingsOf is one slot's settings for each proxy server of a proxy
// configuration.
func proxySettingsOf(proxyConfig *ProxyConfig) []*connect.ProxySettings {
	if proxyConfig.Servers == nil {
		return nil
	}

	var allProxySettings []*connect.ProxySettings
	for proxyAddress, key := range proxyConfig.Servers {
		address, user, password := parseProxyAddress(proxyAddress)
		proxySettings := &connect.ProxySettings{
			Network: "tcp",
			Address: address,
		}
		if user != "" || password != "" {
			proxySettings.Auth = &proxy.Auth{
				User:     user,
				Password: password,
			}
		}
		if proxyConfig.Auths != nil {
			proxyAuth, ok := proxyConfig.Auths[key]
			if ok {
				proxySettings.Auth = &proxy.Auth{
					User:     proxyAuth.User,
					Password: proxyAuth.Password,
				}
			}
		}
		allProxySettings = append(allProxySettings, proxySettings)
	}

	return allProxySettings
}

func parseProxyAddress(proxyAddress string) (address string, user string, password string) {
	r := regexp.MustCompile("^(.*:\\d*):([^:]*):([^:]*)$")
	groups := r.FindStringSubmatch(proxyAddress)
	if groups != nil {
		address = groups[1]
		user = groups[2]
		password = groups[3]
		return
	}
	// assume host:port
	address = proxyAddress
	return
}

func obfuscateUser(user string) string {
	if user == "" {
		return "<no user>"
	} else if len(user) < 6 {
		return "***"
	} else {
		return fmt.Sprintf("%s***%s", user[:2], user[len(user)-2:])
	}
}

func obfuscatePassword(password string) string {
	if password == "" {
		return "<no password>"
	} else if len(password) < 6 {
		return "***"
	} else {
		return fmt.Sprintf("%s***%s", password[:2], password[len(password)-2:])
	}
}

// Proxy selection follows the same state directory as its provider credentials.
func readProxyConfig() *ProxyConfig {
	dir, err := providerStateDir()
	if err != nil {
		panic(err)
	}
	proxyConfig, err := readProxyConfigIn(dir)
	if err != nil {
		panic(err)
	}
	return proxyConfig
}

// The proxy file of one state directory, empty without one.
func readProxyConfigIn(dir string) (*ProxyConfig, error) {
	b, err := os.ReadFile(filepath.Join(dir, "proxy"))
	if errors.Is(err, os.ErrNotExist) {
		return &ProxyConfig{}, nil
	}
	if err != nil {
		return nil, err
	}

	var proxyConfig ProxyConfig
	if err := json.Unmarshal(b, &proxyConfig); err != nil {
		return nil, err
	}
	return &proxyConfig, nil
}

// Updates only the selected directory's proxy configuration.
func writeProxyConfig(proxyConfig *ProxyConfig) {
	proxyPath, err := providerStatePath("proxy")
	if err != nil {
		panic(err)
	}

	b, err := json.Marshal(proxyConfig)
	if err != nil {
		panic(err)
	}

	err = os.WriteFile(proxyPath, b, 0700)
	if err != nil {
		panic(err)
	}
}
