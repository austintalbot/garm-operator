// SPDX-License-Identifier: MIT

package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	garmoperatorv1beta1 "github.com/mercedes-benz/garm-operator/api/v1beta1"
)

// Baseline holds the unscheduled scaling configuration from a resource's spec.
type Baseline struct {
	MinIdleRunners uint
	MaxRunners     uint
	Enabled        bool
}

// Effective holds the resolved scaling configuration for a point in time.
type Effective struct {
	MinIdleRunners uint
	MaxRunners     uint
	Enabled        bool
}

// Evaluate computes the effective scaling configuration at `now` without
// mutating the baseline. Matching uses local wall time, including both
// occurrences of repeated DST minutes.
//
// When multiple ranges match `now`, each field resolves independently:
//   - minIdleRunners: highest value among matching ranges that set it
//   - maxRunners: highest value among matching ranges that set it
//   - enabled: true wins over false among matching ranges that set it
//
// If independent overlapping ranges yield minIdleRunners > maxRunners,
// minIdleRunners is clamped to maxRunners so GARM never receives an invalid pair.
func Evaluate(base Baseline, sched *garmoperatorv1beta1.RunnerSchedule, now time.Time) (Effective, error) {
	if sched == nil {
		return Effective(base), nil
	}
	if err := sched.Validate(base.MinIdleRunners, base.MaxRunners); err != nil {
		return Effective{}, err
	}

	location, err := loadLocation(sched.TimeZone)
	if err != nil {
		return Effective{}, err
	}

	local := now.In(location)
	clock := local.Format("15:04")
	today := local.Weekday()
	previous := (today + 6) % 7

	var (
		highestMin     uint
		minMatched     bool
		highestMax     uint
		maxMatched     bool
		effectiveEn    bool
		enabledMatched bool
	)

	for _, r := range sched.Ranges {
		day := today
		if r.Start < r.End {
			if clock < r.Start || clock >= r.End {
				continue
			}
		} else {
			switch {
			case clock >= r.Start:
			case clock < r.End:
				day = previous
			default:
				continue
			}
		}

		if !containsWeekday(r.Days, day.String()) {
			continue
		}

		if r.MinIdleRunners != nil {
			if !minMatched || *r.MinIdleRunners > highestMin {
				highestMin = *r.MinIdleRunners
			}
			minMatched = true
		}
		if r.MaxRunners != nil {
			if !maxMatched || *r.MaxRunners > highestMax {
				highestMax = *r.MaxRunners
			}
			maxMatched = true
		}
		if r.Enabled != nil {
			if !enabledMatched || *r.Enabled {
				effectiveEn = *r.Enabled
			}
			enabledMatched = true
		}
	}

	eff := Effective(base)
	if minMatched {
		eff.MinIdleRunners = highestMin
	}
	if maxMatched {
		eff.MaxRunners = highestMax
	}
	if enabledMatched {
		eff.Enabled = effectiveEn
	}
	if eff.MinIdleRunners > eff.MaxRunners {
		eff.MinIdleRunners = eff.MaxRunners
	}
	return eff, nil
}

// NextTransitionTime computes the earliest upcoming transition instant (start
// or end of any range) strictly after `now`. If sched is nil or has no ranges,
// it returns a zero time.
func NextTransitionTime(sched *garmoperatorv1beta1.RunnerSchedule, now time.Time) (time.Time, error) {
	if sched == nil || len(sched.Ranges) == 0 {
		return time.Time{}, nil
	}
	location, err := loadLocation(sched.TimeZone)
	if err != nil {
		return time.Time{}, err
	}

	localNow := now.In(location)
	var earliest time.Time

	// Start at dayOffset = -1 so overnight ranges that began on the previous
	// calendar day and end today are always considered.
	for dayOffset := -1; dayOffset <= 8; dayOffset++ {
		baseDate := time.Date(localNow.Year(), localNow.Month(), localNow.Day()+dayOffset, 12, 0, 0, 0, location)
		weekday := baseDate.Weekday().String()

		for _, r := range sched.Ranges {
			if !containsWeekday(r.Days, weekday) {
				continue
			}

			sH, sM := parseHourMin(r.Start)
			for _, candidate := range wallClockTransitions(baseDate.Year(), baseDate.Month(), baseDate.Day(), sH, sM, location) {
				if candidate.After(localNow) && (earliest.IsZero() || candidate.Before(earliest)) {
					earliest = candidate
				}
			}

			eH, eM := parseHourMin(r.End)
			endDate := baseDate
			if r.Start >= r.End {
				endDate = time.Date(baseDate.Year(), baseDate.Month(), baseDate.Day()+1, 12, 0, 0, 0, location)
			}
			for _, candidate := range wallClockTransitions(endDate.Year(), endDate.Month(), endDate.Day(), eH, eM, location) {
				if candidate.After(localNow) && (earliest.IsZero() || candidate.Before(earliest)) {
					earliest = candidate
				}
			}
		}
	}

	return earliest, nil
}

