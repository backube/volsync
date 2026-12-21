//go:build !disable_rsynctls

/*
Copyright 2021 The VolSync authors.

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

package rsynctls

import (
	"flag"
	"os"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	snapv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	volsyncv1alpha1 "github.com/backube/volsync/api/v1alpha1"
	"github.com/backube/volsync/internal/controller/mover"
	"github.com/backube/volsync/internal/controller/utils"
)

const (
	maxWait  = "60s"
	timeout  = "30s"
	interval = "1s"
)

var _ = Describe("Rsync properly registers", func() {
	When("Rsync's registration function is called", func() {
		BeforeEach(func() {
			Expect(Register()).To(Succeed())
		})

		It("is added to the mover catalog", func() {
			found := false
			for _, v := range mover.Catalog {
				if _, ok := v.(*Builder); ok {
					found = true
				}
			}
			Expect(found).To(BeTrue())
		})
	})
})

var _ = Describe("Rsync init flags and env vars", func() {
	logger := zap.New(zap.UseDevMode(true), zap.WriteTo(GinkgoWriter))
	When("Rsync builder inits flags", func() {
		var builderForInitTests *Builder
		var testPflagSet *pflag.FlagSet
		BeforeEach(func() {
			os.Unsetenv(rsyncTLSContainerImageEnvVar)

			// Instantiate new viper instance and flagset instance just for this test
			testViper := viper.New()
			testFlagSet := flag.NewFlagSet("testflagset", flag.ExitOnError)

			// New Builder for this test - use testViper and testFlagSet so we can modify
			// flags for these tests without modifying global flags and potentially affecting other tests
			var err error
			builderForInitTests, err = newBuilder(testViper, testFlagSet)
			Expect(err).NotTo(HaveOccurred())
			Expect(builderForInitTests).NotTo(BeNil())

			// code here (see main.go) for viper to bind cmd line flags (including those
			// defined in the mover Register() func)
			// Bind viper to a new set of flags so each of these tests can get their own
			testPflagSet = pflag.NewFlagSet("testpflagset", pflag.ExitOnError)
			testPflagSet.AddGoFlagSet(testFlagSet)
			Expect(testViper.BindPFlags(testPflagSet)).To(Succeed())
		})

		AfterEach(func() {
			os.Unsetenv(rsyncTLSContainerImageEnvVar)
		})

		JustBeforeEach(func() {
			// Common checks - make sure if we instantiate a source/dest mover, it uses the container image that
			// was picked up by flags/command line etc from the builder
			var err error

			rs := &volsyncv1alpha1.ReplicationSource{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "testrscr",
					Namespace: "testing",
				},
				Spec: volsyncv1alpha1.ReplicationSourceSpec{
					RsyncTLS: &volsyncv1alpha1.ReplicationSourceRsyncTLSSpec{},
				},
				Status: &volsyncv1alpha1.ReplicationSourceStatus{}, // Controller sets status to non-nil
			}
			sourceMover, err := builderForInitTests.FromSource(k8sClient, logger, &events.FakeRecorder{}, rs,
				true /* privileged */)
			Expect(err).NotTo(HaveOccurred())
			Expect(sourceMover).NotTo(BeNil())
			sourceRsyncMover, _ := sourceMover.(*Mover)
			Expect(sourceRsyncMover.containerImage).To(Equal(builderForInitTests.getRsyncTLSContainerImage()))

			rd := &volsyncv1alpha1.ReplicationDestination{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "rd",
					Namespace: "testing",
				},
				Spec: volsyncv1alpha1.ReplicationDestinationSpec{
					Trigger:  &volsyncv1alpha1.ReplicationDestinationTriggerSpec{},
					RsyncTLS: &volsyncv1alpha1.ReplicationDestinationRsyncTLSSpec{},
				},
				Status: &volsyncv1alpha1.ReplicationDestinationStatus{}, // Controller sets status to non-nil
			}
			destMover, err := builderForInitTests.FromDestination(k8sClient, logger, &events.FakeRecorder{}, rd,
				true /* privileged */)
			Expect(err).NotTo(HaveOccurred())
			Expect(destMover).NotTo(BeNil())
			destRsyncMover, _ := destMover.(*Mover)
			Expect(destRsyncMover.containerImage).To(Equal(builderForInitTests.getRsyncTLSContainerImage()))
		})

		Context("When no command line flag or ENV var is specified", func() {
			It("Should use the default rsync container image", func() {
				Expect(builderForInitTests.getRsyncTLSContainerImage()).To(Equal(defaultRsyncTLSContainerImage))
			})
		})

		Context("When rsync container image command line flag is specified", func() {
			const cmdLineOverrideImageName = "test-rsync-image-name:cmdlineoverride"
			BeforeEach(func() {
				// Manually set the value of the command line flag
				Expect(testPflagSet.Set("rsync-tls-container-image", cmdLineOverrideImageName)).To(Succeed())
			})
			It("Should use the rsync container image set by the cmd line flag", func() {
				Expect(builderForInitTests.getRsyncTLSContainerImage()).To(Equal(cmdLineOverrideImageName))
			})

			Context("And env var is set", func() {
				const envVarOverrideShouldBeIgnored = "test-rsync-image-name:donotuseme"
				BeforeEach(func() {
					os.Setenv(rsyncTLSContainerImageEnvVar, envVarOverrideShouldBeIgnored)
				})
				It("Should still use the cmd line flag instead of the env var", func() {
					Expect(builderForInitTests.getRsyncTLSContainerImage()).To(Equal(cmdLineOverrideImageName))
				})
			})
		})

		Context("When rsync container image cmd line flag is not set and env var is", func() {
			const envVarOverrideImageName = "test-rsync-image-name:setbyenvvar"
			BeforeEach(func() {
				os.Setenv(rsyncTLSContainerImageEnvVar, envVarOverrideImageName)
			})
			It("Should use the value from the env var", func() {
				Expect(builderForInitTests.getRsyncTLSContainerImage()).To(Equal(envVarOverrideImageName))
			})
		})
	})
})

var _ = Describe("Rsync ignores other movers", func() {
	logger := zap.New(zap.UseDevMode(true), zap.WriteTo(GinkgoWriter))
	When("An RS isn't for rsync", func() {
		It("is ignored", func() {
			rs := &volsyncv1alpha1.ReplicationSource{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cr",
					Namespace: "blah",
				},
				Spec: volsyncv1alpha1.ReplicationSourceSpec{
					RsyncTLS: nil,
				},
			}
			m, e := commonBuilderForTestSuite.FromSource(k8sClient, logger, &events.FakeRecorder{}, rs,
				true /* privileged */)
			Expect(m).To(BeNil())
			Expect(e).NotTo(HaveOccurred())
		})
	})
	When("An RD isn't for rsync", func() {
		It("is ignored", func() {
			rd := &volsyncv1alpha1.ReplicationDestination{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "x",
					Namespace: "y",
				},
				Spec: volsyncv1alpha1.ReplicationDestinationSpec{
					RsyncTLS: nil,
				},
			}
			m, e := commonBuilderForTestSuite.FromDestination(k8sClient, logger, &events.FakeRecorder{}, rd,
				true /* privileged */)
			Expect(m).To(BeNil())
			Expect(e).NotTo(HaveOccurred())
		})
	})
})

