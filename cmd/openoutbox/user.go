package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/kodbrew/openoutbox/internal/admin"
	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/env"
	"github.com/kodbrew/openoutbox/internal/store"
)

// userCmd is the recovery tool for the admin UI's users (the first admin is created on the panel's first-run
// screen; further users are invited there):
//
//	openoutbox user password-link -email E
//
// It prints a one-time link (valid 7 days) to set or reset the user's password, for a sole admin who is locked out:
// the panel path, and the full URL when OPENOUTBOX_ADMIN_PUBLIC_URL is set. It goes to standard output, so run the
// command interactively, not as a logged job.
func userCmd(ctx context.Context, args []string, out io.Writer) error {
	const usage = "usage: openoutbox user password-link -email E"
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] != "password-link" {
		return fmt.Errorf("user: unknown command %q (%s)", args[0], usage)
	}
	fs := flag.NewFlagSet("user password-link", flag.ContinueOnError)
	email := fs.String("email", "", "email address")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *email == "" {
		return errors.New("-email is required")
	}
	st, _, closeDB, err := openStore(ctx, false, false, cmdLogger())
	if err != nil {
		return err
	}
	defer closeDB()
	publicURL := strings.TrimRight(env.Get("ADMIN_PUBLIC_URL"), "/")
	return st.InTx(ctx, func(tx *store.Store) error {
		u, err := tx.UserByEmail(ctx, *email)
		if err != nil {
			return fmt.Errorf("user %s: %w", *email, err)
		}
		if u.SSO() {
			return errors.New("this account signs in with single sign-on")
		}
		purpose := "reset"
		if !u.HasPassword() {
			purpose = "setup"
		}
		if err := tx.Audit(ctx, store.AuditEntry{Actor: "cli", Action: "user.password_link", Target: u.Email,
			After: map[string]any{"purpose": purpose}}); err != nil {
			return err
		}
		tok := auth.RandomToken(32)
		if err := tx.SetPasswordLink(ctx, u.ID, auth.HashToken(tok), purpose, admin.LinkTTL); err != nil {
			return err
		}
		fmt.Fprintf(out, "one-time link (valid 7 days): %s\n", admin.SetupPath(tok))
		if full := admin.SetupURL(publicURL, tok); full != "" {
			fmt.Fprintf(out, "full URL: %s\n", full)
		} else {
			fmt.Fprintf(out, "open it on the panel's address, for example http://<server>:8081%s\n", admin.SetupPath(tok))
		}
		return nil
	})
}
