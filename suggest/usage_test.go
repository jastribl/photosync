package suggest

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func usagePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "places-usage.json")
}

func dec9() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local) }

func TestUsageRecordPersistsAcrossLoads(t *testing.T) {
	path := usagePath(t)
	now := dec9()
	// Each RecordUsage is a fresh load, as if from a separate run.
	if _, err := RecordUsage(path, now); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}
	if _, err := RecordUsage(path, now); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}
	u := LoadUsage(path)
	if u.MonthCount(now) != 2 {
		t.Errorf("month count = %d, want 2", u.MonthCount(now))
	}
	if u.DayCount(now) != 2 {
		t.Errorf("day count = %d, want 2", u.DayCount(now))
	}
	if u.SinceDate() != "2026-12-09" {
		t.Errorf("since = %q, want 2026-12-09", u.SinceDate())
	}
	if u.SinceDisplay() != "Dec 9, 2026" {
		t.Errorf("since display = %q, want Dec 9, 2026", u.SinceDisplay())
	}
}

func TestUsageMonthRollover(t *testing.T) {
	path := usagePath(t)
	dec31 := time.Date(2026, 12, 31, 23, 0, 0, 0, time.Local)
	jan1 := time.Date(2027, 1, 1, 0, 30, 0, 0, time.Local)
	if _, err := RecordUsage(path, dec31); err != nil {
		t.Fatalf("RecordUsage Dec: %v", err)
	}
	if _, err := RecordUsage(path, jan1); err != nil {
		t.Fatalf("RecordUsage Jan: %v", err)
	}
	u := LoadUsage(path)
	if u.MonthCount(dec31) != 1 {
		t.Errorf("Dec month count = %d, want 1", u.MonthCount(dec31))
	}
	if u.MonthCount(jan1) != 1 {
		t.Errorf("Jan month count = %d, want 1 (fresh key)", u.MonthCount(jan1))
	}
	if u.DayCount(dec31) != 1 || u.DayCount(jan1) != 1 {
		t.Errorf("day counts = %d/%d, want 1/1", u.DayCount(dec31), u.DayCount(jan1))
	}
	if u.SinceDate() != "2026-12-31" {
		t.Errorf("since = %q, want 2026-12-31 (earliest day)", u.SinceDate())
	}
}

func TestUsageMissingFileStartsAtZero(t *testing.T) {
	u := LoadUsage(usagePath(t))
	if u.MonthCount(dec9()) != 0 || u.DayCount(dec9()) != 0 {
		t.Errorf("missing file counts = %d/%d, want 0/0", u.MonthCount(dec9()), u.DayCount(dec9()))
	}
	if u.SinceDate() != "" || u.SinceDisplay() != "" {
		t.Errorf("missing file since = %q/%q, want empty", u.SinceDate(), u.SinceDisplay())
	}
}

func TestUsageCorruptFileStartsAtZero(t *testing.T) {
	path := usagePath(t)
	if err := os.WriteFile(path, []byte("this is not json{"), 0644); err != nil {
		t.Fatal(err)
	}
	u := LoadUsage(path)
	if u.MonthCount(dec9()) != 0 {
		t.Errorf("corrupt file month count = %d, want 0", u.MonthCount(dec9()))
	}
	// Recording over a corrupt file works and replaces it with valid JSON.
	if _, err := RecordUsage(path, dec9()); err != nil {
		t.Fatalf("RecordUsage over corrupt file: %v", err)
	}
	u = LoadUsage(path)
	if u.MonthCount(dec9()) != 1 {
		t.Errorf("month count after record = %d, want 1", u.MonthCount(dec9()))
	}
}

