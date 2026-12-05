// SPDX-License-Identifier: MIT

package controller

import (
	"context"
	"testing"
	"time"

	garmProviderParams "github.com/cloudbase/garm-provider-common/params"
	"github.com/cloudbase/garm/client/enterprises"
	"github.com/cloudbase/garm/client/instances"
	"github.com/cloudbase/garm/client/pools"
	"github.com/cloudbase/garm/params"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	garmoperatorv1beta1 "github.com/mercedes-benz/garm-operator/api/v1beta1"
	"github.com/mercedes-benz/garm-operator/pkg/client/key"
	"github.com/mercedes-benz/garm-operator/pkg/client/mock"
	"github.com/mercedes-benz/garm-operator/pkg/conditions"
)

func newScheduledTestPool(name string, opts ...func(*garmoperatorv1beta1.Pool)) *garmoperatorv1beta1.Pool {
	p := &garmoperatorv1beta1.Pool{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  testScaleSetNamespace,
			Finalizers: []string{key.PoolFinalizerName},
		},
		Spec: garmoperatorv1beta1.PoolSpec{
			GitHubScopeRef: corev1.TypedLocalObjectReference{
				APIGroup: &garmoperatorv1beta1.GroupVersion.Group,
				Kind:     string(garmoperatorv1beta1.EnterpriseScope),
				Name:     testScaleSetEntName,
			},
			ProviderName:           "kubernetes_external",
			MaxRunners:             10,
			MinIdleRunners:         0,
			ImageName:              "ubuntu-image",
			Flavor:                 "medium",
			OSType:                 "linux",
			OSArch:                 "amd64",
			Tags:                   []string{"kubernetes", "linux", "amd64"},
			Enabled:                true,
			RunnerBootstrapTimeout: 20,
		},
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

func newTestPoolImage() *garmoperatorv1beta1.Image {
	return &garmoperatorv1beta1.Image{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ubuntu-image",
			Namespace: testScaleSetNamespace,
		},
		Spec: garmoperatorv1beta1.ImageSpec{
			Tag: "ubuntu:24.04",
		},
	}
}

