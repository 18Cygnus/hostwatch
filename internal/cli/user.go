package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/config"
)

const (
	createAdminUsage = `usage: hw user create-admin --email EMAIL --name NAME [--public-url URL] [--config-dir DIR] [--data-dir DIR]

Stop the hub first. The password is asked for, or read as one line from standard input.
--public-url is used only when the hub has none yet.
`
	resetPasswordUsage = `usage: hw user reset-password --email EMAIL [--config-dir DIR] [--data-dir DIR]

Stop the hub first. The password is asked for, or read as one line from standard input.
`
	publicURLUsage = `usage: hw public-url set URL [--config-dir DIR] [--data-dir DIR]

Stop the hub first. URL is an http or https origin, such as https://hub.example.net.
`
)

func createAdmin(args []string, stdout, stderr io.Writer) int {
	const command = "hw user create-admin"
	var email, name string
	cfg, code, ok := loadConfig(command, createAdminUsage, args, stdout, stderr, func(f *flag.FlagSet) {
		f.StringVar(&email, "email", "", "")
		f.StringVar(&name, "name", "", "")
	})
	if !ok {
		return code
	}
	email, isEmail := auth.Email(email)
	if length := utf8.RuneCountInString(name); !isEmail || length < 1 || length > 100 || !utf8.ValidString(name) {
		fmt.Fprintln(stderr, command+": give --email with an e-mail address and --name with 1 to 100 characters")
		return exitUsage
	}
	return stoppedHub(command, cfg, stderr, func(ctx context.Context, accounts *auth.Service) error {
		if _, err := accounts.UserByEmail(ctx, email); !errors.Is(err, auth.ErrNotFound) {
			if err == nil {
				err = fmt.Errorf("%s already has an account: set its password with hw user reset-password", email)
			}
			return err
		}
		setup := accounts.SetupOpen(ctx)
		if setup != nil && !errors.Is(setup, auth.ErrSetupCompleted) {
			return setup
		}
		settings, err := accounts.Settings(ctx)
		if err != nil {
			return err
		}
		input := newInput(os.Stdin, stderr)
		publicURL := settings.PublicURL
		if publicURL == "" {
			if publicURL, err = input.publicURL(ctx, cfg.PublicURL); err != nil {
				return err
			}
		}
		password, err := input.newPassword(ctx)
		if err != nil {
			return err
		}
		if err := accounts.CreateAdmin(ctx, email, name, password, publicURL); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Created the admin %s. Start the hub and sign in at %s\n", email, publicURL)
		if setup == nil {
			fmt.Fprintln(stdout, `The setup page was skipped: save the recovery key that "hw master-key show" prints, and set the time zone, now UTC, as "Time zone" in docs/deploy/hub.md shows.`)
		}
		return nil
	})
}

func resetPassword(args []string, stdout, stderr io.Writer) int {
	const command = "hw user reset-password"
	var email string
	cfg, code, ok := loadConfig(command, resetPasswordUsage, args, stdout, stderr, func(f *flag.FlagSet) {
		f.StringVar(&email, "email", "", "")
	})
	if !ok {
		return code
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		fmt.Fprintln(stderr, command+": give --email")
		return exitUsage
	}
	return stoppedHub(command, cfg, stderr, func(ctx context.Context, accounts *auth.Service) error {
		user, err := accounts.UserByEmail(ctx, email)
		if errors.Is(err, auth.ErrNotFound) {
			return fmt.Errorf("no account has the email %s", email)
		}
		if err != nil {
			return err
		}
		password, err := newInput(os.Stdin, stderr).newPassword(ctx)
		if err != nil {
			return err
		}
		if err := accounts.ResetPassword(ctx, user.ID, password); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Changed the password of %s and signed it out everywhere. Start the hub.\n", email)
		if !user.DisabledAt.IsZero() {
			fmt.Fprintln(stdout, "This account is switched off and stays that way: another admin has to switch it on.")
		}
		return nil
	})
}

func setPublicURL(args []string, stdout, stderr io.Writer) int {
	const command = "hw public-url set"
	var raw string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		raw, args = args[0], args[1:]
	}
	cfg, code, ok := loadConfig(command, publicURLUsage, args, stdout, stderr)
	if !ok {
		return code
	}
	publicURL, isOrigin := config.PublicOrigin(raw)
	if !isOrigin {
		fmt.Fprint(stderr, command+": give an http or https origin with no path before any flag\n", publicURLUsage)
		return exitUsage
	}
	return stoppedHub(command, cfg, stderr, func(ctx context.Context, accounts *auth.Service) error {
		previous, err := accounts.SetPublicURL(ctx, publicURL)
		if errors.Is(err, auth.ErrNotSetUp) {
			return errors.New("this hub is not set up yet: the setup page asks for the public URL")
		}
		if err != nil {
			return err
		}
		if previous == publicURL {
			fmt.Fprintf(stdout, "The public URL is already %s.\n", publicURL)
			return nil
		}
		fmt.Fprintf(stdout, "Changed the public URL from %s to %s. Start the hub.\nAgents that are already enrolled keep the address they were given.\n", previous, publicURL)
		return nil
	})
}
