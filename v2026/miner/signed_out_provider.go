// A device whose provider was signed out stays blocked across restarts. A
// person who signs in again on it gets a new provider at the next start: the
// sign-in sets the blocked identity aside (clientauth.SetAsideSignedOutProvider)
// and says so.
package miner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/docopt/docopt-go"

	"github.com/urfoundation/sn/v2026/clientauth"
)

// Whether a person made this sign-in: with an auth code, which works once and
// comes from their account, or with a password typed in a terminal.
// auth-provide signs in at every start of a container or a service, and a
// password on the command line may be a script's, in a terminal too, so
// neither brings a signed-out provider back.
func signInByPerson(opts docopt.Opts, terminal bool) bool {
	if authProvide, _ := opts.Bool("auth-provide"); authProvide {
		return false
	}
	if _, err := opts.String("--hotkey_seed_file"); err == nil {
		return false
	}
	if _, err := opts.String("--user_auth"); err != nil {
		return true
	}
	password, _ := opts.String("--password")
	return password == "" && terminal
}

// setAsideSignedOutProvider runs after a sign-in was written to jwtPath, and
// tells out what happened to the old identity when it was set aside, or how a
// person brings the device back when this sign-in wasn't one.
func setAsideSignedOutProvider(opts docopt.Opts, jwtPath string, out io.Writer) error {
	if !signInByPerson(opts, cliIsTerminal(os.Stdin)) {
		if signedOut, err := clientauth.SignedOutProvider(jwtPath); err == nil && signedOut {
			fmt.Fprintln(out, signedOutProviderSignInText)
		}
		return nil
	}
	dir, err := clientauth.SetAsideSignedOutProvider(jwtPath, time.Now())
	if errors.Is(err, clientauth.ErrProviderRunning) {
		return errors.New(signedOutProviderRunningText)
	}
	if err != nil {
		return fmt.Errorf("you're signed in, but this device's signed-out miner identity couldn't be set aside: %w", err)
	}
	if dir != "" {
		fmt.Fprintf(out, signedOutProviderText, dir)
	}
	return nil
}

// What a start of a signed-out provider says.
const signedOutProviderStartText = "This device was signed out. To mine again, run provider login, then provider start. It starts as a new miner."

const signedOutProviderSetupText = "This device was signed out. Sign in again to set it up as a new miner."

const signedOutProviderSignInText = "This device was signed out. To mine again, sign in with a code, or leave out --password and type it when asked."

const signedOutProviderRunningText = "you're signed in, but this device's signed-out miner is still running. Stop the provider, then sign in again."

const signedOutProviderText = `This device had been signed out, and its old miner identity can't be used again.
The old identity is kept in %s
The next start registers this device as a new miner:
  - Its record starts again.
  - Set its payout address again with provider setup, or the pool pays it nothing. Skip this if your account has one payout address for all devices.
  - If you bound it to your own hotkey, bind it again. A Top 200 spot claimed in the app chooses its devices by itself.
`
