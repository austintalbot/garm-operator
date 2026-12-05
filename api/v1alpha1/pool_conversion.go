// SPDX-License-Identifier: MIT
package v1alpha1

import (
	apiconversion "k8s.io/apimachinery/pkg/conversion"
	"sigs.k8s.io/controller-runtime/pkg/conversion"

	"github.com/mercedes-benz/garm-operator/api/v1beta1"
)

var _ conversion.Convertible = &Pool{}

func (p *Pool) ConvertTo(dstRaw conversion.Hub) error {
	return Convert_v1alpha1_Pool_To_v1beta1_Pool(p, dstRaw.(*v1beta1.Pool), nil)
}

func (p *Pool) ConvertFrom(dstRaw conversion.Hub) error {
	return Convert_v1beta1_Pool_To_v1alpha1_Pool(dstRaw.(*v1beta1.Pool), p, nil)
}

// Convert_v1beta1_PoolSpec_To_v1alpha1_PoolSpec converts v1beta1.PoolSpec to v1alpha1.PoolSpec.
// RunnerSchedule is v1beta1-only and omitted in the deprecated v1alpha1 schema.
func Convert_v1beta1_PoolSpec_To_v1alpha1_PoolSpec(in *v1beta1.PoolSpec, out *PoolSpec, s apiconversion.Scope) error {
	return autoConvert_v1beta1_PoolSpec_To_v1alpha1_PoolSpec(in, out, s)
}

// Convert_v1beta1_PoolStatus_To_v1alpha1_PoolStatus converts v1beta1.PoolStatus to v1alpha1.PoolStatus.
// Schedule is v1beta1-only and omitted in the deprecated v1alpha1 schema.
func Convert_v1beta1_PoolStatus_To_v1alpha1_PoolStatus(in *v1beta1.PoolStatus, out *PoolStatus, s apiconversion.Scope) error {
	return autoConvert_v1beta1_PoolStatus_To_v1alpha1_PoolStatus(in, out, s)
}
