package tyrecode

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// AgeMode is the age_years policy (ARCHITECTURE §10 Q4 is still open with
// RODI). Both modes give the brief's example "setmana 34 de 2023: 3 anys" at
// --ref-date 2026-11-28; they differ for tyres made later in the year than
// the reference date (DOT 5023 at 2026-11-28: completed 2, calendar 3).
type AgeMode int

const (
	// AgeCompleted: completed years from the Monday of the DOT ISO week to the
	// reference date (dot.go Age). Default; matches ARCHITECTURE §11.
	AgeCompleted AgeMode = iota
	// AgeCalendar: reference year minus the DOT year ("2023 -> 3 anys" in 2026).
	AgeCalendar
)

func (m AgeMode) String() string {
	if m == AgeCalendar {
		return "calendar"
	}
	return "completed"
}

// ParseAgeMode accepts "completed" (or "") and "calendar" (alias "yeardiff").
func ParseAgeMode(s string) (AgeMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "completed":
		return AgeCompleted, nil
	case "calendar", "yeardiff", "year-diff":
		return AgeCalendar, nil
	}
	return AgeCompleted, fmt.Errorf("unknown age mode %q (want completed|calendar)", s)
}

// AgeModeFromEnv reads RODI_AGE_MODE; unknown values fall back to completed.
func AgeModeFromEnv() AgeMode {
	m, _ := ParseAgeMode(os.Getenv("RODI_AGE_MODE"))
	return m
}

// ageOf returns age_years / age_months. age_months is always completed
// months; only age_years depends on the mode.
func ageOf(mode AgeMode, monday time.Time, dotYear int, ref time.Time) (years, months int) {
	years, months = Age(monday, ref)
	if mode == AgeCalendar {
		years = ref.Year() - dotYear
	}
	return years, months
}
