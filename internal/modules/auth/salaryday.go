package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

// lagos is West Africa Time, UTC+1 all year. A fixed zone needs no tzdata.
var lagos = time.FixedZone("WAT", 60*60)

// nextSalaryDate returns the next date on or after now's date in Lagos when
// salary is expected on day of the month. A day the month doesn't have
// falls on its last day. It is an estimate and triggers nothing.
func nextSalaryDate(day int, now time.Time) time.Time {
	today := now.In(lagos)
	y, m, d := today.Date()
	if this := clampDay(y, m, day); this >= d {
		return time.Date(y, m, this, 0, 0, 0, 0, lagos)
	}
	next := time.Date(y, m+1, 1, 0, 0, 0, 0, lagos)
	return time.Date(next.Year(), next.Month(), clampDay(next.Year(), next.Month(), day), 0, 0, 0, 0, lagos)
}

// clampDay limits day to the last day of the month.
func clampDay(year int, month time.Month, day int) int {
	return min(day, time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day())
}

type calendar struct{ db database.Querier }

var _ contracts.SalaryCalendar = calendar{}

func (c calendar) PaidOn(ctx context.Context, day time.Time, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	y, m, d := day.In(lagos).Date()
	// On a month's last day, every later salary day falls today as well.
	lastDay := d == clampDay(y, m, 31)
	rows, err := database.FromContext(ctx, c.db).Query(ctx, `
		SELECT id FROM auth.users
		 WHERE role = 'user' AND closed_at IS NULL AND (salary_day = $1 OR ($2 AND salary_day > $1)) AND id > $3
		 ORDER BY id LIMIT $4`, d, lastDay, after, limit)
	if err != nil {
		return nil, fmt.Errorf("users paid on %s: %w", day.Format(time.DateOnly), err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("users paid on %s: %w", day.Format(time.DateOnly), err)
	}
	return ids, nil
}
