package main

import (
	"testing"
	"time"

	"github.com/robfig/cron/v3"
)

func TestMonthlyDue(t *testing.T) {
	schedule, err := cron.ParseStandard("0 0 2 * *")
	if err != nil {
		t.Fatalf("parse schedule: %v", err)
	}
	coordinator := &tradeCoordinator{monthlySchedule: schedule}

	tests := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"monthly at 00:00", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), true},
		{"monthly within the minute", time.Date(2026, 1, 2, 0, 0, 59, 0, time.UTC), true},
		{"monthly in non-UTC timezone", time.Date(2026, 1, 2, 8, 0, 0, 0, time.FixedZone("CST", 8*3600)), true},
		{"same day 00:01", time.Date(2026, 1, 2, 0, 1, 0, 0, time.UTC), false},
		{"other day 00:00", time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := coordinator.monthlyDue(tt.now); got != tt.want {
				t.Fatalf("monthlyDue(%s) = %v, want %v", tt.now, got, tt.want)
			}
		})
	}
}