//nolint:goconst
var _ = Describe("RsyncTLS as a source", func() {
	var ns *corev1.Namespace
	logger := zap.New(zap.UseDevMode(true), zap.WriteTo(GinkgoWriter))
	var rs *volsyncv1alpha1.ReplicationSource
	var sPVC *corev1.PersistentVolumeClaim
	var mover *Mover
	BeforeEach(func() {
		// Create namespace for test
		ns = &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "vh-",
			},
		}
		Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		Expect(ns.Name).NotTo(BeEmpty())

		sc := "spvcsc"
		sPVC = &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "s",
				Namespace: ns.Name,
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						"storage": resource.MustParse("7Gi"),
					},
				},
				StorageClassName: &sc,
			},
		}
		Expect(k8sClient.Create(ctx, sPVC)).To(Succeed())
		// Scaffold ReplicationSource
		rs = &volsyncv1alpha1.ReplicationSource{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "rs",
				Namespace: ns.Name,
			},
			Spec: volsyncv1alpha1.ReplicationSourceSpec{
				SourcePVC: sPVC.Name,
				Trigger:   &volsyncv1alpha1.ReplicationSourceTriggerSpec{},
				RsyncTLS:  &volsyncv1alpha1.ReplicationSourceRsyncTLSSpec{},
				Paused:    false,
			},
		}
	})
	JustBeforeEach(func() {
		Expect(k8sClient.Create(ctx, rs)).To(Succeed())
	})
	AfterEach(func() {
		// All resources are namespaced, so this should clean it all up
		Expect(k8sClient.Delete(ctx, ns)).To(Succeed())
	})
	When("used as source", func() {
		JustBeforeEach(func() {
			// Controller sets status to non-nil
			rs.Status = &volsyncv1alpha1.ReplicationSourceStatus{}

			m, err := commonBuilderForTestSuite.FromSource(k8sClient, logger, &events.FakeRecorder{}, rs,
				true /* privileged */)
			Expect(err).ToNot(HaveOccurred())
			Expect(m).NotTo(BeNil())
			mover, _ = m.(*Mover)
			Expect(mover).NotTo(BeNil())
		})

		Context("Source volume is handled properly", func() {
			When("CopyMethod is None", func() {
				BeforeEach(func() {
					rs.Spec.RsyncTLS.CopyMethod = volsyncv1alpha1.CopyMethodNone
				})
				It("the source is used as the data PVC", func() {
					dataPVC, err := mover.ensureSourcePVC(ctx)
					Expect(err).ToNot(HaveOccurred())
					Expect(dataPVC.Name).To(Equal(sPVC.Name))
					// It's not owned by the CR
					Expect(dataPVC.OwnerReferences).To(BeEmpty())
					// It won't be cleaned up at the end of the transfer
					Expect(dataPVC.Labels).NotTo(HaveKey("volsync.backube/cleanup"))
				})
			})
			When("CopyMethod is Direct", func() {
				BeforeEach(func() {
					rs.Spec.RsyncTLS.CopyMethod = volsyncv1alpha1.CopyMethodDirect
				})
				It("the source is used as the data PVC", func() {
					dataPVC, err := mover.ensureSourcePVC(ctx)
					Expect(err).ToNot(HaveOccurred())
					Expect(dataPVC.Name).To(Equal(sPVC.Name))
					// It's not owned by the CR
					Expect(dataPVC.OwnerReferences).To(BeEmpty())
					// It won't be cleaned up at the end of the transfer
					Expect(dataPVC.Labels).NotTo(HaveKey("volsync.backube/cleanup"))
				})
			})
			When("CopyMethod is Clone", func() {
				BeforeEach(func() {
					rs.Spec.RsyncTLS.CopyMethod = volsyncv1alpha1.CopyMethodClone
				})
				It("the source is NOT used as the data PVC", func() {
					dataPVC, err := mover.ensureSourcePVC(ctx)
					Expect(err).ToNot(HaveOccurred())
					Expect(dataPVC.Name).NotTo(Equal(sPVC.Name))
					// It's owned by the CR
					Expect(dataPVC.OwnerReferences).NotTo(BeEmpty())
					// It will be cleaned up at the end of the transfer
					Expect(dataPVC.Labels).To(HaveKey("volsync.backube/cleanup"))
				})

				When("the use-copy-trigger annotation exists on the source (data) PVC", func() {
					BeforeEach(func() {
						sPVC.Annotations = map[string]string{
							volsyncv1alpha1.UseCopyTriggerAnnotation: "yes", // Any value is ok
						}
						Expect(k8sClient.Update(ctx, sPVC)).To(Succeed())
					})
					JustBeforeEach(func() {
						dataPVC, err := mover.ensureSourcePVC(ctx)
						Expect(err).NotTo(HaveOccurred())
						// VolSync should not create the clone yet (Waiting on user-supplied copy-trigger)
						Expect(dataPVC).To(BeNil())

						// re-load sPVC to see that volsync has added latest-copy-trigger annotation
						// k8sClient is direct in this test, so no need for Eventually()
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())
						latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
						Expect(ok).To(BeTrue())
						Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueWaitingForTrigger))

						// Also should have a waiting-since timestamp annotation
						waitingSince, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation]
						Expect(ok).To(BeTrue())

						waitingSinceTime, err := time.Parse(time.RFC3339, waitingSince)
						Expect(err).NotTo(HaveOccurred())
						Expect(waitingSinceTime.Before(time.Now().Add(1 * time.Second))).To(BeTrue())
					})
					It("Should wait before creating the clone and set latest-copy-status to WaitingForTrigger", func() {
						// Tests are in JustBeforeEach above
						// Let's also confirm that no latest-status-trigger has been set yet
						_, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
						Expect(ok).To(BeFalse())
					})
					When("The trigger is not updated in > 10 mins", func() {
						JustBeforeEach(func() {
							// Fake out long waiting time by manually setting the latest-copy-waiting-since to an old value
							oldTime := time.Now().Add(-15 * time.Minute) // Subtract 15 mins
							sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation] = oldTime.UTC().Format(time.RFC3339)
							Expect(k8sClient.Update(ctx, sPVC)).To(Succeed())

							// Now run another ensureSourcePVC/reconcile
							dataPVC, err := mover.ensureSourcePVC(ctx)
							Expect(err).NotTo(HaveOccurred())
							Expect(dataPVC).To(BeNil())
							// Err is not returned
							// However the latestMoverStatus should be updated to show the error
						})
						It("should update latestMoverStatus with an error", func() {
							Expect(mover.latestMoverStatus).NotTo(BeNil())
							Expect(mover.latestMoverStatus.Result).To(Equal(volsyncv1alpha1.MoverResultFailed))
							Expect(mover.latestMoverStatus.Logs).To(ContainSubstring("Timed out waiting for copy-trigger"))
						})
					})
					When("The user triggers the clone to proceed via copy-trigger annotation", func() {
						var dataPVC *corev1.PersistentVolumeClaim
						JustBeforeEach(func() {
							// set a copy-trigger annotation
							sPVC.Annotations[volsyncv1alpha1.CopyTriggerAnnotation] = "first-t"
							Expect(k8sClient.Update(ctx, sPVC)).To(Succeed())

							// Now run another ensureSourcePVC/reconcile
							var err error
							dataPVC, err = mover.ensureSourcePVC(ctx)
							Expect(err).NotTo(HaveOccurred())
							Expect(dataPVC).NotTo(BeNil()) // Should have proceeded to create the clone PVC

							Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())
							latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
							Expect(ok).To(BeTrue())
							Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueInProgress))

							// waiting-since timestamp annotation should now be removed
							_, ok = sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation]
							Expect(ok).To(BeFalse())
						})
						It("Should proceed with the clone and update latest-copy-status accordingly", func() {
							// Tests are in JustBeforeEach above
							// Let's also confirm that no latest-status-trigger has been set yet
							// since the clone has not gone into ClaimBound state
							_, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
							Expect(ok).To(BeFalse())
						})
						When("The clone goes to ClaimBound", func() {
							JustBeforeEach(func() {
								// Manually update clone to fake ClaimBound status
								dataPVC.Status.Phase = corev1.ClaimBound
								Expect(k8sClient.Status().Update(ctx, dataPVC)).To(Succeed())

								// Now run another ensureSourcePVC/reconcile
								var err error
								dataPVC, err = mover.ensureSourcePVC(ctx)
								Expect(err).NotTo(HaveOccurred())
								Expect(dataPVC).NotTo(BeNil())

								// re-load sourcePVC to see annotation updates
								Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())

								latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
								Expect(ok).To(BeTrue())
								Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueCompleted))

								latestCopyTrigger, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
								Expect(ok).To(BeTrue())
								Expect(latestCopyTrigger).To(Equal("first-t"))
							})
							It("Should update the latest-copy-trigger and status annotations", func() {
								// See checks in JustBeforeEach
								latestCopyTrigger := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
								userCopyTrigger := sPVC.Annotations[volsyncv1alpha1.CopyTriggerAnnotation]
								Expect(latestCopyTrigger).To(Equal(userCopyTrigger))
							})
							When("Another clone needs to be created (another sync)", func() {
								JustBeforeEach(func() {
									// remove the clone to simulate sync done, need to create for
									// the next sync
									Expect(k8sClient.Delete(ctx, dataPVC)).To(Succeed())

									// Make sure the PVC is actually deleted or we will not be
									// able to simulate a new sync (new clone required)
									dataPVCReloaded := &corev1.PersistentVolumeClaim{}
									err := k8sClient.Get(ctx, client.ObjectKeyFromObject(dataPVC), dataPVCReloaded)
									if err != nil {
										Expect(kerrors.IsNotFound(err)).To(BeTrue())
									} else {
										// clone pvc still exists - clear out finalizers to let it delete
										dataPVCReloaded.Finalizers = []string{}
										Expect(k8sClient.Update(ctx, dataPVCReloaded)).To(Succeed())
									}

									Eventually(func() bool {
										// Re-load until it is not found anymore
										err = k8sClient.Get(ctx, client.ObjectKeyFromObject(dataPVCReloaded), dataPVCReloaded)
										return err != nil && kerrors.IsNotFound(err)
									}, timeout, interval).Should(BeTrue())

									// Now run another ensureSourcePVC/reconcile
									dataPVCClone2, err := mover.ensureSourcePVC(ctx)
									Expect(err).NotTo(HaveOccurred())
									Expect(dataPVCClone2).To(BeNil())

									// re-load sPVC to see that volsync has added latest-copy-trigger annotation
									// k8sClient is direct in this test, so no need for Eventually()
									Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())
									latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
									Expect(ok).To(BeTrue())
									Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueWaitingForTrigger))

									// Also should have a waiting-since timestamp annotation
									waitingSince, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation]
									Expect(ok).To(BeTrue())

									waitingSinceTime, err := time.Parse(time.RFC3339, waitingSince)
									Expect(err).NotTo(HaveOccurred())
									Expect(waitingSinceTime.Before(time.Now().Add(1 * time.Second))).To(BeTrue())
								})
								It("Should again wait for the copy-trigger to be updated to a new value", func() {
									// the latestcopytrigger should still be from the previous sync
									latestCopyTrigger, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
									Expect(ok).To(BeTrue())
									Expect(latestCopyTrigger).To(Equal("first-t"))
								})
								When("The user updates the copy-trigger to a new value", func() {
									var dataPVCClone2 *corev1.PersistentVolumeClaim

									JustBeforeEach(func() {
										// update the copy-trigger annotation
										sPVC.Annotations[volsyncv1alpha1.CopyTriggerAnnotation] = "second-t"
										Expect(k8sClient.Update(ctx, sPVC)).To(Succeed())

										// Now run another ensureSourcePVC/reconcile
										var err error
										dataPVCClone2, err = mover.ensureSourcePVC(ctx)
										Expect(err).NotTo(HaveOccurred())
										Expect(dataPVCClone2).NotTo(BeNil()) // Should have proceeded to create the clone PVC

										Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())
										latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
										Expect(ok).To(BeTrue())
										Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueInProgress))

										// waiting-since timestamp annotation should now be removed
										_, ok = sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation]
										Expect(ok).To(BeFalse())
									})
									It("Should proceed with the clone and update latest-copy-status accordingly", func() {
										// Tests are in JustBeforeEach above
										// Let's also confirm that latest-status-trigger still has the previous trigger
										latestCopyTrigger, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
										Expect(ok).To(BeTrue())
										Expect(latestCopyTrigger).To(Equal("first-t"))
									})
									When("The clone goes to ClaimBound", func() {
										JustBeforeEach(func() {
											// Manually update clone to fake ClaimBound status
											dataPVCClone2.Status.Phase = corev1.ClaimBound
											Expect(k8sClient.Status().Update(ctx, dataPVCClone2)).To(Succeed())

											// Now run another ensureSourcePVC/reconcile
											var err error
											dataPVCClone2, err = mover.ensureSourcePVC(ctx)
											Expect(err).NotTo(HaveOccurred())
											Expect(dataPVCClone2).NotTo(BeNil())

											// re-load sourcePVC to see annotation updates
											Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())

											latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
											Expect(ok).To(BeTrue())
											Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueCompleted))

											latestCopyTrigger, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
											Expect(ok).To(BeTrue())
											Expect(latestCopyTrigger).To(Equal("second-t"))
										})
										It("Should update the latest-copy-trigger and status annotations", func() {
											// See checks in JustBeforeEach
											latestCopyTrigger := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
											userCopyTrigger := sPVC.Annotations[volsyncv1alpha1.CopyTriggerAnnotation]
											Expect(latestCopyTrigger).To(Equal(userCopyTrigger))
										})
									})
								})
							})
						})
					})
				})
			})
			When("CopyMethod is Snapshot", func() {
				BeforeEach(func() {
					rs.Spec.RsyncTLS.CopyMethod = volsyncv1alpha1.CopyMethodSnapshot
				})
				It("the source is not used as data pvc, snapshot is created", func() {
					_, err := mover.ensureSourcePVC(ctx)
					Expect(err).ToNot(HaveOccurred())

					// Snapshot should have been created
					snapshots := &snapv1.VolumeSnapshotList{}
					Expect(k8sClient.List(ctx, snapshots, client.InNamespace(rs.Namespace))).To(Succeed())
					Expect(snapshots.Items).To(HaveLen(1))
					// update the VS name
					snapshot := snapshots.Items[0]
					foo := "dummysourcesnapshot"
					// Set snapshot to be bound so the ensureSourcePVC can proceed
					snapshot.Status = &snapv1.VolumeSnapshotStatus{
						BoundVolumeSnapshotContentName: &foo,
					}
					Expect(k8sClient.Status().Update(ctx, &snapshot)).To(Succeed())

					var dataPVC *corev1.PersistentVolumeClaim
					dataPVC, err = mover.ensureSourcePVC(ctx)
					Expect(err).NotTo(HaveOccurred())
					Expect(dataPVC).NotTo(BeNil())
					Expect(dataPVC.Name).NotTo(Equal(sPVC.Name))
					// It's owned by the CR
					Expect(dataPVC.OwnerReferences).NotTo(BeEmpty())
					// It will be cleaned up at the end of the transfer
					Expect(dataPVC.Labels).To(HaveKey("volsync.backube/cleanup"))
					// It should have datasource which is a snapshot
					Expect(dataPVC.Spec.DataSource.Name).To(Equal(snapshot.Name))
					Expect(dataPVC.Spec.DataSource.Kind).To(Equal("VolumeSnapshot"))
				})

				//nolint:dupl
				When("the use-copy-trigger annotation exists on the source (data) PVC", func() {
					BeforeEach(func() {
						sPVC.Annotations = map[string]string{
							volsyncv1alpha1.UseCopyTriggerAnnotation: "", // Any value is ok
						}
						Expect(k8sClient.Update(ctx, sPVC)).To(Succeed())
					})
					JustBeforeEach(func() {
						dataPVC, err := mover.ensureSourcePVC(ctx)
						Expect(err).NotTo(HaveOccurred())
						// VolSync should not create the snap or pvc-from-snap yet (Waiting on user-supplied copy-trigger)
						Expect(dataPVC).To(BeNil())

						snapshots := &snapv1.VolumeSnapshotList{}
						Expect(k8sClient.List(ctx, snapshots, client.InNamespace(rs.Namespace))).To(Succeed())
						Expect(snapshots.Items).To(BeEmpty())

						// re-load sPVC to see that volsync has added latest-copy-trigger annotation
						// k8sClient is direct in this test, so no need for Eventually()
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())
						latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
						Expect(ok).To(BeTrue())
						Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueWaitingForTrigger))

						// Also should have a waiting-since timestamp annotation
						waitingSince, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation]
						Expect(ok).To(BeTrue())

						waitingSinceTime, err := time.Parse(time.RFC3339, waitingSince)
						Expect(err).NotTo(HaveOccurred())
						Expect(waitingSinceTime.Before(time.Now().Add(1 * time.Second))).To(BeTrue())
					})
					It("Should wait before creating the snapshot and set latest-copy-status to WaitingForTrigger", func() {
						// Tests are in JustBeforeEach above
						// Let's also confirm that no latest-status-trigger has been set yet
						_, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
						Expect(ok).To(BeFalse())
					})
					When("The trigger is not updated in > 10 mins", func() {
						JustBeforeEach(func() {
							// Fake out long waiting time by manually setting the latest-copy-waiting-since to an old value
							oldTime := time.Now().Add(-15 * time.Minute) // Subtract 15 mins
							sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation] = oldTime.UTC().Format(time.RFC3339)
							Expect(k8sClient.Update(ctx, sPVC)).To(Succeed())

							// Now run another ensureSourcePVC/reconcile
							dataPVC, err := mover.ensureSourcePVC(ctx)
							Expect(err).NotTo(HaveOccurred())
							Expect(dataPVC).To(BeNil())
							// Err is not returned
							// However the latestMoverStatus should be updated to show the error
						})
						It("should update latestMoverStatus with an error", func() {
							Expect(mover.latestMoverStatus).NotTo(BeNil())
							Expect(mover.latestMoverStatus.Result).To(Equal(volsyncv1alpha1.MoverResultFailed))
							Expect(mover.latestMoverStatus.Logs).To(ContainSubstring("Timed out waiting for copy-trigger"))
						})
					})
					When("The user triggers the snapshot to proceed via copy-trigger annotation", func() {
						var firstSyncDataPVC *corev1.PersistentVolumeClaim
						var firstSyncSnapshot *snapv1.VolumeSnapshot
						JustBeforeEach(func() {
							// set a copy-trigger annotation
							sPVC.Annotations[volsyncv1alpha1.CopyTriggerAnnotation] = "first-t"
							Expect(k8sClient.Update(ctx, sPVC)).To(Succeed())

							// Now run another ensureSourcePVC/reconcile
							var err error
							firstSyncDataPVC, err = mover.ensureSourcePVC(ctx)
							Expect(err).NotTo(HaveOccurred())
							Expect(firstSyncDataPVC).To(BeNil()) // Will not create the PVC as snapshot isn't ready yet

							// Snapshot however should have been created
							snapshots := &snapv1.VolumeSnapshotList{}
							Expect(k8sClient.List(ctx, snapshots, client.InNamespace(rs.Namespace))).To(Succeed())
							Expect(snapshots.Items).To(HaveLen(1))

							firstSyncSnapshot = &snapshots.Items[0]

							Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())
							latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
							Expect(ok).To(BeTrue())
							Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueInProgress))

							// waiting-since timestamp annotation should now be removed
							_, ok = sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation]
							Expect(ok).To(BeFalse())
						})
						It("Should proceed with the snapshot and update latest-copy-status accordingly", func() {
							// Tests are in JustBeforeEach above
							// Let's also confirm that no latest-status-trigger has been set yet
							// since the clone has not gone into ClaimBound state
							_, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
							Expect(ok).To(BeFalse())
						})
						When("The snapshot gets boundVolumeSnapshotContentName (Snapshot is ready)", func() {
							JustBeforeEach(func() {
								// update the volumesnapshot to set BoundVolumeSnapshotContentName
								foo := "dummysourcesnapshot"
								firstSyncSnapshot.Status = &snapv1.VolumeSnapshotStatus{
									BoundVolumeSnapshotContentName: &foo,
								}
								Expect(k8sClient.Status().Update(ctx, firstSyncSnapshot)).To(Succeed())

								// Now run another ensureSourcePVC/reconcile
								var err error
								firstSyncDataPVC, err = mover.ensureSourcePVC(ctx)
								Expect(err).NotTo(HaveOccurred())
								Expect(firstSyncDataPVC).NotTo(BeNil())

								// re-load sourcePVC to see annotation updates
								Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())

								latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
								Expect(ok).To(BeTrue())
								Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueCompleted))

								latestCopyTrigger, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
								Expect(ok).To(BeTrue())
								Expect(latestCopyTrigger).To(Equal("first-t"))
							})
							It("Should update the latest-copy-trigger and status annotations", func() {
								// See checks in JustBeforeEach
								latestCopyTrigger := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
								userCopyTrigger := sPVC.Annotations[volsyncv1alpha1.CopyTriggerAnnotation]
								Expect(latestCopyTrigger).To(Equal(userCopyTrigger))
							})
							When("Another snapshot needs to be created (another sync)", func() {
								JustBeforeEach(func() {
									// remove the pvc-from-snap and snapshot to simulate sync done, need to create for
									// the next sync
									Expect(k8sClient.Delete(ctx, firstSyncDataPVC)).To(Succeed())

									// Make sure the PVC is actually deleted or we will not be
									// able to simulate a new sync (new clone required)
									dataPVCReloaded := &corev1.PersistentVolumeClaim{}
									err := k8sClient.Get(ctx, client.ObjectKeyFromObject(firstSyncDataPVC), dataPVCReloaded)
									if err != nil {
										Expect(kerrors.IsNotFound(err)).To(BeTrue())
									} else {
										// pvc from snap still exists - clear out finalizers to let it delete
										dataPVCReloaded.Finalizers = []string{}
										Expect(k8sClient.Update(ctx, dataPVCReloaded)).To(Succeed())
									}
									Eventually(func() bool {
										// Re-load until it is not found anymore
										err = k8sClient.Get(ctx, client.ObjectKeyFromObject(dataPVCReloaded), dataPVCReloaded)
										return err != nil && kerrors.IsNotFound(err)
									}, timeout, interval).Should(BeTrue())

									// Now remove the snapshot too
									Expect(k8sClient.Delete(ctx, firstSyncSnapshot)).To(Succeed())
									snapshotReloaded := &snapv1.VolumeSnapshot{}
									err = k8sClient.Get(ctx, client.ObjectKeyFromObject(firstSyncSnapshot), snapshotReloaded)
									Expect(err).To(HaveOccurred())
									Expect(kerrors.IsNotFound(err)).To(BeTrue())

									// Now run another ensureSourcePVC/reconcile
									dataPVCSnap2, err := mover.ensureSourcePVC(ctx)
									Expect(err).NotTo(HaveOccurred())
									Expect(dataPVCSnap2).To(BeNil())

									// No new snap should be created yet since we're waiting on the copy-trigger
									snapshots := &snapv1.VolumeSnapshotList{}
									Expect(k8sClient.List(ctx, snapshots, client.InNamespace(rs.Namespace))).To(Succeed())
									Expect(snapshots.Items).To(BeEmpty())

									// re-load sPVC to see that volsync has added latest-copy-trigger annotation
									// k8sClient is direct in this test, so no need for Eventually()
									Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())
									latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
									Expect(ok).To(BeTrue())
									Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueWaitingForTrigger))

									// Also should have a waiting-since timestamp annotation
									waitingSince, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation]
									Expect(ok).To(BeTrue())

									waitingSinceTime, err := time.Parse(time.RFC3339, waitingSince)
									Expect(err).NotTo(HaveOccurred())
									Expect(waitingSinceTime.Before(time.Now().Add(1 * time.Second))).To(BeTrue())
								})
								It("Should again wait for the copy-trigger to be updated to a new value", func() {
									// the latestcopytrigger should still be from the previous sync
									latestCopyTrigger, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
									Expect(ok).To(BeTrue())
									Expect(latestCopyTrigger).To(Equal("first-t"))
								})
								When("The user updates the copy-trigger to a new value", func() {
									var secondDataPVC *corev1.PersistentVolumeClaim
									var secondSyncSnapshot *snapv1.VolumeSnapshot

									JustBeforeEach(func() {
										// update the copy-trigger annotation
										sPVC.Annotations[volsyncv1alpha1.CopyTriggerAnnotation] = "second-t"
										Expect(k8sClient.Update(ctx, sPVC)).To(Succeed())

										// Now run another ensureSourcePVC/reconcile
										var err error
										secondDataPVC, err = mover.ensureSourcePVC(ctx)
										Expect(err).NotTo(HaveOccurred())
										Expect(secondDataPVC).To(BeNil()) // No PVC should exists yet since snap is not ready

										// Snapshot however should have been created
										snapshots := &snapv1.VolumeSnapshotList{}
										Expect(k8sClient.List(ctx, snapshots, client.InNamespace(rs.Namespace))).To(Succeed())
										Expect(snapshots.Items).To(HaveLen(1))

										secondSyncSnapshot = &snapshots.Items[0]

										Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())
										latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
										Expect(ok).To(BeTrue())
										Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueInProgress))

										// waiting-since timestamp annotation should now be removed
										_, ok = sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerWaitingSinceAnnotation]
										Expect(ok).To(BeFalse())
									})
									It("Should proceed with the snap and update latest-copy-status accordingly", func() {
										// Tests are in JustBeforeEach above
										// Let's also confirm that latest-status-trigger still has the previous trigger
										latestCopyTrigger, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
										Expect(ok).To(BeTrue())
										Expect(latestCopyTrigger).To(Equal("first-t"))
									})
									When("The snapshot gets boundVolumeSnapshotContentName (Snapshot is ready)", func() {
										JustBeforeEach(func() {
											// update the volumesnapshot to set BoundVolumeSnapshotContentName
											foo := "dummysourcesnapshot2"
											secondSyncSnapshot.Status = &snapv1.VolumeSnapshotStatus{
												BoundVolumeSnapshotContentName: &foo,
											}
											Expect(k8sClient.Status().Update(ctx, secondSyncSnapshot)).To(Succeed())

											// Now run another ensureSourcePVC/reconcile
											var err error
											secondDataPVC, err = mover.ensureSourcePVC(ctx)
											Expect(err).NotTo(HaveOccurred())
											Expect(secondDataPVC).NotTo(BeNil())

											// re-load sourcePVC to see annotation updates
											Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sPVC), sPVC)).To(Succeed())

											latestCopyStatus, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyStatusAnnotation]
											Expect(ok).To(BeTrue())
											Expect(latestCopyStatus).To(Equal(volsyncv1alpha1.LatestCopyStatusValueCompleted))

											latestCopyTrigger, ok := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
											Expect(ok).To(BeTrue())
											Expect(latestCopyTrigger).To(Equal("second-t"))
										})
										It("Should update the latest-copy-trigger and status annotations", func() {
											// See checks in JustBeforeEach
											latestCopyTrigger := sPVC.Annotations[volsyncv1alpha1.LatestCopyTriggerAnnotation]
											userCopyTrigger := sPVC.Annotations[volsyncv1alpha1.CopyTriggerAnnotation]
											Expect(latestCopyTrigger).To(Equal(userCopyTrigger))
										})
									})
								})
							})
						})
					})
				})
			})
		})

		//nolint:dupl
		Context("Service and address are handled properly", func() {
			JustBeforeEach(func() {
				// No service should be created regardless here as this is the replicationsource
				// enasureServiecAndPublishAddress should return true,nil immediately
				result, err := mover.ensureServiceAndPublishAddress(ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(BeTrue())

				svc := &corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "volsync-rsync-tls-src-" + rs.Name,
						Namespace: rs.Namespace,
					},
				}
				// No service should be created
				Expect(kerrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(svc), svc))).To(BeTrue())
			})

			When("when a remote address is specified", func() {
				remoteAddr := "testing.remote.host.com"
				BeforeEach(func() {
					rs.Spec.RsyncTLS = &volsyncv1alpha1.ReplicationSourceRsyncTLSSpec{
						ReplicationSourceVolumeOptions: volsyncv1alpha1.ReplicationSourceVolumeOptions{
							CopyMethod: volsyncv1alpha1.CopyMethodClone,
						},
						Address: &remoteAddr,
					}
				})
				It("No Service is created", func() {
					// Actual tests for svc not created are in the outer JustBeforeEach
				})
			})
			When("When a remote address is not supplied", func() {
				BeforeEach(func() {
					rs.Spec.RsyncTLS = &volsyncv1alpha1.ReplicationSourceRsyncTLSSpec{
						ReplicationSourceVolumeOptions: volsyncv1alpha1.ReplicationSourceVolumeOptions{
							CopyMethod: volsyncv1alpha1.CopyMethodClone,
						},
					}
				})
				It("No Service is created since this is the source", func() {
					// Actual tests for svc not created are in the outer JustBeforeEach
				})
			})
		})

		//nolint:dupl
		Context("TLS key is handled properly", func() {
			When("TLS key secret is not specified", func() {
				BeforeEach(func() {
					rs.Spec.RsyncTLS = &volsyncv1alpha1.ReplicationSourceRsyncTLSSpec{}
				})
				It("Generates a key automatically", func() {
					var keyName *string
					var err error
					// Call ensureSecrets in eventually as it needs to be called multiple times
					// to create each secret (then expects to be reconciled again to verify)
					Eventually(func() *string {
						keyName, err = mover.ensureSecrets(ctx)
						if err != nil {
							return nil
						}
						return keyName
					}, maxWait, interval).Should(Not(BeNil()))
					Expect(err).ToNot(HaveOccurred())
					Expect(keyName).ToNot(BeNil())

					// Check the correct secret is put in the status (i.e. dest secret for replication source)
					Expect(*rs.Status.RsyncTLS.KeySecret).To(Equal(*keyName))

					// Check exported secret from status
					secret1 := &corev1.Secret{}
					Expect(k8sClient.Get(ctx, types.NamespacedName{Name: *rs.Status.RsyncTLS.KeySecret,
						Namespace: rs.Namespace}, secret1)).To(Succeed())
					Expect(secret1.Data).To(HaveKey("psk.txt"))
					Expect(ownerMatches(secret1, rs.GetName(), true)).To(BeTrue())
				})
			})

			//nolint:dupl
			When("TLS key secret is provided", func() {
				When("provided secret exists with proper fields", func() {
					var secret *corev1.Secret
					BeforeEach(func() {
						secret = &corev1.Secret{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-source-keys",
								Namespace: rs.Namespace,
							},
							StringData: map[string]string{
								"psk.txt": "1:00000000000000000000000000000000",
							},
						}
						Expect(k8sClient.Create(ctx, secret)).To(Succeed())
						rs.Spec.RsyncTLS.KeySecret = &secret.Name // Set key in the spec
					})
					It("Mover should successfully ensureSecrets", func() {
						keyName, err := mover.ensureSecrets(ctx)
						Expect(err).NotTo(HaveOccurred())
						Expect(keyName).NotTo(BeNil())
						Expect(*keyName).To(Equal(secret.GetName()))
					})
				})
				When("When provided secret exists but missing fields", func() {
					var secret *corev1.Secret
					BeforeEach(func() {
						secret = &corev1.Secret{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-source-keys-bad",
								Namespace: rs.Namespace,
							},
							StringData: map[string]string{
								// Missing "psk.txt" key
								"foo": "bar",
							},
						}
						Expect(k8sClient.Create(ctx, secret)).To(Succeed())
						rs.Spec.RsyncTLS.KeySecret = &secret.Name // Set key in the spec
					})
					It("Mover should fail to ensureSecrets", func() {
						keyName, err := mover.ensureSecrets(ctx)
						Expect(err).To(HaveOccurred())
						Expect(keyName).To(BeNil())
						Expect(err.Error()).To(ContainSubstring("missing field"))
						Expect(err.Error()).To(ContainSubstring("psk.txt"))
					})
				})
				When("provided secret does not exist", func() {
					secretName := "doesnotexist"
					BeforeEach(func() {
						rs.Spec.RsyncTLS.KeySecret = &secretName
					})
					It("Mover should fail to ensureSecrets", func() {
						keyName, err := mover.ensureSecrets(ctx)
						Expect(err).To(HaveOccurred())
						Expect(keyName).To(BeNil())
						Expect(err.Error()).To(ContainSubstring("not found"))
					})
				})
			})
		})

		//nolint:dupl
		Context("ServiceAccount, Role, RoleBinding are handled properly", func() {
			When("Mover is running privileged", func() {
				It("Should create a service account with role that allows access to the scc", func() {
					sa, err := mover.saHandler.Reconcile(ctx, logger)
					Expect(err).ToNot(HaveOccurred())
					Expect(sa).ToNot(BeNil())

					validateSaRoleAndRoleBinding(sa, ns.GetName(), true /* privileged */)
				})
			})

			When("Mover is unprivileged", func() {
				It("Should create a service account with role and role binding (no scc access needed)", func() {
					// Instantiate a separate rclone mover for this tests using unprivileged
					m, err := commonBuilderForTestSuite.FromSource(k8sClient, logger, &events.FakeRecorder{}, rs,
						false /* unprivileged */)
					Expect(err).NotTo(HaveOccurred())
					Expect(m).NotTo(BeNil())
					unprivMover, _ := m.(*Mover)
					Expect(unprivMover).NotTo(BeNil())

					var sa *corev1.ServiceAccount
					Eventually(func() bool {
						sa, err = unprivMover.saHandler.Reconcile(ctx, logger)
						return sa != nil && err == nil
					}, timeout, interval).Should(BeTrue())
					Expect(err).ToNot(HaveOccurred())

					validateSaRoleAndRoleBinding(sa, ns.GetName(), false /* unprivileged */)
				})
			})

			When("A user supplied moverServiceAccount is set in the spec", func() {
				userSuppliedMoverSvcAccount := "cust-svc-acct"
				BeforeEach(func() {
					// Update rsSpec to set our own svc account
					rs.Spec.RsyncTLS.MoverServiceAccount = &userSuppliedMoverSvcAccount
				})

				When("The mover service account does not exist", func() {
					It("The saHandler should fail to reconcile", func() {
						sa, err := mover.saHandler.Reconcile(ctx, logger)
						Expect(sa).To(BeNil())
						Expect(err).To(HaveOccurred())
						Expect(err).To(HaveOccurred())
					})
				})

				When("The mover service account exists", func() {
					BeforeEach(func() {
						// Create the svc account
						userSvcAccount := &corev1.ServiceAccount{
							ObjectMeta: metav1.ObjectMeta{
								Name:      userSuppliedMoverSvcAccount,
								Namespace: ns.Name,
							},
						}
						Expect(k8sClient.Create(ctx, userSvcAccount)).To(Succeed())
					})
					It("Should use the supplied service account", func() {
						sa, err := mover.saHandler.Reconcile(ctx, logger)
						Expect(err).ToNot(HaveOccurred())
						Expect(sa.GetName()).To(Equal(userSuppliedMoverSvcAccount))
					})
				})
			})
		})

		Context("Mover Job is handled properly", func() {
			var jobName string
			var sa *corev1.ServiceAccount
			var tlsKeySecret *corev1.Secret
			var job *batchv1.Job
			var sBlockPVC *corev1.PersistentVolumeClaim
			BeforeEach(func() {
				// hardcoded since we don't get access unless the job is
				// completed
				jobName = "volsync-rsync-tls-src-" + rs.Name

				sa = &corev1.ServiceAccount{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "thesa",
						Namespace: ns.Name,
					},
				}
				tlsKeySecret = &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "testkeys",
						Namespace: rs.Namespace,
					},
					StringData: map[string]string{
						"psk.txt": "1:00000000000000000000000000000000",
					},
				}
			})
			JustBeforeEach(func() {
				blockVolumeMode := corev1.PersistentVolumeBlock
				sc := "spvcsc"
				sBlockPVC = &corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "blocks",
						Namespace: ns.Name,
					},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{
							corev1.ReadWriteOnce,
						},
						VolumeMode: &blockVolumeMode,
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{
								"storage": resource.MustParse("7Gi"),
							},
						},
						StorageClassName: &sc,
					},
				}
				Expect(k8sClient.Create(ctx, sBlockPVC)).To(Succeed())
				Expect(k8sClient.Create(ctx, sa)).To(Succeed())
				Expect(k8sClient.Create(ctx, tlsKeySecret)).To(Succeed())
			})
			When("it's the initial sync", func() {
				It("should have the command defined properly", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(job.Spec.Template.Spec.Containers).To(HaveLen(1))
					Expect(job.Spec.Template.Spec.Containers[0].Command).To(Equal(
						[]string{"/bin/bash", "-c", "/mover-rsync-tls/client.sh"}))
				})

				It("should use the specified container image", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(job.Spec.Template.Spec.Containers).ToNot(BeEmpty())
					Expect(job.Spec.Template.Spec.Containers[0].Image).To(Equal(defaultRsyncTLSContainerImage))
				})

				It("should use the specified service account", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(job.Spec.Template.Spec.ServiceAccountName).To(Equal(sa.Name))
				})

				When("The ReplicationSource CR name is very long", func() {
					BeforeEach(func() {
						rs.Name = "very-long-name-will-cause-job-name-to-be-evenlongerthan63chars"
					})

					It("The job name should be shortened appropriately (should handle long CR names)", func() {
						j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
						Expect(e).NotTo(HaveOccurred())
						Expect(j).To(BeNil()) // hasn't completed

						jobs := &batchv1.JobList{}
						Expect(k8sClient.List(ctx, jobs, client.InNamespace(rs.Namespace))).To(Succeed())
						Expect(jobs.Items).To(HaveLen(1))
						moverJob := jobs.Items[0]

						// Reload the replicationsource to see that it got updated
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(rs), rs)).To(Succeed())

						Expect(moverJob.GetName()).To(ContainSubstring(utils.GetHashedName(rs.GetName())))
						// Make sure our shortened name is actually short enough
						Expect(len(moverJob.GetName())).ToNot(BeNumerically(">", 63))
					})
				})

				getSPVC := func() *corev1.PersistentVolumeClaim {
					return sPVC
				}

				getBlockPVC := func() *corev1.PersistentVolumeClaim {
					return sBlockPVC
				}

				It("Should have correct volume mounts", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

					c := job.Spec.Template.Spec.Containers[0]
					// Validate job volume mounts
					Expect(c.VolumeMounts).To(HaveLen(3))
					foundDataVolumeMount := false
					foundTLSSecretVolumeMount := false
					foundTmpMount := false
					for _, volMount := range c.VolumeMounts {
						switch volMount.Name {
						case dataVolumeName:
							foundDataVolumeMount = true
							Expect(volMount.MountPath).To(Equal(mountPath))
						case "keys":
							foundTLSSecretVolumeMount = true
							Expect(volMount.MountPath).To(Equal("/keys"))
						case "tempdir":
							foundTmpMount = true
							Expect(volMount.MountPath).To(Equal("/tmp"))
						}
					}
					Expect(foundDataVolumeMount).To(BeTrue())
					Expect(foundTLSSecretVolumeMount).To(BeTrue())
					Expect(foundTmpMount).To(BeTrue())
				})

				DescribeTable("Should have correct volumes", func(getPVC func() *corev1.PersistentVolumeClaim) {
					pvc := getPVC()
					Expect(pvc).ToNot(BeNil())
					j, e := mover.ensureJob(ctx, pvc, sa, tlsKeySecret.GetName()) // Using pvc as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

					volumes := job.Spec.Template.Spec.Volumes
					Expect(volumes).To(HaveLen(3))
					foundDataVolume := false
					foundTLSSecretVolume := false
					foundTmpVolume := false
					for _, vol := range volumes {
						switch vol.Name {
						case dataVolumeName:
							foundDataVolume = true
							Expect(vol.VolumeSource.PersistentVolumeClaim).ToNot(BeNil())
							Expect(vol.VolumeSource.PersistentVolumeClaim.ClaimName).To(Equal(pvc.GetName()))
							Expect(vol.VolumeSource.PersistentVolumeClaim.ReadOnly).To(BeFalse())
						case "keys":
							foundTLSSecretVolume = true
							Expect(vol.VolumeSource.Secret).ToNot(BeNil())
							Expect(vol.VolumeSource.Secret.SecretName).To(Equal(tlsKeySecret.GetName()))
						case "tempdir":
							foundTmpVolume = true
							Expect(vol.VolumeSource.EmptyDir).ToNot(BeNil())
						}
					}
					Expect(foundDataVolume).To(BeTrue())
					Expect(foundTLSSecretVolume).To(BeTrue())
					Expect(foundTmpVolume).To(BeTrue())
				},
					Entry("Filesystem volume", getSPVC),
					Entry("Block volume", getBlockPVC),
				)

				When("The source PVC has volumeMode: block", func() {
					It("Should have correct volume mounts, and device mount", func() {
						j, e := mover.ensureJob(ctx, sBlockPVC, sa, tlsKeySecret.GetName()) // Using sBlockPVC as dataPVC (i.e. direct)
						Expect(e).NotTo(HaveOccurred())
						Expect(j).To(BeNil()) // hasn't completed
						nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
						job = &batchv1.Job{}
						Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

						c := job.Spec.Template.Spec.Containers[0]
						// Validate job volume mounts
						Expect(c.VolumeMounts).To(HaveLen(2))
						foundDataVolumeMount := false
						foundTLSSecretVolumeMount := false
						foundTmpMount := false
						for _, volMount := range c.VolumeMounts {
							switch volMount.Name {
							case dataVolumeName:
								foundDataVolumeMount = true
								Expect(volMount.MountPath).To(Equal(mountPath))
							case "keys":
								foundTLSSecretVolumeMount = true
								Expect(volMount.MountPath).To(Equal("/keys"))
							case "tempdir":
								foundTmpMount = true
								Expect(volMount.MountPath).To(Equal("/tmp"))
							}
						}
						Expect(foundDataVolumeMount).To(BeFalse())
						Expect(foundTLSSecretVolumeMount).To(BeTrue())
						Expect(foundTmpMount).To(BeTrue())

						Expect(c.VolumeDevices).To(HaveLen(1))
						foundDataVolumeDevice := false
						for _, volDevice := range c.VolumeDevices {
							if volDevice.Name == dataVolumeName {
								foundDataVolumeDevice = true
								Expect(volDevice.DevicePath).To(Equal("/dev/block"))
							}
						}
						Expect(foundDataVolumeDevice).To(BeTrue())
					})
				})

				When("The source PVC is ROX", func() {
					var roxPVC *corev1.PersistentVolumeClaim
					BeforeEach(func() {
						// Create a ROX PVC to use as the src
						roxScName := "test-rox-storageclass"
						roxPVC = &corev1.PersistentVolumeClaim{
							ObjectMeta: metav1.ObjectMeta{
								GenerateName: "test-rox-pvc-",
								Namespace:    ns.Name,
							},
							Spec: corev1.PersistentVolumeClaimSpec{
								StorageClassName: &roxScName,
								AccessModes: []corev1.PersistentVolumeAccessMode{
									corev1.ReadOnlyMany,
								},
								Resources: corev1.VolumeResourceRequirements{
									Requests: corev1.ResourceList{
										"storage": resource.MustParse("1Gi"),
									},
								},
							},
						}
						Expect(k8sClient.Create(ctx, roxPVC)).To(Succeed())
					})
					It("Mover job should mount the PVC as read-only", func() {
						j, e := mover.ensureJob(ctx, roxPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
						Expect(e).NotTo(HaveOccurred())
						Expect(j).To(BeNil()) // hasn't completed
						nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
						job = &batchv1.Job{}
						Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

						foundDataVolume := false
						for _, vol := range job.Spec.Template.Spec.Volumes {
							if vol.Name == dataVolumeName {
								foundDataVolume = true
								Expect(vol.VolumeSource.PersistentVolumeClaim).ToNot(BeNil())
								Expect(vol.VolumeSource.PersistentVolumeClaim.ClaimName).To(Equal(roxPVC.GetName()))
								// The volumes should be mounted read-only
								Expect(vol.VolumeSource.PersistentVolumeClaim.ReadOnly).To(BeTrue())
							}
						}
						Expect(foundDataVolume).To(BeTrue())
					})
				})

				It("Should have correct labels", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

					// It should be marked for cleaned up
					Expect(job.Labels).To(HaveKey("volsync.backube/cleanup"))
					// Mover Pods should carry the same label for cleanup verification
					Expect(job.Spec.Template.Labels).To(HaveKey("volsync.backube/cleanup"))
				})

				It("Should not have container resourceRequirements set by default", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

					Expect(job.Spec.Template.Spec.Containers).To(HaveLen(1))
					// ResourceRequirements should be the empty/default value
					Expect(job.Spec.Template.Spec.Containers[0].Resources).To(Equal(corev1.ResourceRequirements{}))
				})
				When("moverResources (resource requirements) are provided", func() {
					BeforeEach(func() {
						rs.Spec.RsyncTLS.MoverResources = &corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("50m"),
								corev1.ResourceMemory: resource.MustParse("128Mi"),
							},
						}
					})
					It("Should use them in the mover job container", func() {
						j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
						Expect(e).NotTo(HaveOccurred())
						Expect(j).To(BeNil()) // hasn't completed
						nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
						job = &batchv1.Job{}
						Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

						Expect(job.Spec.Template.Spec.Containers).To(HaveLen(1))
						// ResourceRequirements should be set
						resourceReqs := job.Spec.Template.Spec.Containers[0].Resources
						Expect(resourceReqs.Limits).To(BeNil()) // No limits were set
						Expect(resourceReqs.Requests).NotTo(BeNil())

						cpuRequest := resourceReqs.Requests[corev1.ResourceCPU]
						Expect(cpuRequest).NotTo(BeNil())
						Expect(cpuRequest).To(Equal(resource.MustParse("50m")))
						memRequest := resourceReqs.Requests[corev1.ResourceMemory]
						Expect(memRequest).NotTo(BeNil())
						Expect(memRequest).To(Equal(resource.MustParse("128Mi")))
					})
				})

				When("moverVolumes are provided", func() {
					BeforeEach(func() {
						rs.Spec.RsyncTLS.MoverVolumes = []volsyncv1alpha1.MoverVolume{
							{
								MountPath: "addl-pvc",
								VolumeSource: volsyncv1alpha1.MoverVolumeSource{
									PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
										ClaimName: "my-extra-pvc",
									},
								},
							},
						}
						// Pre-create the PVC to use as a moverVolume
						moverVolPVC := &corev1.PersistentVolumeClaim{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "my-extra-pvc",
								Namespace: ns.GetName(),
							},
							Spec: corev1.PersistentVolumeClaimSpec{
								AccessModes: []corev1.PersistentVolumeAccessMode{
									corev1.ReadWriteOnce,
								},
								Resources: corev1.VolumeResourceRequirements{
									Requests: corev1.ResourceList{
										corev1.ResourceStorage: resource.MustParse("1Gi"),
									},
								},
							},
						}
						Expect(k8sClient.Create(ctx, moverVolPVC)).To(Succeed())
					})
					It("should mount the pvc in the container", func() {
						j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
						Expect(e).NotTo(HaveOccurred())
						Expect(j).To(BeNil()) // hasn't completed
						nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
						job = &batchv1.Job{}
						Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

						// Check that the PVC volume is added to the job
						var volName string
						for _, v := range job.Spec.Template.Spec.Volumes {
							if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == "my-extra-pvc" {
								volName = v.Name
							}
						}
						Expect(volName).To(Equal("u-addl-pvc"))

						// Check that PVC is mounted to container
						var mountPath string
						for _, v := range job.Spec.Template.Spec.Containers[0].VolumeMounts {
							if v.Name == "u-addl-pvc" {
								mountPath = v.MountPath
							}
						}
						Expect(mountPath).To(Equal("/mnt/addl-pvc"))
					})
				})

				It("should support pausing", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(*job.Spec.Parallelism).To(Equal(int32(1)))

					mover.paused = true
					j, e = mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(*job.Spec.Parallelism).To(Equal(int32(0)))

					mover.paused = false
					j, e = mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(*job.Spec.Parallelism).To(Equal(int32(1)))
				})
			})

			When("initial sync and address is specified in rsync spec", func() {
				var address string
				BeforeEach(func() {
					// Set an address in the spec but no port
					address = "testserver.mydomain"
					rs.Spec.RsyncTLS.Address = &address
				})
				It("should have the correct env vars when address is set in spec", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

					// Validate job env vars
					env := job.Spec.Template.Spec.Containers[0].Env
					validateEnvVar(env, "DESTINATION_ADDRESS", address)
				})
			})

			When("initial sync and address and port are specified in rsync spec", func() {
				var address string
				var port int32
				BeforeEach(func() {
					// Set an address in the spec but no port
					address = "testserver.mydomain"
					rs.Spec.RsyncTLS.Address = &address

					port = 4567
					rs.Spec.RsyncTLS.Port = &port
				})
				It("should have the correct env vars when address is set in spec", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

					// Validate job env vars
					env := job.Spec.Template.Spec.Containers[0].Env
					validateEnvVar(env, "DESTINATION_ADDRESS", address)
					validateEnvVar(env, "DESTINATION_PORT", strconv.Itoa(int(port)))
				})
			})

			When("Doing a sync when the job already exists", func() {
				JustBeforeEach(func() {
					mover.containerImage = "my-rsync-mover-image"

					// Initial job creation
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed

					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

					Expect(job.Spec.Template.Spec.Containers[0].Image).To(Equal(mover.containerImage))
				})

				It("Should recreate the job if job.spec.template needs modification", func() {
					myUpdatedImage := "somenew-rsync-mover:latest"

					// change to simulate mover image being updated
					mover.containerImage = myUpdatedImage

					// Mover should get immutable err for updating the image and then delete the job
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).To(HaveOccurred())
					Expect(j).To(BeNil())

					// Make sure job has been deleted
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(kerrors.IsNotFound(k8sClient.Get(ctx, nsn, job))).To(BeTrue())

					// Run ensureJob again as the reconciler would do - should recreate the job
					j, e = mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // job hasn't completed

					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(job.Spec.Template.Spec.Containers[0].Image).To(Equal(myUpdatedImage))
				})
			})

			When("the job has failed", func() {
				It("should be restarted", func() {
					j, e := mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())

					// Set the job status to have failed backofflimit times
					job.Status.Failed = *job.Spec.BackoffLimit
					terminating := int32(1)
					job.Status.Terminating = &terminating
					job.Status.Succeeded = 1
					Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())

					// Wait for terminating Pods even when success and backoff are both reported.
					j, e = mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil())
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(*job.Status.Terminating).To(Equal(int32(1)))
					Expect(job.Status.Succeeded).To(Equal(int32(1)))
					Expect(job.Status.Failed).To(Equal(*job.Spec.BackoffLimit))

					terminating = 0
					job.Status.Terminating = &terminating
					Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())
					j, e = mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil())
					// Job should be deleted
					Expect(kerrors.IsNotFound(k8sClient.Get(ctx, nsn, job))).To(BeTrue())

					// Reconcile again, job should get recreated on next call to ensureJob
					j, e = mover.ensureJob(ctx, sPVC, sa, tlsKeySecret.GetName()) // Using sPVC as dataPVC (i.e. direct)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // will return nil since job is not completed

					// Job should now be recreated
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(job.Status.Failed).Should(Equal(int32(0)))
				})
			})
		})
	})
})