func TestSeedUsage(t *testing.T) {
	path := usagePath(t)
	now := dec9()

	u, err := SeedUsage(path, 150, now)
	if err != nil {
		t.Fatalf("SeedUsage: %v", err)
	}
	if u.MonthCount(now) != 150 {
		t.Errorf("month count after seed = %d, want 150", u.MonthCount(now))
	}
	// The seeded total is the whole month so far, not today.
	if u.DayCount(now) != 0 {
		t.Errorf("day count after seed = %d, want 0", u.DayCount(now))
	}
	if u.SinceDate() != "2026-12-09" {
		t.Errorf("since after seed = %q, want 2026-12-09", u.SinceDate())
	}

	// Seed then increment lands on N+1.
	if _, err := RecordUsage(path, now); err != nil {
		t.Fatalf("RecordUsage after seed: %v", err)
	}
	if u := LoadUsage(path); u.MonthCount(now) != 151 {
		t.Errorf("month count after seed+record = %d, want 151", u.MonthCount(now))
	}
	if u := LoadUsage(path); u.DayCount(now) != 1 {
		t.Errorf("day count after seed+record = %d, want 1", u.DayCount(now))
	}

	// Seeding twice overwrites rather than adds.
	if _, err := SeedUsage(path, 200, now); err != nil {
		t.Fatalf("SeedUsage again: %v", err)
	}
	if u := LoadUsage(path); u.MonthCount(now) != 200 {
		t.Errorf("month count after second seed = %d, want 200 (overwrite)", u.MonthCount(now))
	}
	// The seed date stays the first one.
	if u := LoadUsage(path); u.SinceDate() != "2026-12-09" {
		t.Errorf("since after second seed = %q, want 2026-12-09", u.SinceDate())
	}
}

func TestUsageMonthBoundaryKeepsDecemberIntact(t *testing.T) {
	// Justin's real case: December holds a seeded total (154 from the
	// Cloud Console); the first January call must land in a fresh
	// January key at 1, with December untouched — not overwritten,
	// not lost, and not carried over.
	path := usagePath(t)
	dec := time.Date(2026, 12, 15, 10, 0, 0, 0, time.Local)
	if _, err := SeedUsage(path, 154, dec); err != nil {
		t.Fatalf("SeedUsage Dec: %v", err)
	}
	jan := time.Date(2027, 1, 2, 9, 0, 0, 0, time.Local)
	if _, err := RecordUsage(path, jan); err != nil {
		t.Fatalf("RecordUsage Jan: %v", err)
	}
	u := LoadUsage(path)
	if u.MonthCount(jan) != 1 {
		t.Errorf("Jan month count = %d, want 1 (fresh month)", u.MonthCount(jan))
	}
	if u.MonthCount(dec) != 154 {
		t.Errorf("Dec month count = %d, want 154 (untouched)", u.MonthCount(dec))
	}
	if u.DayCount(jan) != 1 {
		t.Errorf("Jan day count = %d, want 1 (fresh day)", u.DayCount(jan))
	}
	if u.DayCount(dec) != 0 {
		t.Errorf("Dec day count = %d, want 0 (seed covers the month, not a day)", u.DayCount(dec))
	}
	// The UI reads the current month: in January it shows January.
	if u.MonthCount(time.Date(2027, 1, 20, 0, 0, 0, 0, time.Local)) != 1 {
		t.Errorf("Jan month count later in Jan = %d, want 1", u.MonthCount(time.Date(2027, 1, 20, 0, 0, 0, 0, time.Local)))
	}
}

func TestSeedUsageRejectsNegative(t *testing.T) {
	path := usagePath(t)
	if _, err := SeedUsage(path, 100, dec9()); err != nil {
		t.Fatalf("SeedUsage 100: %v", err)
	}
	if _, err := SeedUsage(path, -5, dec9()); err == nil {
		t.Fatal("SeedUsage -5: expected an error")
	}
	// Nothing was written by the rejected seed.
	if u := LoadUsage(path); u.MonthCount(dec9()) != 100 {
		t.Errorf("month count after rejected seed = %d, want 100 (unchanged)", u.MonthCount(dec9()))
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("usage file should exist from the first seed: %v", err)
	}
}
