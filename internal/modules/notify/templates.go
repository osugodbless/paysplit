package notify

import (
	"fmt"
	"strconv"
	"strings"
	"text/template"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/money"
)

type message struct{ title, body string }

// Templates read only from Data; amounts arrive as kobo and print as naira.
// Keep identity and account numbers out of them.
var templateText = map[contracts.NotificationType]message{
	contracts.NotifyWelcome: {
		"Welcome to PaySplit",
		"Your PaySplit account is ready. Verify your identity to get your salary account.",
	},
	contracts.NotifyVerificationResult: {
		"Identity verification {{.result}}",
		"{{.message}}",
	},
	contracts.NotifySalaryReceived: {
		"Salary received",
		"We received {{naira .amount_kobo}} in your salary account.",
	},
	contracts.NotifyDisbursementReceipt: {
		"Transfer sent",
		"{{naira .amount_kobo}} was sent to {{.recipient}}.",
	},
	contracts.NotifyTransferFailed: {
		"Transfer failed",
		"{{naira .amount_kobo}} to {{.recipient}} didn't go through: {{.reason}}. The money is back in your salary account.",
	},
	contracts.NotifyTransferRetrying: {
		"Sending a transfer again",
		"A transfer of {{naira .amount_kobo}} didn't reach the bank, so we're sending it again (attempt {{.attempt}} of {{.max_attempts}}). It can only be paid once.",
	},
	contracts.NotifySplitExecuted: {
		"Your salary was split",
		"{{naira .allocated_kobo}} of {{naira .base_kobo}} went to your wallets and beneficiaries, and {{naira .remainder_kobo}} stays in your salary account.{{if ne .pending \"0\"}} Your beneficiary transfers are on their way.{{end}}",
	},
	contracts.NotifySplitInsufficientFunds: {
		"Some split rules were skipped",
		"There wasn't enough left of {{naira .base_kobo}} for {{.rules}}, so nothing was paid to them. That money stays in your salary account.",
	},
	contracts.NotifySplitReminder: {
		"Your salary split is coming up",
		"Your salary is expected on {{.date}}. When it arrives, PaySplit will split it by your active rules, so check them today if anything has changed.",
	},
	contracts.NotifyMonthlySummary: {
		"Your {{.month}} summary",
		"In {{.month}} you received {{naira .received_kobo}} and split {{naira .allocated_kobo}}.",
	},
	contracts.NotifySecurityAlert: {
		"Security alert",
		"{{.message}}",
	},
	contracts.NotifyPasswordReset: {
		"Your PaySplit password reset code",
		"Your code is {{.code}}. It expires in {{.minutes}} minutes. If you didn't ask to reset your password, ignore this email: your password is unchanged.",
	},
	contracts.NotifyEmailVerification: {
		"Your PaySplit verification code",
		"Your code is {{.code}}. It expires in {{.minutes}} minutes. If you didn't create a PaySplit account, ignore this email.",
	},
}

type compiled struct{ title, body *template.Template }

var templates = compileTemplates()

func compileTemplates() map[contracts.NotificationType]compiled {
	funcs := template.FuncMap{"naira": naira}
	out := make(map[contracts.NotificationType]compiled, len(templateText))
	for t, m := range templateText {
		out[t] = compiled{
			title: template.Must(template.New(string(t)).Funcs(funcs).Option("missingkey=error").Parse(m.title)),
			body:  template.Must(template.New(string(t)).Funcs(funcs).Option("missingkey=error").Parse(m.body)),
		}
	}
	return out
}

// render fails with ErrInvalidInput for an unknown type, a missing key or a
// bad amount.
func render(t contracts.NotificationType, data map[string]string) (message, error) {
	c, ok := templates[t]
	if !ok {
		return message{}, fmt.Errorf("%w: unknown notification type %q", contracts.ErrInvalidInput, t)
	}
	if data == nil {
		data = map[string]string{}
	}
	var title, body strings.Builder
	if err := c.title.Execute(&title, data); err != nil {
		return message{}, fmt.Errorf("%w: %w", contracts.ErrInvalidInput, err)
	}
	if err := c.body.Execute(&body, data); err != nil {
		return message{}, fmt.Errorf("%w: %w", contracts.ErrInvalidInput, err)
	}
	return message{title.String(), body.String()}, nil
}

func naira(kobo string) (string, error) {
	n, err := strconv.ParseInt(kobo, 10, 64)
	if err != nil || n < 0 {
		return "", fmt.Errorf("amount %q is not a kobo amount", kobo)
	}
	return money.Kobo(n).String(), nil
}