var _ = Describe("Rsync as a destination", func() {
	var ns *corev1.Namespace
	logger := zap.New(zap.UseDevMode(true), zap.WriteTo(GinkgoWriter))
	var rd *volsyncv1alpha1.ReplicationDestination
	var mover *Mover
	BeforeEach(func() {
		// Create namespace for test
		ns = &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "vh-",
			},
		}
		Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		Expect(ns.Name).NotTo(BeEmpty())

		// Scaffold ReplicationDestination
		rd = &volsyncv1alpha1.ReplicationDestination{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "rd",
				Namespace: ns.Name,
			},
			Spec: volsyncv1alpha1.ReplicationDestinationSpec{
				Trigger:  &volsyncv1alpha1.ReplicationDestinationTriggerSpec{},
				RsyncTLS: &volsyncv1alpha1.ReplicationDestinationRsyncTLSSpec{},
			},
		}
	})
	JustBeforeEach(func() {
		Expect(k8sClient.Create(ctx, rd)).To(Succeed())
	})
	AfterEach(func() {
		// All resources are namespaced, so this should clean it all up
		Expect(k8sClient.Delete(ctx, ns)).To(Succeed())
	})
	When("used as destination", func() {
		JustBeforeEach(func() {
			// Controller sets status to non-nil
			rd.Status = &volsyncv1alpha1.ReplicationDestinationStatus{}

			m, err := commonBuilderForTestSuite.FromDestination(k8sClient, logger, &events.FakeRecorder{}, rd,
				true /* privileged */)
			Expect(err).ToNot(HaveOccurred())
			Expect(m).NotTo(BeNil())
			mover, _ = m.(*Mover)
			Expect(mover).NotTo(BeNil())
		})

		Context("Dest volume is handled properly", func() {
			When("no destination volume is supplied", func() {
				var destVolCap resource.Quantity
				var am corev1.PersistentVolumeAccessMode
				BeforeEach(func() {
					am = corev1.ReadWriteMany
					rd.Spec.RsyncTLS.AccessModes = []corev1.PersistentVolumeAccessMode{
						am,
					}
					destVolCap = resource.MustParse("6Gi")
					rd.Spec.RsyncTLS.Capacity = &destVolCap
				})
				It("creates a dynamic PVC", func() {
					pvc, e := mover.ensureDestinationPVC(ctx)
					Expect(e).NotTo(HaveOccurred())
					Expect(pvc).NotTo(BeNil())
					Expect(pvc.Spec.AccessModes).To(ConsistOf(am))
					Expect(*pvc.Spec.Resources.Requests.Storage()).To(Equal(destVolCap))
					// It should NOT be marked for cleaned up
					Expect(pvc.Labels).ToNot(HaveKey("volsync.backube/cleanup"))
				})

				When("cleanupPVC is set to true", func() {
					BeforeEach(func() {
						rd.Spec.RsyncTLS.CleanupTempPVC = true
					})
					It("The dynamic PVC should be marked for deletion", func() {
						pvc, e := mover.ensureDestinationPVC(ctx)
						Expect(e).NotTo(HaveOccurred())
						Expect(pvc).NotTo(BeNil())
						// Cleanup label should be set on this PVC
						Expect(pvc.Labels).To(HaveKey("volsync.backube/cleanup"))
					})
				})
			})

			createPVCSpec := func(volumeMode corev1.PersistentVolumeMode) *corev1.PersistentVolumeClaim {
				return &corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "dest", //nolint:goconst
						Namespace: ns.Name,
					},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{
							corev1.ReadWriteOnce,
						},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{
								"storage": resource.MustParse("1Gi"),
							},
						},
						VolumeMode: &volumeMode,
					},
				}
			}
			When("a destination volume is supplied", func() {
				var dPVC *corev1.PersistentVolumeClaim
				BeforeEach(func() {
					dPVC = createPVCSpec(corev1.PersistentVolumeFilesystem)
					Expect(k8sClient.Create(ctx, dPVC)).To(Succeed())
					rd.Spec.RsyncTLS.DestinationPVC = &dPVC.Name
				})
				It("is used directly", func() {
					pvc, e := mover.ensureDestinationPVC(ctx)
					Expect(e).NotTo(HaveOccurred())
					Expect(pvc).NotTo(BeNil())
					Expect(pvc.Name).To(Equal(dPVC.Name))
					// It's not owned by the CR
					Expect(pvc.OwnerReferences).To(BeEmpty())
					// It won't be cleaned up at the end of the transfer
					Expect(pvc.Labels).NotTo(HaveKey("volsync.backube/cleanup"))
				})

				// We will NOT cleanup a users destination PVC, only ones we create dynamically
				// So we should ignore the cleanupPVC setting if destinationPVC is set
				When("cleanupPVC is set to true", func() {
					BeforeEach(func() {
						rd.Spec.RsyncTLS.CleanupTempPVC = true
					})
					It("The user supplied PVC should NOT be marked for deletion", func() {
						pvc, e := mover.ensureDestinationPVC(ctx)
						Expect(e).NotTo(HaveOccurred())
						Expect(pvc).NotTo(BeNil())
						// Cleanup label should NOT be set on this PVC
						Expect(pvc.Labels).NotTo(HaveKey("volsync.backube/cleanup"))
					})
				})

			})

			When("a block destination volume is supplied", func() {
				var dPVC *corev1.PersistentVolumeClaim
				BeforeEach(func() {
					dPVC = createPVCSpec(corev1.PersistentVolumeBlock)
					Expect(k8sClient.Create(ctx, dPVC)).To(Succeed())
					rd.Spec.RsyncTLS.DestinationPVC = &dPVC.Name
				})
				It("is used directly", func() {
					pvc, e := mover.ensureDestinationPVC(ctx)
					Expect(e).NotTo(HaveOccurred())
					Expect(pvc).NotTo(BeNil())
					Expect(pvc.Name).To(Equal(dPVC.Name))
					// It's not owned by the CR
					Expect(pvc.OwnerReferences).To(BeEmpty())
					// It won't be cleaned up at the end of the transfer
					Expect(pvc.Labels).NotTo(HaveKey("volsync.backube/cleanup"))
				})
			})
		})

		Context("Service handled properly when replicationdestination name is very long", func() {
			BeforeEach(func() {
				rd.Name = "very-long-name-will-cause-job-name-to-be-evenlongerthan63chars"
			})

			It("The service name should be shortened appropriately (should handle long CR names)", func() {
				// create the svc
				result, err := mover.ensureServiceAndPublishAddress(ctx)
				Expect(err).ToNot(HaveOccurred())

				if !result {
					// This means the svc address wasn't populated immediately
					// Keep reconciling - when service has address populated it should get updated in the rs status)
					Eventually(func() bool {
						gotAddr, err := mover.ensureServiceAndPublishAddress(ctx)
						return err != nil && gotAddr
					}, maxWait, interval).Should(BeTrue())
				}

				// Find the service
				svcs := &corev1.ServiceList{}
				Expect(k8sClient.List(ctx, svcs, client.InNamespace(rd.Namespace))).To(Succeed())
				Expect(svcs.Items).To(HaveLen(1))
				rdSvc := svcs.Items[0]

				Expect(rdSvc.GetName()).To(ContainSubstring(utils.GetHashedName(rd.GetName())))
				// Make sure our shortened name is actually short enough
				Expect(len(rdSvc.GetName())).ToNot(BeNumerically(">", 63))
			})
		})

		//nolint:dupl
		Context("Service and address are handled properly", func() {
			var svc *corev1.Service
			JustBeforeEach(func() {
				// create the svc
				result, err := mover.ensureServiceAndPublishAddress(ctx)
				Expect(err).ToNot(HaveOccurred())

				// Service should now be created - check to see it's been created
				svc = &corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "volsync-rsync-tls-dst-" + rd.Name,
						Namespace: rd.Namespace,
					},
				}
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(svc), svc)).To(Succeed())

				if !result {
					// This means the svc address wasn't populated immediately
					// Keep reconciling - when service has address populated it should get updated in the rs status)
					Eventually(func() bool {
						gotAddr, err := mover.ensureServiceAndPublishAddress(ctx)
						return err != nil && gotAddr
					}, maxWait, interval).Should(BeTrue())

					// Re-Load the service
					err = k8sClient.Get(ctx, client.ObjectKeyFromObject(svc), svc)
					Expect(err).ToNot(HaveOccurred())
				}
			})

			When("spec leaves service defaults", func() {
				BeforeEach(func() {
					rd.Spec.RsyncTLS = &volsyncv1alpha1.ReplicationDestinationRsyncTLSSpec{}
				})
				It("Creates a Service for incoming connections with defaults", func() {
					Expect(*rd.Status.RsyncTLS.Address).To(Equal(svc.Spec.ClusterIP))

					// Check for default annotation VolSync adds
					defaultAnnotation, ok := svc.Annotations["service.beta.kubernetes.io/aws-load-balancer-type"]
					Expect(ok).To(BeTrue())
					Expect(defaultAnnotation).To(Equal("nlb"))

					// Doublecheck here that the rd should have nil serviceAnnotations set after re-loading
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(rd), rd)).NotTo(HaveOccurred())
					Expect(rd.Spec.RsyncTLS.ServiceAnnotations).To(BeNil())
				})
			})

			When("spec has empty serviceAnnotations", func() {
				BeforeEach(func() {
					// Empty serviceAnnnotations (i.e. {}) should be treated differently from not specifying serviceAnnotations.
					// In the empty case we want to override any annotations VolSync might set by default
					rd.Spec.RsyncTLS = &volsyncv1alpha1.ReplicationDestinationRsyncTLSSpec{
						ServiceAnnotations: &map[string]string{},
					}
				})
				It("Creates a Service for incoming connections with no volsync annotations", func() {
					Expect(*rd.Status.RsyncTLS.Address).To(Equal(svc.Spec.ClusterIP))

					Expect(svc.Annotations).To(BeEmpty())

					// Doublecheck here that the rd should have empty serviceAnnotations set after re-loading
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(rd), rd)).NotTo(HaveOccurred())
					Expect(rd.Spec.RsyncTLS.ServiceAnnotations).NotTo(BeNil())
					Expect(*rd.Spec.RsyncTLS.ServiceAnnotations).To(Equal(map[string]string{}))
				})
			})

			When("spec has serviceAnnotations", func() {
				myCustAnnotations := map[string]string{
					"custom-svc-annotation1": "apples",
					"custom-svc-annotation2": "oranges",
				}

				BeforeEach(func() {
					rd.Spec.RsyncTLS = &volsyncv1alpha1.ReplicationDestinationRsyncTLSSpec{
						ServiceAnnotations: &myCustAnnotations,
					}
				})
				It("Creates a Service for incoming connections with no volsync annotations", func() {
					Expect(*rd.Status.RsyncTLS.Address).To(Equal(svc.Spec.ClusterIP))

					Expect(svc.Annotations).To(Equal(myCustAnnotations))
				})
			})
		})

		//nolint:dupl
		Context("TLS key is handled properly", func() {
			When("key is not specified", func() {
				BeforeEach(func() {
					rd.Spec.RsyncTLS = &volsyncv1alpha1.ReplicationDestinationRsyncTLSSpec{}
				})
				It("Generates the key automatically", func() {
					var keyName *string
					var err error
					// Call ensureSecrets in eventually as it needs to be called multiple times
					// to create each secret (then expects to be reconciled again to verify)
					Eventually(func() *string {
						keyName, err = mover.ensureSecrets(ctx)
						if err != nil {
							return nil
						}
						return keyName
					}, maxWait, interval).Should(Not(BeNil()))
					Expect(err).ToNot(HaveOccurred())
					Expect(keyName).ToNot(BeNil())

					// Check the correct secret is put in the status (i.e. exported src secret for replication destination)
					Expect(*rd.Status.RsyncTLS.KeySecret).To(Equal(*keyName))

					secret := &corev1.Secret{}
					Expect(k8sClient.Get(ctx, types.NamespacedName{Name: *rd.Status.RsyncTLS.KeySecret,
						Namespace: rd.Namespace}, secret)).To(Succeed())
					Expect(secret.Data).To(HaveKey("psk.txt"))
					Expect(ownerMatches(secret, rd.GetName(), false)).To(BeTrue())
				})
			})

			//nolint:dupl
			When("the key is provided", func() {
				When("provided secret exists with proper fields", func() {
					var secret *corev1.Secret
					BeforeEach(func() {
						secret = &corev1.Secret{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-dest-key",
								Namespace: rd.Namespace,
							},
							StringData: map[string]string{
								"psk.txt": "1:00000000000000000000000000000000",
							},
						}
						Expect(k8sClient.Create(ctx, secret)).To(Succeed())
						rd.Spec.RsyncTLS.KeySecret = &secret.Name // Set key in the spec
					})
					It("should successfully ensureSecrets", func() {
						keyName, err := mover.ensureSecrets(ctx)
						Expect(err).NotTo(HaveOccurred())
						Expect(keyName).NotTo(BeNil())
						Expect(*keyName).To(Equal(secret.GetName()))
					})
				})
				When("the provided secret exists but is missing fields", func() {
					var secret *corev1.Secret
					BeforeEach(func() {
						secret = &corev1.Secret{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-dest-keys-bad",
								Namespace: rd.Namespace,
							},
							StringData: map[string]string{
								"foo": "bar",
							},
						}
						Expect(k8sClient.Create(ctx, secret)).To(Succeed())
						rd.Spec.RsyncTLS.KeySecret = &secret.Name // Set key in the spec
					})
					It("Mover should fail to ensureSecrets", func() {
						keyName, err := mover.ensureSecrets(ctx)
						Expect(err).To(HaveOccurred())
						Expect(keyName).To(BeNil())
						Expect(err.Error()).To(ContainSubstring("missing field"))
					})
				})
				When("the provided secret does not exist", func() {
					secretName := "doesnotexist"
					BeforeEach(func() {
						rd.Spec.RsyncTLS.KeySecret = &secretName
					})
					It("should fail to ensureSecrets", func() {
						keyName, err := mover.ensureSecrets(ctx)
						Expect(err).To(HaveOccurred())
						Expect(keyName).To(BeNil())
						Expect(err.Error()).To(ContainSubstring("not found"))
					})
				})
			})
		})

		//nolint:dupl
		Context("ServiceAccount, Role, RoleBinding are handled properly", func() {
			When("Mover is running privileged", func() {
				It("Should create a service account with role that allows access to the scc", func() {
					var sa *corev1.ServiceAccount
					var err error
					Eventually(func() bool {
						sa, err = mover.saHandler.Reconcile(ctx, logger)
						return sa != nil && err == nil
					}, timeout, interval).Should(BeTrue())
					Expect(err).ToNot(HaveOccurred())

					validateSaRoleAndRoleBinding(sa, ns.GetName(), true /*privileged*/)
				})
			})

			When("Mover is unprivileged", func() {
				It("Should create a service account with role and role binding (no scc access needed)", func() {
					// Instantiate a separate rclone mover for this tests using unprivileged
					m, err := commonBuilderForTestSuite.FromDestination(k8sClient, logger, &events.FakeRecorder{}, rd,
						false /* unprivileged */)
					Expect(err).NotTo(HaveOccurred())
					Expect(m).NotTo(BeNil())
					unprivMover, _ := m.(*Mover)
					Expect(unprivMover).NotTo(BeNil())

					var sa *corev1.ServiceAccount
					Eventually(func() bool {
						sa, err = unprivMover.saHandler.Reconcile(ctx, logger)
						return sa != nil && err == nil
					}, timeout, interval).Should(BeTrue())
					Expect(err).ToNot(HaveOccurred())

					validateSaRoleAndRoleBinding(sa, ns.GetName(), false /* unprivileged */)
				})
			})

			When("A user supplied moverServiceAccount is set in the spec", func() {
				userSuppliedMoverSvcAccount := "cust-svc-acct"
				BeforeEach(func() {
					// Update rsSpec to set our own svc account
					rd.Spec.RsyncTLS.MoverServiceAccount = &userSuppliedMoverSvcAccount
				})

				When("The mover service account does not exist", func() {
					It("The saHandler should fail to reconcile", func() {
						sa, err := mover.saHandler.Reconcile(ctx, logger)
						Expect(sa).To(BeNil())
						Expect(err).To(HaveOccurred())
						Expect(err).To(HaveOccurred())
					})
				})

				When("The mover service account exists", func() {
					BeforeEach(func() {
						// Create the svc account
						userSvcAccount := &corev1.ServiceAccount{
							ObjectMeta: metav1.ObjectMeta{
								Name:      userSuppliedMoverSvcAccount,
								Namespace: ns.Name,
							},
						}
						Expect(k8sClient.Create(ctx, userSvcAccount)).To(Succeed())
					})
					It("Should use the supplied service account", func() {
						sa, err := mover.saHandler.Reconcile(ctx, logger)
						Expect(err).ToNot(HaveOccurred())
						Expect(sa.GetName()).To(Equal(userSuppliedMoverSvcAccount))
					})
				})
			})
		})
		Context("Mover Job is handled properly", func() {
			var jobName string
			var dPVC *corev1.PersistentVolumeClaim
			var sa *corev1.ServiceAccount
			var job *batchv1.Job
			testKey := "secretNameHere"
			BeforeEach(func() {
				// hardcoded since we don't get access unless the job is
				// completed
				jobName = "volsync-rsync-tls-dst-" + rd.Name
				dPVC = &corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "dest",
						Namespace: ns.Name,
					},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{
							corev1.ReadWriteOnce,
						},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{
								"storage": resource.MustParse("1Gi"),
							},
						},
					},
				}
				sa = &corev1.ServiceAccount{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "thesa",
						Namespace: ns.Name,
					},
				}
			})
			JustBeforeEach(func() {
				Expect(k8sClient.Create(ctx, dPVC)).To(Succeed())
				Expect(k8sClient.Create(ctx, sa)).To(Succeed())
			})
			When("it's the initial sync", func() {
				It("should have the command defined properly", func() {
					j, e := mover.ensureJob(ctx, dPVC, sa, testKey)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil()) // hasn't completed
					nsn := types.NamespacedName{Name: jobName, Namespace: ns.Name}
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, nsn, job)).To(Succeed())
					Expect(job.Spec.Template.Spec.Containers).To(HaveLen(1))
					Expect(job.Spec.Template.Spec.Containers[0].Command).To(Equal(
						[]string{"/bin/bash", "-c", "/mover-rsync-tls/server.sh"}))
				})
				It("does not disable unmunge by default", func() {
					j, e := mover.ensureJob(ctx, dPVC, sa, testKey)
					Expect(e).NotTo(HaveOccurred())
					Expect(j).To(BeNil())
					job = &batchv1.Job{}
					Expect(k8sClient.Get(ctx, types.NamespacedName{Name: jobName, Namespace: ns.Name}, job)).To(Succeed())
					Expect(job.Spec.Template.Spec.Containers[0].Env).NotTo(
						ContainElement(HaveField("Name", "DISABLE_RSYNC_TLS_UNMUNGE")))
				})

				When("the destination has the disable-unmunge annotation", func() {
					BeforeEach(func() {
						rd.Annotations = map[string]string{volsyncv1alpha1.DisableRsyncTLSUnmungeAnnotation: ""}
					})
					It("sets the environment variable even for an empty annotation value", func() {
						j, e := mover.ensureJob(ctx, dPVC, sa, testKey)
						Expect(e).NotTo(HaveOccurred())
						Expect(j).To(BeNil())
						job = &batchv1.Job{}
						Expect(k8sClient.Get(ctx, types.NamespacedName{Name: jobName, Namespace: ns.Name}, job)).To(Succeed())
						Expect(job.Spec.Template.Spec.Containers[0].Env).To(
							ContainElement(corev1.EnvVar{Name: "DISABLE_RSYNC_TLS_UNMUNGE", Value: "1"}))
					})
					It("sets the environment variable even when the annotation value is false", func() {
						rd.Annotations[volsyncv1alpha1.DisableRsyncTLSUnmungeAnnotation] = "false"
						j, e := mover.ensureJob(ctx, dPVC, sa, testKey)
						Expect(e).NotTo(HaveOccurred())
						Expect(j).To(BeNil())
						job = &batchv1.Job{}
						Expect(k8sClient.Get(ctx, types.NamespacedName{Name: jobName, Namespace: ns.Name}, job)).To(Succeed())
						Expect(job.Spec.Template.Spec.Containers[0].Env).To(
							ContainElement(corev1.EnvVar{Name: "DISABLE_RSYNC_TLS_UNMUNGE", Value: "1"}))
					})
					It("does not set the variable for a block-volume destination", func() {
						blockMode := corev1.PersistentVolumeBlock
						dPVC.Spec.VolumeMode = &blockMode
						j, e := mover.ensureJob(ctx, dPVC, sa, testKey)
						Expect(e).NotTo(HaveOccurred())
						Expect(j).To(BeNil())
						job = &batchv1.Job{}
						Expect(k8sClient.Get(ctx, types.NamespacedName{Name: jobName, Namespace: ns.Name}, job)).To(Succeed())
						Expect(job.Spec.Template.Spec.Containers[0].Env).NotTo(
							ContainElement(HaveField("Name", "DISABLE_RSYNC_TLS_UNMUNGE")))
					})
				})
			})
		})

		Context("Cleanup is handled properly", func() {
			var dPVC *corev1.PersistentVolumeClaim
			BeforeEach(func() {
				dPVC = &corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "dest",
						Namespace: ns.Name,
					},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{
							corev1.ReadWriteOnce,
						},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{
								"storage": resource.MustParse("1Gi"),
							},
						},
					},
				}
				Expect(k8sClient.Create(ctx, dPVC)).To(Succeed())
				rd.Spec.RsyncTLS.DestinationPVC = &dPVC.Name

				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(dPVC), dPVC)).To(Succeed())
				// Update this PVC manually for the test to put the snapshot annotation on it
				if dPVC.Annotations == nil {
					dPVC.Annotations = make(map[string]string)
				}
				dPVC.Annotations["volsync.backube/snapname"] = "testisafakesnapshotannoation"
				Expect(k8sClient.Update(ctx, dPVC)).To(Succeed())

			})
			JustBeforeEach(func() {
				uid := rd.GetUID() // UID will only be here after RD is created (hence not putting in BeforeEach)
				// Create some snapshots to test cleanup snap1 will be our fake "oldImage", snap2 will be "latestImage"
				snap1 := &snapv1.VolumeSnapshot{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "mytestsnap1",
						Namespace: ns.Name,
						Labels:    map[string]string{"volsync.backube/ownedby": string(uid)},
					},
					Spec: snapv1.VolumeSnapshotSpec{
						Source: snapv1.VolumeSnapshotSource{
							PersistentVolumeClaimName: ptr.To("dummy"),
						},
					},
				}
				Expect(k8sClient.Create(ctx, snap1)).To(Succeed())
				snap2 := &snapv1.VolumeSnapshot{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "mytestsnap2",
						Namespace: ns.Name,
						Labels:    map[string]string{"volsync.backube/ownedby": string(uid)},
					},
					Spec: snapv1.VolumeSnapshotSpec{
						Source: snapv1.VolumeSnapshotSource{
							PersistentVolumeClaimName: ptr.To("dummy2"),
						},
					},
				}
				Expect(k8sClient.Create(ctx, snap2)).To(Succeed())

				snapshots := &snapv1.VolumeSnapshotList{}
				Eventually(func() int {
					_ = k8sClient.List(ctx, snapshots, client.InNamespace(rd.Namespace))
					return len(snapshots.Items)
				}, timeout, interval).Should(Equal(2))

				// Mark prev snapshot (snap1) for cleanup
				oldSnap := &corev1.TypedLocalObjectReference{
					APIGroup: &snapv1.SchemeGroupVersion.Group,
					Kind:     "VolumeSnapshot",
					Name:     snap1.Name,
				}
				latestSnap := &corev1.TypedLocalObjectReference{
					APIGroup: &snapv1.SchemeGroupVersion.Group,
					Kind:     "VolumeSnapshot",
					Name:     snap2.Name,
				}
				Expect(utils.MarkOldSnapshotForCleanup(ctx, k8sClient, logger, rd, oldSnap, latestSnap)).To(Succeed())

				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(snap1), snap1)).To(Succeed())
				_, ok := snap1.GetLabels()["volsync.backube/cleanup"]
				Expect(ok).To(BeTrue())

				//Reload snap2 and update status
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(snap2), snap2)).To(Succeed())
				// Update RD status to indicate snap3 is the latestImage
				rd.Status.LatestImage = &corev1.TypedLocalObjectReference{
					APIGroup: &snapv1.SchemeGroupVersion.Group,
					Kind:     snap2.Kind,
					Name:     snap2.Name,
				}
				Expect(k8sClient.Status().Update(ctx, rd)).To(Succeed())
			})
			It("Should remove snapshot annotations from dest pvc", func() {
				result, err := mover.Cleanup(ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(result.Completed).To(BeTrue())
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(dPVC), dPVC)).To(Succeed())
				Expect(dPVC.Annotations).ToNot(HaveKey("volsync.backube/snapname"))
			})
			It("Should remove old snapshot", func() {
				result, err := mover.Cleanup(ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(result.Completed).To(BeTrue())

				snapshots := &snapv1.VolumeSnapshotList{}
				Expect(k8sClient.List(ctx, snapshots, client.InNamespace(rd.Namespace))).To(Succeed())
				Expect(snapshots.Items).Should(HaveLen(1))
				// Snapshot left should be our "latestImage"
				Expect(snapshots.Items[0].Name).To(Equal("mytestsnap2"))
			})
		})
	})
})

