package mailer

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestLogMailer(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	m := NewLog(slog.New(slog.NewTextHandler(&buf, nil)))
	err := m.Send(t.Context(), contracts.Email{
		To: "ada@example.com", Subject: "Salary received", Text: "secret body", IdempotencyKey: "k-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"to=a***@example.com", `subject="Salary received"`, "idempotency_key=k-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q: %s", want, out)
		}
	}
	for _, leak := range []string{"ada@", "secret body"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaks %q: %s", leak, out)
		}
	}
}

func TestMaskAddress(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"ada@example.com": "a***@example.com",
		"x@y":             "x***@y",
		"no-at-sign":      "***",
		"@example.com":    "***",
		"":                "***",
	} {
		if got := maskAddress(in); got != want {
			t.Errorf("maskAddress(%q) = %q, want %q", in, got, want)
		}
	}
}
