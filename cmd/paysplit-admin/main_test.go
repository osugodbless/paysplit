package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

var adminArgs = []string{"create-admin", "-email", "grace@paysplit.test", "-first-name", "Grace", "-last-name", "Hopper", "-phone", "08031234567"}

func TestRun(t *testing.T) {
	t.Parallel()
	id := uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e6f")
	tests := []struct {
		name     string
		args     []string
		stdin    string
		err      error
		code     int
		stdout   string
		stderr   string
		password string // what the creator must get; "" means it must not be called
	}{
		{name: "created", args: adminArgs, stdin: "staple-orbit-lantern\n", code: 0,
			stdout: "admin created: " + id.String() + " grace@paysplit.test", password: "staple-orbit-lantern"},
		{name: "password without newline", args: adminArgs, stdin: "staple-orbit-lantern", code: 0, password: "staple-orbit-lantern"},
		{name: "windows line ending", args: adminArgs, stdin: "staple-orbit-lantern\r\nignored\n", code: 0, password: "staple-orbit-lantern"},
		{name: "no command", args: nil, code: 2, stderr: "usage:"},
		{name: "unknown command", args: []string{"drop-db"}, code: 2, stderr: "usage:"},
		{name: "unknown flag", args: append([]string{"create-admin", "-role", "x"}, adminArgs[1:]...), code: 2, stderr: "-role"},
		{name: "extra argument", args: append(append([]string{}, adminArgs...), "extra"), stdin: "x\n", code: 2, stderr: "unexpected arguments: extra"},
		{name: "no password", args: adminArgs, stdin: "", code: 2, stderr: "first line of standard input"},
		{name: "invalid input", args: adminArgs, stdin: "short\n", password: "short",
			err:  validator.NewValidatorError(map[string]string{"password": "Password must be at least 12 characters", "phone": "bad"}),
			code: 1, stderr: "invalid input:\n  password: Password must be at least 12 characters\n  phone: bad"},
		{name: "email taken", args: adminArgs, stdin: "staple-orbit-lantern\n", password: "staple-orbit-lantern",
			err: contracts.ErrUserAlreadyExists, code: 1, stderr: "already exists"},
		{name: "database down", args: adminArgs, stdin: "staple-orbit-lantern\n", password: "staple-orbit-lantern",
			err: errors.New("connection refused"), code: 1, stderr: "create admin: connection refused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			called := false
			create := func(_ context.Context, in contracts.CreateAdminInput) (*contracts.User, error) {
				called = true
				if in.Password != tt.password || in.Email != "grace@paysplit.test" || in.FirstName != "Grace" || in.Phone != "08031234567" {
					t.Errorf("input %+v", in)
				}
				if tt.err != nil {
					return nil, tt.err
				}
				return &contracts.User{ID: id, Email: in.Email}, nil
			}
			code := run(t.Context(), tt.args, strings.NewReader(tt.stdin), &stdout, &stderr, create)
			if code != tt.code || !strings.Contains(stdout.String(), tt.stdout) || !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("code %d\nstdout %q\nstderr %q", code, stdout.String(), stderr.String())
			}
			if called != (tt.password != "") {
				t.Errorf("creator called: %v", called)
			}
			if strings.Contains(stdout.String()+stderr.String(), "staple-orbit-lantern") {
				t.Error("the password was printed")
			}
		})
	}
}