func TestPoolReconciler_ScheduleCreateAppliesOverridesAndRequeues(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	poolClient := mock.NewMockPoolClient(mockCtrl)
	instanceClient := mock.NewMockInstanceClient(mockCtrl)

	// Monday 2026-01-05 10:00 UTC -> inside 08:00-18:00 window.
	now := time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)

	pool := newScheduledTestPool("scheduled-pool", func(p *garmoperatorv1beta1.Pool) {
		p.Spec.RunnerSchedule = &garmoperatorv1beta1.RunnerSchedule{
			TimeZone: "UTC",
			Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
				{
					Days:           []string{"Monday"},
					Start:          "08:00",
					End:            "18:00",
					MinIdleRunners: ptr.To(uint(4)),
					MaxRunners:     ptr.To(uint(15)),
					Enabled:        ptr.To(true),
				},
			},
		}
	})

	s := scaleSetTestScheme(t)
	cl := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(pool).
		WithObjects(newTestEnterprise(), newTestPoolImage(), pool).
		Build()

	poolClient.EXPECT().
		CreateEnterprisePool(gomock.Any()).
		DoAndReturn(func(p *enterprises.CreateEnterprisePoolParams) (*enterprises.CreateEnterprisePoolOK, error) {
			if p.Body.MinIdleRunners != 4 {
				t.Errorf("CreateEnterprisePool MinIdleRunners = %d, want 4", p.Body.MinIdleRunners)
			}
			if p.Body.MaxRunners != 15 {
				t.Errorf("CreateEnterprisePool MaxRunners = %d, want 15", p.Body.MaxRunners)
			}
			if !p.Body.Enabled {
				t.Errorf("CreateEnterprisePool Enabled = false, want true")
			}
			return &enterprises.CreateEnterprisePoolOK{
				Payload: params.Pool{
					ID:             "pool-123",
					MinIdleRunners: p.Body.MinIdleRunners,
					MaxRunners:     p.Body.MaxRunners,
					Enabled:        p.Body.Enabled,
				},
			}, nil
		})

	r := &PoolReconciler{
		Client:         cl,
		Scheme:         s,
		Recorder:       events.NewFakeRecorder(10),
		PoolClient:     poolClient,
		InstanceClient: instanceClient,
		Now:            func() time.Time { return now },
	}

	res, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Namespace: pool.Namespace, Name: pool.Name},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.RequeueAfter != 8*time.Hour {
		t.Fatalf("RequeueAfter = %v, want %v", res.RequeueAfter, 8*time.Hour)
	}

	updated := &garmoperatorv1beta1.Pool{}
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: pool.Namespace, Name: pool.Name}, updated); err != nil {
		t.Fatalf("failed getting updated pool: %v", err)
	}

	// Stored baseline spec must never be mutated.
	if updated.Spec.MinIdleRunners != 0 || updated.Spec.MaxRunners != 10 {
		t.Fatalf("stored spec mutated: minIdle=%d max=%d", updated.Spec.MinIdleRunners, updated.Spec.MaxRunners)
	}
	if updated.Status.Schedule == nil {
		t.Fatal("expected status.schedule to be populated")
	}
	if updated.Status.Schedule.EffectiveMinIdleRunners != 4 || updated.Status.Schedule.EffectiveMaxRunners != 15 || !updated.Status.Schedule.EffectiveEnabled {
		t.Fatalf("unexpected status.schedule: %+v", updated.Status.Schedule)
	}
	wantNext := time.Date(2026, time.January, 5, 18, 0, 0, 0, time.UTC)
	if updated.Status.Schedule.NextTransitionTime == nil || !updated.Status.Schedule.NextTransitionTime.Time.Equal(wantNext) {
		t.Fatalf("NextTransitionTime = %v, want %v", updated.Status.Schedule.NextTransitionTime, wantNext)
	}
}

