// Command createuser creates a local FISCA account without exposing public
// signup. It is safe to run in production because it creates only the account
// explicitly named by the operator and never prints the session token.
//
// Run from apps/api on a machine with database access:
//
//	go run ./cmd/createuser <email> [password] [displayName]
//	printf '%s\n' 'kata-sandi-baru' | go run ./cmd/createuser <email>
//
// If the password is omitted, it is read from stdin. Supplying it as an
// argument may leave it in shell history.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/fisca-app/fisca/apps/api/internal/auth"
	"github.com/fisca-app/fisca/apps/api/internal/config"
	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/envfile"
	"github.com/fisca-app/fisca/apps/api/internal/service"
)

func main() {
	envfile.Load(".env", "../../.env")

	if len(os.Args) < 2 || len(os.Args) > 4 {
		fmt.Fprintln(os.Stderr, "pemakaian: createuser <email> [kata-sandi] [nama-tampilan]")
		os.Exit(2)
	}
	email := strings.TrimSpace(os.Args[1])
	if email == "" {
		log.Fatal("email tidak boleh kosong")
	}

	password, err := readPassword(os.Args[2:])
	if err != nil {
		log.Fatal(err)
	}
	displayName := ""
	if len(os.Args) > 3 {
		displayName = os.Args[3]
	}

	// Hanya DATABASE_URL yang dibaca supaya perintah provisioning tidak
	// bergantung pada konfigurasi runtime API.
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	svc := service.New(pool, &config.Config{})
	if _, err := svc.Q.GetUserByEmail(ctx, email); err == nil {
		log.Fatal("email sudah terdaftar")
	} else if !errors.Is(err, pgx.ErrNoRows) {
		log.Fatalf("memeriksa email: %v", err)
	}

	result, err := svc.Register(ctx, email, password, displayName)
	if err != nil {
		log.Fatalf("membuat akun: %v", err)
	}

	fmt.Printf("akun dibuat: %s (%s)\n", result.User.Email, result.User.ID)
}

func readPassword(args []string) (string, error) {
	if len(args) > 0 {
		password := args[0]
		if err := auth.ValidatePassword(password); err != nil {
			return "", err
		}
		return password, nil
	}

	fmt.Fprint(os.Stderr, "Kata sandi: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("membaca kata sandi dari stdin: %w", err)
	}
	password := strings.TrimRight(line, "\r\n")
	if err := auth.ValidatePassword(password); err != nil {
		return "", err
	}
	return password, nil
}
