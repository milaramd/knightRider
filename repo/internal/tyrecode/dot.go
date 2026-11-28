package tyrecode

import (
	"fmt"
	"time"
)

// ISOWeekMonday returns the Monday of ISO week `week` of ISO year `year`.
// Errors on week < 1 or > number of ISO weeks in that year (52 or 53).
func ISOWeekMonday(year, week int) (time.Time, error) {
	if week < 1 || week > ISOWeeksInYear(year) {
		return time.Time{}, fmt.Errorf("week %d invalid for %d", week, year)
	}
	jan4 := time.Date(year, time.January, 4, 0, 0, 0, 0, time.UTC)
	offset := (int(jan4.Weekday()) + 6) % 7 // Monday=0
	week1 := jan4.AddDate(0, 0, -offset)
	return week1.AddDate(0, 0, 7*(week-1)), nil
}

// ISOWeeksInYear: a year has 53 ISO weeks iff Dec 28 falls in week 53.
func ISOWeeksInYear(year int) int {
	_, w := time.Date(year, time.December, 28, 0, 0, 0, 0, time.UTC).ISOWeek()
	return w
}

// Age returns completed years and months between `from` and `ref`
// (negative => from is in the future).
func Age(from, ref time.Time) (years, months int) {
	months = (ref.Year()-from.Year())*12 + int(ref.Month()-from.Month())
	if ref.Day() < from.Day() {
		months--
	}
	return months / 12, months
}

// DOTDate decodes a modern 4-digit DOT date code "WWYY" (since 2000).
func DOTDate(code string) (week, year int, err error) {
	if len(code) != 4 {
		return 0, 0, fmt.Errorf("DOT date code must have 4 digits, got %q", code)
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return 0, 0, fmt.Errorf("non-digit in DOT date %q", code)
		}
	}
	week = int(code[0]-'0')*10 + int(code[1]-'0')
	year = 2000 + int(code[2]-'0')*10 + int(code[3]-'0')
	return week, year, nil
}
