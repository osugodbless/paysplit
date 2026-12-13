package reporting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	jobSummary  = "monthly_summary"
	jobReminder = "split_reminder"
	// noticeBatch bounds the users one transaction handles.
	noticeBatch  = 100
	noticesEvery = 15 * time.Minute
	// maxRounds bounds one background tick, so a failing pass can't spin.
	maxRounds = 1000
)

// SendNotices handles the next batch of users for last month's summary and
// for the reminders about tomorrow's salary date, in Lagos time. Each batch
// commits with its progress, so a pass resumes where it stopped and a user
// gets each notice once.
func (s *Service) SendNotices(ctx context.Context, batch int) (contracts.NoticeRunResponse, error) {
	if s.notifier == nil || s.calendar == nil || s.sources.Rules == nil {
		return contracts.NoticeRunResponse{}, errNoSources
	}
	today := s.now().In(lagos)
	thisMonth, _ := monthBounds(today)
	lastMonth := thisMonth.AddDate(0, -1, 0)
	y, m, d := today.Date()
	tomorrow := time.Date(y, m, d+1, 0, 0, 0, 0, lagos)

	var out contracts.NoticeRunResponse
	var err error
	if out.MonthlySummaries, err = s.pass(ctx, jobSummary, lastMonth.Format("2006-01"), batch,
		func(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
			return s.store.activeUsers(ctx, lastMonth, thisMonth, after, limit)
		},
		func(ctx context.Context, userID uuid.UUID) (bool, error) {
			return s.summarise(ctx, userID, lastMonth, thisMonth)
		}); err != nil {
		return out, err
	}
	out.SplitReminders, err = s.pass(ctx, jobReminder, tomorrow.Format(time.DateOnly), batch,
		func(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
			return s.calendar.PaidOn(ctx, tomorrow, after, limit)
		},
		func(ctx context.Context, userID uuid.UUID) (bool, error) {
			return s.remind(ctx, userID, tomorrow)
		})
	return out, err
}

type (
	userPage func(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error)
	notice   func(ctx context.Context, userID uuid.UUID) (bool, error)
)

// pass handles one batch of a job's period. The run row is locked, so two
// callers take turns and the second starts after the first one's batch.
func (s *Service) pass(ctx context.Context, job, period string, batch int, users userPage, send notice) (contracts.NoticePass, error) {
	out := contracts.NoticePass{Period: period}
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		run, err := s.store.lockRun(ctx, job, period, s.now())
		if err != nil {
			return err
		}
		if run.done {
			out.Done = true
			return nil
		}
		ids, err := users(ctx, run.cursor, batch)
		if err != nil {
			return err
		}
		for _, id := range ids {
			sent, err := send(ctx, id)
			if err != nil {
				return fmt.Errorf("user %s: %w", id, err)
			}
			if sent {
				out.Sent++
			}
		}
		out.Done = len(ids) < batch
		cursor := run.cursor
		if len(ids) > 0 {
			cursor = ids[len(ids)-1]
		}
		return s.store.advanceRun(ctx, job, period, cursor, out.Sent, out.Done, s.now())
	})
	if err != nil {
		return contracts.NoticePass{Period: period}, fmt.Errorf("%s %s: %w", job, period, err)
	}
	return out, nil
}

// summarise tells the user what arrived and what was split in the month.
func (s *Service) summarise(ctx context.Context, userID uuid.UUID, from, to time.Time) (bool, error) {
	t, err := s.store.totals(ctx, userID, from, to)
	if err != nil {
		return false, err
	}
	err = s.notifier.Notify(ctx, contracts.Notification{UserID: userID, Type: contracts.NotifyMonthlySummary,
		EventKey: from.Format("2006-01"), Data: map[string]string{
			"month":          from.Format("January 2006"),
			"received_kobo":  strconv.FormatInt(t.received, 10),
			"allocated_kobo": strconv.FormatInt(t.toWallets+t.toBeneficiaries, 10),
		}})
	return err == nil, err
}

// remind tells a user with active rules that their salary is due tomorrow.
func (s *Service) remind(ctx context.Context, userID uuid.UUID, day time.Time) (bool, error) {
	rules, err := s.sources.Rules.ActiveRules(ctx, userID)
	if err != nil || len(rules) == 0 {
		return false, err
	}
	err = s.notifier.Notify(ctx, contracts.Notification{UserID: userID, Type: contracts.NotifySplitReminder,
		EventKey: day.Format(time.DateOnly), Data: map[string]string{"date": day.Format("Monday 2 January")}})
	return err == nil, err
}

// NoticeSender sends the scheduled notices in the background.
type NoticeSender struct {
	s   *Service
	log *slog.Logger
}

// Run sends every due notice now and then every 15 minutes, until ctx ends.
func (n *NoticeSender) Run(ctx context.Context) error {
	ticker := time.NewTicker(noticesEvery)
	defer ticker.Stop()
	for {
		n.round(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// round sends batches until both passes are done or one fails.
func (n *NoticeSender) round(ctx context.Context) {
	for range maxRounds {
		out, err := n.s.SendNotices(ctx, noticeBatch)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
				n.log.Error("scheduled notices", "error", err)
			}
			return
		}
		if sent := out.MonthlySummaries.Sent + out.SplitReminders.Sent; sent > 0 {
			n.log.Info("scheduled notices sent", "summaries", out.MonthlySummaries.Sent, "summary_month", out.MonthlySummaries.Period,
				"reminders", out.SplitReminders.Sent, "reminder_date", out.SplitReminders.Period)
		}
		if out.MonthlySummaries.Done && out.SplitReminders.Done {
			return
		}
	}
}
