// SPDX-License-Identifier: MIT

package controller

import (
	"context"
	"testing"
	"time"

	"github.com/cloudbase/garm/client/organizations"
	"github.com/cloudbase/garm/client/scalesets"
	"github.com/cloudbase/garm/params"
	"go.uber.org/mock/gomock"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	garmoperatorv1beta1 "github.com/mercedes-benz/garm-operator/api/v1beta1"
	"github.com/mercedes-benz/garm-operator/pkg/client/mock"
	"github.com/mercedes-benz/garm-operator/pkg/conditions"
)

func TestScaleSetReconciler_ScheduleCreateAppliesAllOverridesAndRequeues(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ssClient := mock.NewMockScaleSetClient(mockCtrl)
	instanceClient := mock.NewMockInstanceClient(mockCtrl)

	// Monday 2026-01-05 10:00 UTC -> inside 08:00-18:00 window.
	now := time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)

	set := newTestScaleSet("scheduled-ss", func(ss *garmoperatorv1beta1.ScaleSet) {
		ss.Spec.MinIdleRunners = 1
		ss.Spec.MaxRunners = 10
		ss.Spec.Enabled = false
		ss.Spec.RunnerSchedule = &garmoperatorv1beta1.RunnerSchedule{
			TimeZone: "UTC",
			Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
				{
					Days:           []string{"Monday"},
					Start:          "08:00",
					End:            "18:00",
					MinIdleRunners: ptr.To(uint(5)),
					MaxRunners:     ptr.To(uint(20)),
					Enabled:        ptr.To(true),
				},
			},
		}
	})

	s := scaleSetTestScheme(t)
	cl := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(set).
		WithObjects(newTestOrg(), set).
		Build()

	ssClient.EXPECT().
		ListOrgScaleSets(testScaleSetOrgID).
		Return(&organizations.ListOrgScaleSetsOK{Payload: nil}, nil)
	ssClient.EXPECT().
		CreateOrgScaleSet(testScaleSetOrgID, gomock.Any()).
		DoAndReturn(func(_ string, p *organizations.CreateOrgScaleSetParams) (*organizations.CreateOrgScaleSetOK, error) {
			if p.Body.MinIdleRunners != 5 {
				t.Errorf("CreateOrgScaleSet MinIdleRunners = %d, want 5", p.Body.MinIdleRunners)
			}
			if p.Body.MaxRunners != 20 {
				t.Errorf("CreateOrgScaleSet MaxRunners = %d, want 20", p.Body.MaxRunners)
			}
			if !p.Body.Enabled {
				t.Errorf("CreateOrgScaleSet Enabled = false, want true")
			}
			return &organizations.CreateOrgScaleSetOK{
				Payload: params.ScaleSet{ID: 42, Name: set.Name, Enabled: p.Body.Enabled},
			}, nil
		})

	r := &ScaleSetReconciler{
		Client:         cl,
		Scheme:         s,
		Recorder:       events.NewFakeRecorder(10),
		ScaleSetClient: ssClient,
		InstanceClient: instanceClient,
		Now:            func() time.Time { return now },
	}

	res, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Namespace: set.Namespace, Name: set.Name},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.RequeueAfter != 8*time.Hour {
		t.Fatalf("RequeueAfter = %v, want %v", res.RequeueAfter, 8*time.Hour)
	}

	updated := &garmoperatorv1beta1.ScaleSet{}
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: set.Namespace, Name: set.Name}, updated); err != nil {
		t.Fatalf("failed getting updated scaleset: %v", err)
	}

	// Stored spec baseline must never be mutated.
	if updated.Spec.MinIdleRunners != 1 || updated.Spec.MaxRunners != 10 || updated.Spec.Enabled {
		t.Fatalf("stored spec mutated: minIdle=%d max=%d enabled=%v", updated.Spec.MinIdleRunners, updated.Spec.MaxRunners, updated.Spec.Enabled)
	}
	if updated.Status.Schedule == nil {
		t.Fatal("expected status.schedule to be populated")
	}
	if updated.Status.Schedule.EffectiveMinIdleRunners != 5 || updated.Status.Schedule.EffectiveMaxRunners != 20 || !updated.Status.Schedule.EffectiveEnabled {
		t.Fatalf("unexpected status.schedule: %+v", updated.Status.Schedule)
	}
	wantNext := time.Date(2026, time.January, 5, 18, 0, 0, 0, time.UTC)
	if updated.Status.Schedule.NextTransitionTime == nil || !updated.Status.Schedule.NextTransitionTime.Time.Equal(wantNext) {
		t.Fatalf("NextTransitionTime = %v, want %v", updated.Status.Schedule.NextTransitionTime, wantNext)
	}
}

