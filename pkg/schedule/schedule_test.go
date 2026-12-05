// SPDX-License-Identifier: MIT

package schedule

import (
	"testing"
	"time"

	"k8s.io/utils/ptr"

	garmoperatorv1beta1 "github.com/mercedes-benz/garm-operator/api/v1beta1"
)

func TestEvaluate_NilScheduleReturnsBaseline(t *testing.T) {
	base := Baseline{MinIdleRunners: 2, MaxRunners: 10, Enabled: true}
	got, err := Evaluate(base, nil, time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != Effective(base) {
		t.Fatalf("got %+v, want %+v", got, base)
	}
}

func TestEvaluate_BoundariesAndOverrides(t *testing.T) {
	base := Baseline{MinIdleRunners: 1, MaxRunners: 10, Enabled: true}
	sched := &garmoperatorv1beta1.RunnerSchedule{
		TimeZone: "UTC",
		Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
			{
				Days:           []string{"Monday"},
				Start:          "08:00",
				End:            "18:00",
				MinIdleRunners: ptr.To(uint(5)),
				MaxRunners:     ptr.To(uint(20)),
			},
			{
				Days:    []string{"Saturday", "Sunday"},
				Start:   "00:00",
				End:     "23:59",
				Enabled: ptr.To(false),
			},
		},
	}

	tests := []struct {
		name string
		now  time.Time
		want Effective
	}{
		{
			name: "one minute before Monday range",
			now:  time.Date(2026, time.January, 5, 7, 59, 0, 0, time.UTC),
			want: Effective{MinIdleRunners: 1, MaxRunners: 10, Enabled: true},
		},
		{
			name: "at Monday start (inclusive)",
			now:  time.Date(2026, time.January, 5, 8, 0, 0, 0, time.UTC),
			want: Effective{MinIdleRunners: 5, MaxRunners: 20, Enabled: true},
		},
		{
			name: "at Monday end (exclusive)",
			now:  time.Date(2026, time.January, 5, 18, 0, 0, 0, time.UTC),
			want: Effective{MinIdleRunners: 1, MaxRunners: 10, Enabled: true},
		},
		{
			name: "weekend enabled override preserves baseline counts",
			now:  time.Date(2026, time.January, 10, 12, 0, 0, 0, time.UTC), // Saturday
			want: Effective{MinIdleRunners: 1, MaxRunners: 10, Enabled: false},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Evaluate(base, sched, tc.now)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestEvaluate_OverlappingPrecedenceAndClamp(t *testing.T) {
	base := Baseline{MinIdleRunners: 1, MaxRunners: 10, Enabled: false}
	sched := &garmoperatorv1beta1.RunnerSchedule{
		TimeZone: "UTC",
		Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
			{
				Days:           []string{"Monday"},
				Start:          "08:00",
				End:            "18:00",
				MinIdleRunners: ptr.To(uint(4)),
				Enabled:        ptr.To(false),
			},
			{
				Days:           []string{"Monday"},
				Start:          "10:00",
				End:            "14:00",
				MinIdleRunners: ptr.To(uint(8)),
				MaxRunners:     ptr.To(uint(15)),
				Enabled:        ptr.To(true),
			},
		},
	}

	// Overlap at 12:00: highest minIdle (8), highest maxRunners (15), enabled true wins over false.
	got, err := Evaluate(base, sched, time.Date(2026, time.January, 5, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Effective{MinIdleRunners: 8, MaxRunners: 15, Enabled: true}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// Cross-field safety clamp: Range A sets minIdle=8 (valid vs base max=10), Range B sets maxRunners=5 (valid vs base min=1).
	clampSched := &garmoperatorv1beta1.RunnerSchedule{
		TimeZone: "UTC",
		Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
			{Days: []string{"Monday"}, Start: "08:00", End: "18:00", MinIdleRunners: ptr.To(uint(8))},
			{Days: []string{"Monday"}, Start: "10:00", End: "14:00", MaxRunners: ptr.To(uint(5))},
		},
	}
	got, err = Evaluate(base, clampSched, time.Date(2026, time.January, 5, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.MinIdleRunners != 5 || got.MaxRunners != 5 {
		t.Fatalf("expected clamped minIdle=5, max=5, got %+v", got)
	}
}

func TestEvaluate_And_NextTransition_OvernightRange(t *testing.T) {
	base := Baseline{MinIdleRunners: 0, MaxRunners: 10, Enabled: true}
	sched := &garmoperatorv1beta1.RunnerSchedule{
		TimeZone: "UTC",
		Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
			{
				Days:           []string{"Monday"},
				Start:          "22:00",
				End:            "06:00",
				MinIdleRunners: ptr.To(uint(4)),
			},
		},
	}

	// Tuesday 02:00 is inside Monday's overnight range (22:00-06:00).
	tue0200 := time.Date(2026, time.January, 6, 2, 0, 0, 0, time.UTC)
	got, err := Evaluate(base, sched, tue0200)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.MinIdleRunners != 4 {
		t.Fatalf("expected minIdleRunners=4 during overnight range, got %d", got.MinIdleRunners)
	}

	// Next transition from Tuesday 02:00 MUST be Tuesday 06:00 (not next Monday 22:00).
	next, err := NextTransitionTime(sched, tue0200)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantNext := time.Date(2026, time.January, 6, 6, 0, 0, 0, time.UTC)
	if !next.Equal(wantNext) {
		t.Fatalf("NextTransitionTime() = %v, want %v", next, wantNext)
	}
}

func TestDSTTransitions(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("failed loading America/New_York: %v", err)
	}

	t.Run("spring-forward non-existent start time transitions at jump instant", func(t *testing.T) {
		// 2026-03-08 in America/New_York: 01:59 EST -> 03:00 EDT.
		sched := &garmoperatorv1beta1.RunnerSchedule{
			TimeZone: "America/New_York",
			Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
				{Days: []string{"Sunday"}, Start: "02:30", End: "04:00", MinIdleRunners: ptr.To(uint(5))},
			},
		}
		beforeJump := time.Date(2026, time.March, 8, 1, 30, 0, 0, ny)
		next, err := NextTransitionTime(sched, beforeJump)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantJump := time.Date(2026, time.March, 8, 3, 0, 0, 0, ny)
		if !next.Equal(wantJump) {
			t.Fatalf("NextTransitionTime() = %v, want %v", next, wantJump)
		}

		// At 03:00 EDT, Evaluate must already consider 02:30-04:00 active.
		got, err := Evaluate(Baseline{MinIdleRunners: 0, MaxRunners: 10, Enabled: true}, sched, wantJump)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.MinIdleRunners != 5 {
			t.Fatalf("expected active override at 03:00 EDT, got %+v", got)
		}
	})

	t.Run("fall-back repeated hour handles both occurrences", func(t *testing.T) {
		// 2026-11-01 in America/New_York: 01:00-01:59 occurs twice (EDT then EST).
		sched := &garmoperatorv1beta1.RunnerSchedule{
			TimeZone: "America/New_York",
			Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
				{Days: []string{"Sunday"}, Start: "01:00", End: "01:30", MinIdleRunners: ptr.To(uint(5))},
			},
		}

		// 01:15 EDT (first occurrence) -> next transition is 01:30 EDT.
		first0115 := time.Date(2026, time.November, 1, 5, 15, 0, 0, time.UTC).In(ny)
		next1, err := NextTransitionTime(sched, first0115)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantFirst0130 := time.Date(2026, time.November, 1, 5, 30, 0, 0, time.UTC).In(ny)
		if !next1.Equal(wantFirst0130) {
			t.Fatalf("first occurrence NextTransitionTime() = %v, want %v", next1, wantFirst0130)
		}

		// 01:15 EST (second occurrence) -> next transition is 01:30 EST.
		second0115 := time.Date(2026, time.November, 1, 6, 15, 0, 0, time.UTC).In(ny)
		next2, err := NextTransitionTime(sched, second0115)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantSecond0130 := time.Date(2026, time.November, 1, 6, 30, 0, 0, time.UTC).In(ny)
		if !next2.Equal(wantSecond0130) {
			t.Fatalf("second occurrence NextTransitionTime() = %v, want %v", next2, wantSecond0130)
		}
	})
}

func TestStatusAndRequeueDelay(t *testing.T) {
	now := time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)
	if st := Status(nil, Effective{}, time.Time{}); st != nil {
		t.Fatalf("expected nil status for nil schedule, got %+v", st)
	}
	if d := RequeueDelay(time.Time{}, now); d != 0 {
		t.Fatalf("expected 0 delay for zero transition, got %v", d)
	}
	if d := RequeueDelay(now.Add(200*time.Millisecond), now); d != time.Second {
		t.Fatalf("expected 1s minimum clamp, got %v", d)
	}
	next := now.Add(2 * time.Hour)
	if d := RequeueDelay(next, now); d != 2*time.Hour {
		t.Fatalf("expected 2h delay, got %v", d)
	}
	sched := &garmoperatorv1beta1.RunnerSchedule{
		Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
			{Days: []string{"Monday"}, Start: "08:00", End: "12:00", MinIdleRunners: ptr.To(uint(3))},
		},
	}
	st := Status(sched, Effective{MinIdleRunners: 3, MaxRunners: 10, Enabled: true}, next)
	if st == nil || st.EffectiveMinIdleRunners != 3 || st.EffectiveMaxRunners != 10 || !st.EffectiveEnabled || st.NextTransitionTime == nil || !st.NextTransitionTime.Time.Equal(next) {
		t.Fatalf("unexpected status: %+v", st)
	}
}
