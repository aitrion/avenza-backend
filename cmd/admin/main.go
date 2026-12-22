// Command admin holds operator tasks that must never be exposed over HTTP.
//
//	go run ./cmd/admin create-super-admin --email admin@example.com --name "Platform Admin"
//
// The password is read from ADMIN_PASSWORD or prompted for without echo.
// Only MONGO_URI and MONGO_DB_NAME are needed (from the environment or .env).
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"go.uber.org/zap"
	"golang.org/x/term"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/config"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/database"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/password"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

const usage = `Usage:
  admin create-super-admin --email <email> --name <name>

Environment:
  MONGO_URI, MONGO_DB_NAME   database to write to (required)
  ADMIN_PASSWORD             the new admin's password (otherwise prompted)
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "admin: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "create-super-admin" {
		fmt.Fprint(stderr, usage)
		return errors.New("unknown or missing command")
	}
	fs := flag.NewFlagSet("create-super-admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	email := fs.String("email", "", "admin email address")
	name := fs.String("name", "", "admin display name")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(*email))
	if err != nil || addr.Name != "" {
		return errors.New("--email must be a plain email address")
	}
	normalized := user.NormalizeEmail(addr.Address)
	displayName := strings.TrimSpace(*name)
	if displayName == "" || len(displayName) > 100 {
		return errors.New("--name is required (at most 100 characters)")
	}

	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("load .env: %w", err)
	}
	mcfg, err := config.LoadMongo()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, err := database.Connect(ctx, mcfg, "avenza-admin-cli")
	if err != nil {
		return err
	}
	defer func() { _ = db.Disconnect(context.WithoutCancel(ctx)) }()

	repo := user.NewRepository(db.DB())
	if err := repo.EnsureIndexes(ctx); err != nil {
		return err
	}
	auditRepo := audit.NewRepository(db.DB())
	if err := auditRepo.EnsureIndexes(ctx); err != nil {
		return err
	}
	users := user.NewService(repo, audit.NewService(auditRepo, zap.NewNop()))

	// Check before asking for a password, so a re-run is quick and harmless.
	existing, err := users.FindByEmail(ctx, normalized)
	switch {
	case err == nil && existing.PlatformRole == user.PlatformRoleSuperAdmin:
		fmt.Fprintf(stdout, "Super admin %s already exists; nothing changed.\n", normalized)
		return nil
	case err == nil:
		return fmt.Errorf("%s belongs to an existing non-admin account; refusing to change its role", normalized)
	case !errors.Is(err, user.ErrNotFound):
		return err
	}

	pw, err := readPassword(stderr)
	if err != nil {
		return err
	}
	if err := password.Validate(pw); err != nil {
		var pe *password.PolicyError
		if errors.As(err, &pe) {
			return fmt.Errorf("password rejected: %s", pe.Message)
		}
		return err
	}
	hasher, err := password.NewHasher(ctx, password.DefaultParams)
	if err != nil {
		return err
	}
	hash, err := hasher.Hash(ctx, pw)
	if err != nil {
		return err
	}

	u, created, err := users.EnsureSuperAdmin(ctx, normalized, displayName, hash)
	switch {
	case errors.Is(err, user.ErrRoleConflict):
		return fmt.Errorf("%s belongs to an existing non-admin account; refusing to change its role", normalized)
	case err != nil:
		return err
	case !created:
		fmt.Fprintf(stdout, "Super admin %s already exists; nothing changed.\n", normalized)
	default:
		fmt.Fprintf(stdout, "Created super admin %s (id %s). Sign in at the web app's /login.\n", u.Email, u.ID.Hex())
	}
	return nil
}

// readPassword takes ADMIN_PASSWORD, or prompts twice without echo.
func readPassword(prompt io.Writer) (string, error) {
	if pw := os.Getenv("ADMIN_PASSWORD"); pw != "" {
		return pw, nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		// Piped input (no echo to suppress): read one line.
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read password: %w", err)
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprint(prompt, "Password: ")
	first, err := term.ReadPassword(fd)
	fmt.Fprintln(prompt)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	fmt.Fprint(prompt, "Repeat password: ")
	second, err := term.ReadPassword(fd)
	fmt.Fprintln(prompt)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	if string(first) != string(second) {
		return "", errors.New("passwords do not match")
	}
	return string(first), nil
}