func validateSaRoleAndRoleBinding(sa *corev1.ServiceAccount, namespace string, privileged bool) {
	Expect(sa).ToNot(BeNil())

	// Ensure SA, role & rolebinding were created
	role := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      sa.GetName(),
			Namespace: namespace,
		},
	}
	roleBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      sa.GetName(),
			Namespace: namespace,
		},
	}
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sa), sa)).To(Succeed())
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(role), role)).To(Succeed())
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(roleBinding), roleBinding)).To(Succeed())

	if privileged {
		// Check to make sure the role grants access to the privileged mover scc
		Expect(role.Rules).To(HaveLen(1))
		rule := role.Rules[0]
		Expect(rule.APIGroups).To(Equal([]string{"security.openshift.io"}))
		Expect(rule.Resources).To(Equal([]string{"securitycontextconstraints"}))
		Expect(rule.ResourceNames).To(Equal([]string{utils.SCCName}))
		Expect(rule.Verbs).To(Equal([]string{"use"}))
	} else {
		Expect(role.Rules).To(BeEmpty())
	}
}

func validateEnvVar(env []corev1.EnvVar, envVarName, envVarExpectedValue string) {
	found := false
	for _, envVar := range env {
		if envVar.Name == envVarName {
			found = true
			Expect(envVar.Value).To(Equal(envVarExpectedValue))
		}
	}
	Expect(found).To(BeTrue())
}

func ownerMatches(obj metav1.Object, ownerName string, isSource bool) bool {
	kind := "ReplicationDestination"
	if isSource {
		kind = "ReplicationSource"
	}
	foundOwner := false
	for _, ownerRef := range obj.GetOwnerReferences() {
		if ownerRef.Name == ownerName && ownerRef.Kind == kind {
			foundOwner = true
		}
	}
	return foundOwner
}