func TestPoolReconciler_ScheduleScaleDownToZeroDeletesIdleRunners(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	poolClient := mock.NewMockPoolClient(mockCtrl)
	instanceClient := mock.NewMockInstanceClient(mockCtrl)

	// Monday 2026-01-05 18:00 UTC -> window ended, baseline minIdleRunners=0, enabled=false applies.
	now := time.Date(2026, time.January, 5, 18, 0, 0, 0, time.UTC)

	pool := newScheduledTestPool("scheduled-pool", func(p *garmoperatorv1beta1.Pool) {
		p.Spec.MinIdleRunners = 0
		p.Spec.Enabled = false
		p.Status.ID = "pool-123"
		p.Spec.RunnerSchedule = &garmoperatorv1beta1.RunnerSchedule{
			TimeZone: "UTC",
			Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
				{
					Days:           []string{"Monday"},
					Start:          "08:00",
					End:            "18:00",
					MinIdleRunners: ptr.To(uint(3)),
					Enabled:        ptr.To(true),
				},
			},
		}
	})

	s := scaleSetTestScheme(t)
	cl := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(pool).
		WithObjects(newTestEnterprise(), newTestPoolImage(), pool).
		Build()

	garmLivePool := &pools.GetPoolOK{
		Payload: params.Pool{
			ID:                     "pool-123",
			EnterpriseID:           testScaleSetEntID,
			EnterpriseName:         testScaleSetEntName,
			ProviderName:           "kubernetes_external",
			MinIdleRunners:         3,
			MaxRunners:             10,
			Enabled:                true,
			Image:                  "ubuntu:24.04",
			Flavor:                 "medium",
			OSType:                 "linux",
			OSArch:                 "amd64",
			RunnerBootstrapTimeout: 20,
			Instances: []params.Instance{
				{
					Name:         "idle-runner-1",
					Status:       garmProviderParams.InstanceRunning,
					RunnerStatus: params.RunnerIdle,
				},
			},
		},
	}

	poolClient.EXPECT().GetPool(gomock.Any()).Return(garmLivePool, nil).Times(2)
	poolClient.EXPECT().
		UpdatePool(gomock.Any()).
		DoAndReturn(func(p *pools.UpdatePoolParams) (*pools.UpdatePoolOK, error) {
			if p.Body.MinIdleRunners == nil || *p.Body.MinIdleRunners != 0 {
				t.Errorf("UpdatePool MinIdleRunners = %v, want 0", p.Body.MinIdleRunners)
			}
			if p.Body.Enabled == nil || *p.Body.Enabled != false {
				t.Errorf("UpdatePool Enabled = %v, want false", p.Body.Enabled)
			}
			return &pools.UpdatePoolOK{Payload: garmLivePool.Payload}, nil
		})
	instanceClient.EXPECT().
		DeleteInstance(instances.NewDeleteInstanceParams().WithInstanceName("idle-runner-1")).
		Return(nil)

	r := &PoolReconciler{
		Client:         cl,
		Scheme:         s,
		Recorder:       events.NewFakeRecorder(10),
		PoolClient:     poolClient,
		InstanceClient: instanceClient,
		Now:            func() time.Time { return now },
	}

	res, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Namespace: pool.Namespace, Name: pool.Name},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Next transition is next Monday 08:00 UTC (6 days + 14 hours).
	wantDelay := (6*24 + 14) * time.Hour
	if res.RequeueAfter != wantDelay {
		t.Fatalf("RequeueAfter = %v, want %v", res.RequeueAfter, wantDelay)
	}

	updated := &garmoperatorv1beta1.Pool{}
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: pool.Namespace, Name: pool.Name}, updated); err != nil {
		t.Fatalf("failed getting updated pool: %v", err)
	}
	if updated.Status.Schedule == nil || updated.Status.Schedule.EffectiveMinIdleRunners != 0 || updated.Status.Schedule.EffectiveEnabled {
		t.Fatalf("unexpected status.schedule: %+v", updated.Status.Schedule)
	}
}

func TestPoolReconciler_InvalidScheduleMarksNotReadyWithoutGarmCalls(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	poolClient := mock.NewMockPoolClient(mockCtrl)
	instanceClient := mock.NewMockInstanceClient(mockCtrl)

	pool := newScheduledTestPool("bad-schedule-pool", func(p *garmoperatorv1beta1.Pool) {
		p.Spec.RunnerSchedule = &garmoperatorv1beta1.RunnerSchedule{
			TimeZone: "Invalid/Zone",
			Ranges: []garmoperatorv1beta1.RunnerScheduleRange{
				{Days: []string{"Monday"}, Start: "08:00", End: "18:00", MinIdleRunners: ptr.To(uint(2))},
			},
		}
	})

	s := scaleSetTestScheme(t)
	cl := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(pool).
		WithObjects(pool).
		Build()

	r := &PoolReconciler{
		Client:         cl,
		Scheme:         s,
		Recorder:       events.NewFakeRecorder(10),
		PoolClient:     poolClient,
		InstanceClient: instanceClient,
		Now:            func() time.Time { return time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC) },
	}

	res, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Namespace: pool.Namespace, Name: pool.Name},
	})
	if err != nil {
		t.Fatalf("expected nil error for invalid spec, got %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected no requeue for invalid spec, got %v", res.RequeueAfter)
	}

	updated := &garmoperatorv1beta1.Pool{}
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: pool.Namespace, Name: pool.Name}, updated); err != nil {
		t.Fatalf("failed getting updated pool: %v", err)
	}
	cond := conditions.Get(updated, conditions.ReadyCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != string(conditions.InvalidSpecReason) {
		t.Fatalf("expected Ready=False InvalidSpec, got %+v", cond)
	}
	if updated.Status.Schedule != nil {
		t.Fatalf("expected status.schedule to be nil on invalid spec, got %+v", updated.Status.Schedule)
	}
}
