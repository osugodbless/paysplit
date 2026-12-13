package contracts

// NoticePass is one scheduled notice for one period: a month's summary or
// the reminders for one salary date.
type NoticePass struct {
	// Period is the month summarised (YYYY-MM) or the salary date reminded
	// (YYYY-MM-DD), in Lagos time.
	Period string `json:"period" example:"2026-11"`
	// Sent counts the notices sent by this call.
	Sent int `json:"sent" example:"42"`
	// Done is true once every user has been handled for the period.
	Done bool `json:"done" example:"true"`
}

// NoticeRunResponse reports one round of scheduled notices.
type NoticeRunResponse struct {
	MonthlySummaries NoticePass `json:"monthly_summaries"`
	SplitReminders   NoticePass `json:"split_reminders"`
}
