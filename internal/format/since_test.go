package format

import (
	"testing"
	"time"
)

func TestParseSince(t *testing.T) {
	// Monday 14 December 2026, 15:20 local.
	now := time.Date(2026, 12, 14, 15, 20, 0, 0, time.Local)
	day := 24 * time.Hour
	spans := map[string]time.Duration{
		"3h": 3 * time.Hour, "24h": day, "90m": 90 * time.Minute, "1h30m": 90 * time.Minute,
		"1d12h": 36 * time.Hour, "1.5d": 36 * time.Hour, "2wks": 14 * day, "5d": 5 * day,
		"5 days": 5 * day, "5 Days": 5 * day, "1 week": 7 * day, "week": 7 * day, "a week": 7 * day,
		"last week": 7 * day, "past week": 7 * day, "the past 2 weeks": 14 * day, "last 3 days": 3 * day,
		"3 hours ago": 3 * time.Hour, "30 minutes": 30 * time.Minute, "an hour": time.Hour, "hour": time.Hour,
		"few weeks": 21 * day, "a few weeks": 21 * day, "a few days": 3 * day, "couple of days": 2 * day,
		"a couple of hours": 2 * time.Hour, "several days": 4 * day, "two days": 2 * day, "ten minutes": 10 * time.Minute,
		"an hour and a half": 90 * time.Minute, "half a day": 12 * time.Hour, "a half day": 12 * time.Hour,
		"half an hour": 30 * time.Minute, "2 days 3 hours": 51 * time.Hour, "2 days, 3 hours": 51 * time.Hour,
		"1 day and 6 hours": 30 * time.Hour, "1 month": 30 * day, "a fortnight or so": 0,
	}
	for in, want := range spans {
		got, err := ParseSince(in, now)
		if want == 0 {
			if err == nil {
				t.Errorf("%q: read as %+v, want an error", in, got)
			}
			continue
		}
		if err != nil || got.Span != want {
			t.Errorf("%q: %+v %v, want %v", in, got, err, want)
		}
	}
	at := func(m time.Month, d, h, mi int) time.Time { return time.Date(2026, m, d, h, mi, 0, 0, time.Local) }
	moments := map[string]time.Time{
		"today": at(12, 14, 0, 0), "yesterday": at(12, 13, 0, 0), "since yesterday": at(12, 13, 0, 0),
		"monday": at(12, 14, 0, 0), "sunday": at(12, 13, 0, 0), "fri": at(12, 11, 0, 0), "this week": at(12, 14, 0, 0),
		"9am": at(12, 14, 9, 0), "09:30": at(12, 14, 9, 30), "9:30 pm": at(12, 13, 21, 30), "noon": at(12, 14, 12, 0),
		"16:00": at(12, 13, 16, 0), "12am": at(12, 14, 0, 0),
		"monday 9am": at(12, 14, 9, 0), "yesterday 14:30": at(12, 13, 14, 30), "sunday at 9pm": at(12, 13, 21, 0),
		"monday 6pm": at(12, 7, 18, 0),
		"2026-12-10": at(12, 10, 0, 0), "2026-12-10 14:00": at(12, 10, 14, 0),
		"dec 10": at(12, 10, 0, 0), "10 Dec": at(12, 10, 0, 0), "December 10": at(12, 10, 0, 0), "dec 20": time.Date(2025, 12, 20, 0, 0, 0, 0, time.Local),
	}
	for in, want := range moments {
		got, err := ParseSince(in, now)
		if err != nil || got.Span != 0 || !got.At.Equal(want) {
			t.Errorf("%q: %+v %v, want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "5", "soon", "3 bananas", "25:00", "2027-01-01", "13pm", "today 23:00", "inf h", "1e30 days", "nan days"} {
		if got, err := ParseSince(bad, now); err == nil {
			t.Errorf("%q: read as %+v, want an error", bad, got)
		}
	}
	if s := (Since{Span: 3 * time.Hour}).String(); s != "last 3h" {
		t.Errorf("String %q", s)
	}
	if s := Span(5 * day); s != "5 days" {
		t.Errorf("Span %q", s)
	}
}
