package main

import "testing"

func TestReviewEscalation(t *testing.T) {
	for _, row := range []struct {
		counts reviewCounts
		want   int
	}{
		{reviewCounts{}, 0},
		{reviewCounts{Open: 1}, 1},
		{reviewCounts{Open: 1, Urgent: 1}, 2},
		{reviewCounts{Open: 1, DueSoon: 1}, 2},
		{reviewCounts{Open: 2, Urgent: 1, Overdue: 1}, 3},
	} {
		if row.counts.severity() != row.want {
			t.Errorf("wrong escalation level for %+v", row.counts)
		}
	}
}
