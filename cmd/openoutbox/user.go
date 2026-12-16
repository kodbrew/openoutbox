package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/kodbrew/openoutbox/internal/admin"
	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/env"
	"github.com/kodbrew/openoutbox/internal/store"
)

// userCmd manages admin UI users:
//
//	openoutbox user create -email E [-name N] [-admin] [-password-link]
//	openoutbox user password-link -email E
//
// create without -password-link reads the password from the terminal (or one line of standard input). A link is a
// one-time link (valid 7 days): the panel path, and the full URL when OPENOUTBOX_ADMIN_PUBLIC_URL is set; it is
// printed to standard output, so run the command interactively, not as a logged job.
func userCmd(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: openoutbox user create|password-link -email E [-name N] [-admin] [-password-link]")
	}
	fs := flag.NewFlagSet("user "+args[0], flag.ContinueOnError)
	email := fs.String("email", "", "email address")
	name := fs.String("name", "", "display name")
	isAdmin := fs.Bool("admin", false, "admin role (default: viewer)")
	link := fs.Bool("password-link", false, "print a one-time link to set the password instead of asking for it")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *email == "" {
		return errors.New("-email is required")
	}
	st, closeDB, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer closeDB()
	publicURL := strings.TrimRight(env.Get("ADMIN_PUBLIC_URL"), "/")
	makeLink := func(tx *store.Store, u store.User, purpose string) error {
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
	}
	switch args[0] {
	case "create":
		role := store.RoleViewer
		if *isAdmin {
			role = store.RoleAdmin
		}
		hash := ""
		if !*link {
			pw, err := readPassword()
			if err != nil {
				return err
			}
			hash = auth.HashPassword(pw)
		}
		return st.InTx(ctx, func(tx *store.Store) error {
			u, err := tx.CreateUser(ctx, *email, *name, role, hash)
			if err != nil {
				return err
			}
			if err := tx.Audit(ctx, store.AuditEntry{Actor: "cli", Action: "user.create", Target: u.Email,
				After: map[string]any{"email": u.Email, "name": u.Name, "role": u.Role, "via": "cli"}}); err != nil {
				return err
			}
			fmt.Fprintf(out, "user %s created (role %s)\n", u.Email, u.Role)
			if *link {
				return makeLink(tx, u, "setup")
			}
			return nil
		})
	case "password-link":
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
			return makeLink(tx, u, purpose)
		})
	}
	return fmt.Errorf("user: unknown command %q", args[0])
}

func readPassword() (string, error) {
	read := func(prompt string) (string, error) {
		fmt.Fprint(os.Stderr, prompt)
		if term.IsTerminal(int(os.Stdin.Fd())) {
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			return string(b), err
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !(errors.Is(err, io.EOF) && line != "") {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	pw, err := read("Password: ")
	if err != nil {
		return "", err
	}
	if err := auth.CheckPasswordPolicy(pw); err != nil {
		return "", err
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		again, err := read("Repeat password: ")
		if err != nil {
			return "", err
		}
		if again != pw {
			return "", errors.New("passwords do not match")
		}
	}
	return pw, nil
}
