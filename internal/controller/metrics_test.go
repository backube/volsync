/*
Copyright 2026 The VolSync authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published
by the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var _ = Describe("VolSync metrics", func() {
	const (
		namespace = "metrics-test"
		pvc1      = "pvc1"
		pvc2      = "pvc2"
	)

	record := func(name, role, pvcName string) {
		m := newVolSyncMetrics(prometheus.Labels{
			"obj_name":      name,
			"obj_namespace": namespace,
			"role":          role,
			"method":        "test",
			"pvc_name":      pvcName,
		})
		m.MissedIntervals.Inc()
		m.OutOfSync.Set(1)
		m.SyncDurations.Observe(1)
	}

	// Returns the pvc_name label of every series that exists for a CR
	pvcNames := func(name, role string) []string {
		families, err := metrics.Registry.Gather()
		Expect(err).NotTo(HaveOccurred())
		found := []string{}
		for _, family := range families {
			for _, metric := range family.GetMetric() {
				labels := map[string]string{}
				for _, l := range metric.GetLabel() {
					labels[l.GetName()] = l.GetValue()
				}
				if labels["obj_name"] == name && labels["obj_namespace"] == namespace && labels["role"] == role {
					found = append(found, labels["pvc_name"])
				}
			}
		}
		return found
	}

	It("labels each metric with the PVC name and keeps values while it is unchanged", func() {
		record("unchanged", "source", pvc1)
		record("unchanged", "source", pvc1)
		Expect(pvcNames("unchanged", "source")).To(Equal([]string{pvc1, pvc1, pvc1}))

		families, err := metrics.Registry.Gather()
		Expect(err).NotTo(HaveOccurred())
		for _, family := range families {
			if family.GetName() != "volsync_missed_intervals_total" {
				continue
			}
			for _, metric := range family.GetMetric() {
				for _, l := range metric.GetLabel() {
					if l.GetName() == "obj_name" && l.GetValue() == "unchanged" {
						Expect(metric.GetCounter().GetValue()).To(Equal(2.0))
					}
				}
			}
		}
	})

	It("removes the old series when the PVC changes", func() {
		record("changed", "source", pvc1)
		record("changed", "destination", pvc1)
		record("changed", "source", pvc2)
		Expect(pvcNames("changed", "source")).To(Equal([]string{pvc2, pvc2, pvc2}))
		// The other role is a different CR
		Expect(pvcNames("changed", "destination")).To(HaveLen(3))
	})

	DescribeTable("removes the series when the CR no longer exists",
		func(role string, newReconciler func() reconcile.Reconciler) {
			record("deleted", role, pvc1)
			record("kept", role, pvc1)
			_, err := newReconciler().Reconcile(ctx, ctrl.Request{
				NamespacedName: types.NamespacedName{Namespace: namespace, Name: "deleted"},
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(pvcNames("deleted", role)).To(BeEmpty())
			Expect(pvcNames("kept", role)).To(HaveLen(3))
		},
		Entry("ReplicationSource", "source", func() reconcile.Reconciler {
			return &ReplicationSourceReconciler{Client: k8sDirectClient, Log: ctrl.Log}
		}),
		Entry("ReplicationDestination", "destination", func() reconcile.Reconciler {
			return &ReplicationDestinationReconciler{Client: k8sDirectClient, Log: ctrl.Log}
		}),
	)
})
