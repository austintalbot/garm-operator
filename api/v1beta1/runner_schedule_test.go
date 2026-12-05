// SPDX-License-Identifier: MIT

package v1beta1

import (
	"testing"

	"k8s.io/utils/ptr"
)

func TestRunnerScheduleValidate(t *testing.T) {
	tests := []struct {
		name           string
		schedule       RunnerSchedule
		baseMinIdle    uint
		baseMaxRunners uint
		wantErr        bool
	}{
		{
			name: "valid minIdleRunners override with default UTC timezone",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{
						Days:           []string{"Monday", "Tuesday"},
						Start:          "08:00",
						End:            "18:00",
						MinIdleRunners: ptr.To(uint(5)),
					},
				},
			},
			baseMinIdle:    1,
			baseMaxRunners: 10,
		},
		{
			name: "valid maxRunners-only override",
			schedule: RunnerSchedule{
				TimeZone: "America/New_York",
				Ranges: []RunnerScheduleRange{
					{
						Days:       []string{"Saturday", "Sunday"},
						Start:      "00:00",
						End:        "23:59",
						MaxRunners: ptr.To(uint(4)),
					},
				},
			},
			baseMinIdle:    2,
			baseMaxRunners: 10,
		},
		{
			name: "valid enabled-only override",
			schedule: RunnerSchedule{
				TimeZone: "Europe/Berlin",
				Ranges: []RunnerScheduleRange{
					{
						Days:    []string{"Sunday"},
						Start:   "22:00",
						End:     "06:00",
						Enabled: ptr.To(false),
					},
				},
			},
			baseMinIdle:    2,
			baseMaxRunners: 10,
		},
		{
			name: "valid combined override raising both minIdle and maxRunners above baseline max",
			schedule: RunnerSchedule{
				TimeZone: "UTC",
				Ranges: []RunnerScheduleRange{
					{
						Days:           []string{"Friday"},
						Start:          "09:00",
						End:            "17:00",
						MinIdleRunners: ptr.To(uint(12)),
						MaxRunners:     ptr.To(uint(20)),
						Enabled:        ptr.To(true),
					},
				},
			},
			baseMinIdle:    1,
			baseMaxRunners: 10,
		},
		{
			name: "rejects Local timezone",
			schedule: RunnerSchedule{
				TimeZone: "Local",
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Monday"}, Start: "08:00", End: "18:00", MinIdleRunners: ptr.To(uint(2))},
				},
			},
			baseMinIdle:    0,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects unknown IANA timezone",
			schedule: RunnerSchedule{
				TimeZone: "Mars/Olympus_Mons",
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Monday"}, Start: "08:00", End: "18:00", MinIdleRunners: ptr.To(uint(2))},
				},
			},
			baseMinIdle:    0,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name:           "rejects empty ranges",
			schedule:       RunnerSchedule{TimeZone: "UTC"},
			baseMinIdle:    0,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects invalid weekday",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Funday"}, Start: "08:00", End: "18:00", MinIdleRunners: ptr.To(uint(2))},
				},
			},
			baseMinIdle:    0,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects duplicate weekday",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Monday", "Monday"}, Start: "08:00", End: "18:00", MinIdleRunners: ptr.To(uint(2))},
				},
			},
			baseMinIdle:    0,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects non-padded time",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Monday"}, Start: "8:00", End: "18:00", MinIdleRunners: ptr.To(uint(2))},
				},
			},
			baseMinIdle:    0,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects equal start and end",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Monday"}, Start: "08:00", End: "08:00", MinIdleRunners: ptr.To(uint(2))},
				},
			},
			baseMinIdle:    0,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects range with no override fields set",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Monday"}, Start: "08:00", End: "18:00"},
				},
			},
			baseMinIdle:    0,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects range maxRunners of 0",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Monday"}, Start: "08:00", End: "18:00", MaxRunners: ptr.To(uint(0))},
				},
			},
			baseMinIdle:    0,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects range minIdleRunners above baseline maxRunners",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Monday"}, Start: "08:00", End: "18:00", MinIdleRunners: ptr.To(uint(11))},
				},
			},
			baseMinIdle:    1,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects baseline minIdleRunners above range maxRunners",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{Days: []string{"Monday"}, Start: "08:00", End: "18:00", MaxRunners: ptr.To(uint(3))},
				},
			},
			baseMinIdle:    5,
			baseMaxRunners: 10,
			wantErr:        true,
		},
		{
			name: "rejects range minIdleRunners above range maxRunners",
			schedule: RunnerSchedule{
				Ranges: []RunnerScheduleRange{
					{
						Days:           []string{"Monday"},
						Start:          "08:00",
						End:            "18:00",
						MinIdleRunners: ptr.To(uint(8)),
						MaxRunners:     ptr.To(uint(5)),
					},
				},
			},
			baseMinIdle:    1,
			baseMaxRunners: 10,
			wantErr:        true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.schedule.Validate(tc.baseMinIdle, tc.baseMaxRunners)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
