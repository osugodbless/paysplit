// Command paysplit-admin runs operator tasks against the PaySplit database.
//
//	paysplit-admin create-admin -email grace@paysplit.test -first-name Grace -last-name Hopper -phone 08031234567 < password.txt
//
// The password is read from the first line of standard input, so it stays
// out of the shell history and the process list.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/osugodbless/paysplit/internal/app"
	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/logx"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const usage = `usage: paysplit-admin create-admin -email EMAIL -first-name NAME -last-name NAME -phone PHONE < password

Commands:
  create-admin   add an admin account; the password is the first line of standard input
`

// maxPasswordBytes bounds what is read from standard input.
const maxPasswordBytes = 1024

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, createAdmin)
	stop()
	os.Exit(code)
}

type creator func(ctx context.Context, in contracts.CreateAdminInput) (*contracts.User, error)

// createAdmin loads the configuration and adds the admin through the app.
func createAdmin(ctx context.Context, in contracts.CreateAdminInput) (*contracts.User, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return app.CreateAdmin(ctx, cfg.DB.URL.Reveal(), logx.New(os.Stderr, slog.LevelWarn), in)
}

// run returns the process exit code: 0 done, 1 failed, 2 bad usage.
func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, create creator) int {
	if len(args) == 0 || args[0] != "create-admin" {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("create-admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var in contracts.CreateAdminInput
	fs.StringVar(&in.Email, "email", "", "the admin's email address")
	fs.StringVar(&in.FirstName, "first-name", "", "first name")
	fs.StringVar(&in.LastName, "last-name", "", "last name")
	fs.StringVar(&in.Phone, "phone", "", "Nigerian mobile number, e.g. 08031234567")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "unexpected arguments: %s\n%s", strings.Join(fs.Args(), " "), usage)
		return 2
	}
	password, err := readPassword(stdin)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "password: %v\n", err)
		return 2
	}
	in.Password = password
	u, err := create(ctx, in)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, describe(err))
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "admin created: %s %s\n", u.ID, u.Email)
	return 0
}

// readPassword reads the first line of r, without its line ending.
func readPassword(r io.Reader) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(r, maxPasswordBytes)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return "", errors.New("send the password as the first line of standard input")
	}
	return line, nil
}

// describe turns an error into a message for the operator, with every
// invalid field listed.
func describe(err error) string {
	var v *validator.Validator
	if errors.As(err, &v) {
		fields := make([]string, 0, len(v.Errors))
		for f, msg := range v.Errors {
			fields = append(fields, "  "+f+": "+msg)
		}
		slices.Sort(fields)
		return "invalid input:\n" + strings.Join(fields, "\n")
	}
	if errors.Is(err, contracts.ErrUserAlreadyExists) {
		return "an account with this email already exists"
	}
	return "create admin: " + err.Error()
}
