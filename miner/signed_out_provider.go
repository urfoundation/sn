// A device whose provider was signed out stays blocked across restarts. A
// person who signs in again on it gets a new provider at the next start: the
// sign-in sets the blocked identity aside (clientauth.SetAsideSignedOutProvider)
// and says so.
package miner

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/docopt/docopt-go"

	"github.com/urfoundation/sn/clientauth"
)

// Whether a person made this sign-in: with an auth code, which works once and
// comes from their account, or in a terminal. auth-provide signs in at every
// start of a container or a service, and a password on a script's command line
// says nothing about a person, so neither brings a signed-out provider back.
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
	return terminal
}

// setAsideSignedOutProvider runs after a sign-in was written to jwtPath, and
// tells out what happened to the old identity when it was set aside.
func setAsideSignedOutProvider(opts docopt.Opts, jwtPath string, out io.Writer) error {
	if !signInByPerson(opts, cliIsTerminal(os.Stdin)) {
		return nil
	}
	dir, err := clientauth.SetAsideSignedOutProvider(jwtPath, time.Now())
	if err != nil {
		return fmt.Errorf("you're signed in, but this device's signed-out miner identity couldn't be set aside: %w", err)
	}
	if dir != "" {
		fmt.Fprintf(out, signedOutProviderText, dir)
	}
	return nil
}

const signedOutProviderText = `This device had been signed out, and its old miner identity can't be used again.
The old identity is kept in %s
The next start registers this device as a new miner:
  - Its record starts again.
  - Set its payout address again with provider setup, or it earns nothing. Skip this if your account has one payout address for all devices.
  - If you bound it to your own hotkey, bind it again. A Top 200 spot claimed in the app chooses its devices by itself.
`