// Status builds the RunnerScheduleStatus for a scheduled resource.
// Returns nil when sched is nil.
func Status(sched *garmoperatorv1beta1.RunnerSchedule, eff Effective, nextTransition time.Time) *garmoperatorv1beta1.RunnerScheduleStatus {
	if sched == nil {
		return nil
	}
	st := &garmoperatorv1beta1.RunnerScheduleStatus{
		EffectiveMinIdleRunners: eff.MinIdleRunners,
		EffectiveMaxRunners:     eff.MaxRunners,
		EffectiveEnabled:        eff.Enabled,
	}
	if !nextTransition.IsZero() {
		t := metav1.NewTime(nextTransition.UTC())
		st.NextTransitionTime = &t
	}
	return st
}

// RequeueDelay returns the duration until nextTransition, clamped to at least
// 1 second, or 0 if nextTransition is zero.
func RequeueDelay(nextTransition, now time.Time) time.Duration {
	if nextTransition.IsZero() {
		return 0
	}
	delay := nextTransition.Sub(now)
	if delay < time.Second {
		return time.Second
	}
	return delay
}

func loadLocation(zone string) (*time.Location, error) {
	if zone == "" {
		zone = garmoperatorv1beta1.DefaultRunnerScheduleTimeZone
	}
	if zone == "Local" {
		return nil, fmt.Errorf("timeZone must not be Local")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, fmt.Errorf("invalid timeZone %q: %w", zone, err)
	}
	return loc, nil
}

func containsWeekday(days []string, target string) bool {
	for _, d := range days {
		if d == target {
			return true
		}
	}
	return false
}

func parseHourMin(s string) (int, int) {
	parts := strings.Split(s, ":")
	h, _ := strconv.Atoi(parts[0])
	m, _ := strconv.Atoi(parts[1])
	return h, m
}

// wallClockTransitions returns the exact instant(s) on (year, month, day) in loc
// where the wall clock reaches hour:minute, accounting for DST spring-forward
// gaps and fall-back repeated hours.
func wallClockTransitions(year int, month time.Month, day, hour, minute int, loc *time.Location) []time.Time {
	target := fmt.Sprintf("%02d:%02d", hour, minute)
	t := time.Date(year, month, day, hour, minute, 0, 0, loc)

	if t.Hour() != hour || t.Minute() != minute {
		if t.Format("15:04") < target {
			for i := 0; i < 120; i++ {
				t = t.Add(time.Minute)
				if t.Day() != day || t.Format("15:04") >= target {
					break
				}
			}
		} else {
			for i := 0; i < 120; i++ {
				prev := t.Add(-time.Minute)
				if prev.Day() != day || prev.Format("15:04") < target {
					break
				}
				t = prev
			}
		}
		return []time.Time{t}
	}

	candidates := []time.Time{t}
	_, off := t.Zone()
	for _, probe := range []time.Duration{-2 * time.Hour, 2 * time.Hour} {
		_, otherOff := t.Add(probe).Zone()
		if otherOff != off {
			shifted := t.Add(time.Duration(off-otherOff) * time.Second)
			if shifted.Year() == year && shifted.Month() == month && shifted.Day() == day && shifted.Format("15:04") == target && !shifted.Equal(t) {
				candidates = append(candidates, shifted)
				break
			}
		}
	}
	return candidates
}
