package auth

import "time"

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