func TestScaleSetReconciler_ScheduleUpdateDisablesOutsideWindow(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ssClient := mock.NewMockScaleSetClient(mockCtrl)
	instanceClient := mock.NewMockInstanceClient(mockCtrl)

	// Saturday 2026-01-10 12:00 UTC -> weekend disabled window.
	now := time.Date(2026, time.January, 10, 12, 0, 0, 0, time.UTC)

	set := newTestScaleSet("scheduled-ss", func(ss *garmoperatorv1beta1.ScaleSet) {
		ss.Status.ID = "42"
		ss.Spec.MinIdleRunners = 2
		ss.Spec.MaxRunners = 10
		ss.Spec.Enabled = true
		ss.Spec.RunnerSchedule = &garmoperatorv1beta1.RunnerSchedule{
			TimeZone: "UTC",
			Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
				{
					Days:           []string{"Saturday", "Sunday"},
					Start:          "00:00",
					End:            "23:59",
					MinIdleRunners: ptr.To(uint(0)),
					Enabled:        ptr.To(false),
				},
			},
		}
	})

	s := scaleSetTestScheme(t)
	cl := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(set).
		WithObjects(newTestOrg(), set).
		Build()

	live := params.ScaleSet{
		ID:                     42,
		Name:                   set.Name,
		OrgID:                  testScaleSetOrgID,
		ProviderName:           set.Spec.ProviderName,
		Image:                  set.Spec.Image,
		Flavor:                 set.Spec.Flavor,
		OSType:                 set.Spec.OSType,
		OSArch:                 set.Spec.OSArch,
		MinIdleRunners:         2,
		MaxRunners:             10,
		RunnerBootstrapTimeout: set.Spec.RunnerBootstrapTimeout,
		Enabled:                true,
		Tags:                   []params.Tag{{Name: "large"}, {Name: "ubuntu"}},
	}

	ssClient.EXPECT().GetScaleSet(uint(42)).Return(&scalesets.GetScaleSetOK{Payload: live}, nil)
	ssClient.EXPECT().
		UpdateScaleSet(uint(42), gomock.Any()).
		DoAndReturn(func(_ uint, p *scalesets.UpdateScaleSetParams) (*scalesets.UpdateScaleSetOK, error) {
			if p.Body.MinIdleRunners == nil || *p.Body.MinIdleRunners != 0 {
				t.Errorf("UpdateScaleSet MinIdleRunners = %v, want 0", p.Body.MinIdleRunners)
			}
			if p.Body.Enabled == nil || *p.Body.Enabled != false {
				t.Errorf("UpdateScaleSet Enabled = %v, want false", p.Body.Enabled)
			}
			return &scalesets.UpdateScaleSetOK{Payload: live}, nil
		})

	r := &ScaleSetReconciler{
		Client:         cl,
		Scheme:         s,
		Recorder:       events.NewFakeRecorder(10),
		ScaleSetClient: ssClient,
		InstanceClient: instanceClient,
		Now:            func() time.Time { return now },
	}

	res, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Namespace: set.Namespace, Name: set.Name},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.RequeueAfter != 11*time.Hour+59*time.Minute {
		t.Fatalf("RequeueAfter = %v, want 11h59m", res.RequeueAfter)
	}

	updated := &garmoperatorv1beta1.ScaleSet{}
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: set.Namespace, Name: set.Name}, updated); err != nil {
		t.Fatalf("failed getting updated scaleset: %v", err)
	}
	if updated.Status.Schedule == nil || updated.Status.Schedule.EffectiveMinIdleRunners != 0 || updated.Status.Schedule.EffectiveEnabled {
		t.Fatalf("unexpected status.schedule: %+v", updated.Status.Schedule)
	}
}

func TestScaleSetReconciler_InvalidScheduleClearsStatusAndSkipsGarm(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ssClient := mock.NewMockScaleSetClient(mockCtrl)
	instanceClient := mock.NewMockInstanceClient(mockCtrl)

	set := newTestScaleSet("bad-ss", func(ss *garmoperatorv1beta1.ScaleSet) {
		ss.Status.Schedule = &garmoperatorv1beta1.RunnerScheduleStatus{
			EffectiveMinIdleRunners: 3,
			EffectiveMaxRunners:     10,
			EffectiveEnabled:        true,
		}
		ss.Spec.RunnerSchedule = &garmoperatorv1beta1.RunnerSchedule{
			TimeZone: "Invalid/Zone",
			Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
				{Days: []string{"Monday"}, Start: "08:00", End: "18:00", MinIdleRunners: ptr.To(uint(2))},
			},
		}
	})

	s := scaleSetTestScheme(t)
	cl := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(set).
		WithObjects(set).
		Build()

	r := &ScaleSetReconciler{
		Client:         cl,
		Scheme:         s,
		Recorder:       events.NewFakeRecorder(10),
		ScaleSetClient: ssClient,
		InstanceClient: instanceClient,
		Now:            func() time.Time { return time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC) },
	}

	res, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Namespace: set.Namespace, Name: set.Name},
	})
	if err != nil {
		t.Fatalf("expected nil error for invalid spec, got %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected no requeue, got %v", res.RequeueAfter)
	}

	updated := &garmoperatorv1beta1.ScaleSet{}
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: set.Namespace, Name: set.Name}, updated); err != nil {
		t.Fatalf("failed getting updated scaleset: %v", err)
	}
	cond := conditions.Get(updated, conditions.ReadyCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != string(conditions.InvalidSpecReason) {
		t.Fatalf("expected Ready=False InvalidSpec, got %+v", cond)
	}
	if updated.Status.Schedule != nil {
		t.Fatalf("expected status.schedule to be cleared on invalid spec, got %+v", updated.Status.Schedule)
	}
}
