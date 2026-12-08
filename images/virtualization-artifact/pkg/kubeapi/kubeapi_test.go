/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

     http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package kubeapi

import (
	"errors"
	"os"
	"sync"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	vpav1 "k8s.io/autoscaler/vertical-pod-autoscaler/pkg/apis/autoscaling.k8s.io/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
)

func TestKubeApi(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "KubeApi Suite")
}

var _ = Describe("kubeapi", func() {
	It("HasDRAFeatureGates", func() {
		err := os.Setenv("KUBE_APISERVER_FEATURE_GATES", `["APIResponseCompression","APIServerIdentity","APIServerTracing","AggregatedDiscoveryRemoveBetaType","AllowParsingUserUIDFromCertAuth","AnonymousAuthConfigurableEndpoints","AnyVolumeDataSource","AuthorizeNodeWithSelectors","AuthorizeWithSelectors","BtreeWatchCache","CPUManagerPolicyBetaOptions","CPUManagerPolicyOptions","CRDValidationRatcheting","CSIMigrationPortworx","ComponentSLIs","ConsistentListFromCache","ContainerCheckpoint","ContextualLogging","CronJobsScheduledAnnotation","CustomResourceFieldSelectors","DRAAdminAccess","DRAConsumableCapacity","DRADeviceBindingConditions","DRAPartitionableDevices","DRAPrioritizedList","DRAResourceClaimDeviceStatus","DRASchedulerFilterTimeout","DeclarativeValidation","DetectCacheInconsistency","DisableAllocatorDualWrite","DisableCPUQuotaWithExclusiveCPUs","DisableNodeKubeProxyVersion","DynamicResourceAllocation","ExecProbeTimeout","ExternalServiceAccountTokenSigner","GracefulNodeShutdown","GracefulNodeShutdownBasedOnPodPriority","HonorPVReclaimPolicy","ImageMaximumGCAge","InOrderInformers","InPlacePodVerticalScaling","JobBackoffLimitPerIndex","JobManagedBy","JobPodReplacementPolicy","JobSuccessPolicy","KubeletCgroupDriverFromCRI","KubeletFineGrainedAuthz","KubeletPSI","KubeletPodResourcesDynamicResources","KubeletPodResourcesGet","KubeletPodResourcesListUseActivePods","KubeletSeparateDiskGC","KubeletServiceAccountTokenForCredentialProviders","KubeletTracing","ListFromCacheSnapshot","LoadBalancerIPMode","LogarithmicScaleDown","LoggingBetaOptions","MatchLabelKeysInPodAffinity","MatchLabelKeysInPodTopologySpread","MatchLabelKeysInPodTopologySpreadSelectorMerge","MemoryManager","MultiCIDRServiceAllocator","NFTablesProxyMode","NodeInclusionPolicyInPodTopologySpread","NodeSwap","OpenAPIEnums","OrderedNamespaceDeletion","PodDeletionCost","PodIndexLabel","PodLevelResources","PodLifecycleSleepAction","PodLifecycleSleepActionAllowZero","PodObservedGenerationTracking","PodReadyToStartContainersCondition","PodSchedulingReadiness","PortForwardWebsockets","PreferSameTrafficDistribution","PreventStaticPodAPIReferences","ProbeHostPodSecurityStandards","ProcMountType","RecoverVolumeExpansionFailure","RecursiveReadOnlyMounts","RelaxedDNSSearchValidation","RelaxedEnvironmentVariableValidation","ReloadKubeletServerCertificateFile","RemoteRequestHeaderUID","ResilientWatchCacheInitialization","RetryGenerateName","RotateKubeletServerCertificate","SELinuxChangePolicy","SELinuxMountReadWriteOncePod","SchedulerAsyncPreemption","SchedulerPopFromBackoffQ","SchedulerQueueingHints","SeparateTaintEvictionController","ServiceAccountNodeAudienceRestriction","ServiceAccountTokenJTI","ServiceAccountTokenNodeBinding","ServiceAccountTokenNodeBindingValidation","ServiceAccountTokenPodNodeInfo","ServiceTrafficDistribution","SidecarContainers","SizeBasedListCostEstimate","SizeMemoryBackedVolumes","StatefulSetAutoDeletePVC","StatefulSetSemanticRevisionComparison","StorageNamespaceIndex","StorageVersionHash","StreamingCollectionEncodingToJSON","StreamingCollectionEncodingToProtobuf","StrictCostEnforcementForVAP","StrictCostEnforcementForWebhooks","StructuredAuthenticationConfiguration","StructuredAuthenticationConfigurationEgressSelector","StructuredAuthorizationConfiguration","SupplementalGroupsPolicy","SystemdWatchdog","TokenRequestServiceAccountUIDValidation","TopologyAwareHints","TopologyManagerPolicyBetaOptions","TopologyManagerPolicyOptions","TranslateStreamCloseWebsocketRequests","UnauthenticatedHTTP2DOSMitigation","UserNamespacesSupport","VolumeAttributesClass","WatchList","WinDSR","WinOverlay","WindowsGracefulNodeShutdown"]`)
		Expect(err).NotTo(HaveOccurred())

		Expect(HasDRAFeatureGates()).To(BeTrue())
	})
})

var vpaGroupVersion = vpav1.SchemeGroupVersion.String()

func clientWith(groupVersions ...string) *fake.Clientset {
	client := fake.NewClientset()
	for _, gv := range groupVersions {
		client.Resources = append(client.Resources, &metav1.APIResourceList{GroupVersion: gv})
	}

	return client
}

func failDiscovery(client *fake.Clientset, resource string, err error) {
	client.PrependReactor("get", resource, func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
}

var _ = Describe("isGroupVersionAvailable", func() {
	It("finds a served group version", func() {
		available, err := isGroupVersionAvailable(clientWith("apps/v1", vpaGroupVersion), vpaGroupVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(available).To(BeTrue())
	})

	It("does not find a group version the cluster does not serve", func() {
		available, err := isGroupVersionAvailable(clientWith("apps/v1"), vpaGroupVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(available).To(BeFalse())
	})

	It("does not take another version of the group for the requested one", func() {
		available, err := isGroupVersionAvailable(clientWith("autoscaling.k8s.io/v1beta2"), vpaGroupVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(available).To(BeFalse())
	})

	It("finds a group version that the cluster starts to serve later", func() {
		client := clientWith("apps/v1")

		available, err := isGroupVersionAvailable(client, vpaGroupVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(available).To(BeFalse())

		client.Resources = append(client.Resources, &metav1.APIResourceList{GroupVersion: vpaGroupVersion})

		available, err = isGroupVersionAvailable(client, vpaGroupVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(available).To(BeTrue())
	})

	It("returns the error when discovery fails", func() {
		client := clientWith(vpaGroupVersion)
		failDiscovery(client, "group", errors.New("the API server is unreachable"))

		available, err := isGroupVersionAvailable(client, vpaGroupVersion)
		Expect(err).To(HaveOccurred())
		Expect(available).To(BeFalse())
	})

	It("finds a served group version when discovery fails for another group", func() {
		client := clientWith(vpaGroupVersion)
		failDiscovery(client, "resource", &discovery.ErrGroupDiscoveryFailed{
			Groups: map[schema.GroupVersion]error{
				{Group: "metrics.k8s.io", Version: "v1beta1"}: errors.New("the server is currently unable to handle the request"),
			},
		})

		available, err := isGroupVersionAvailable(client, vpaGroupVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(available).To(BeTrue())
	})
})

var _ = Describe("VerticalPodAutoscalerV1Available", func() {
	// getClient builds the client one time from the kubeconfig. The specs put their own client in its place.
	useClient := func(client kubernetes.Interface) {
		kubeClientOnce.Do(func() {})

		kubeClient = client

		DeferCleanup(func() {
			kubeClient = nil
			kubeClientOnce = sync.Once{}
		})
	}

	It("is true when the cluster serves the VerticalPodAutoscaler API", func() {
		useClient(clientWith("apps/v1", vpaGroupVersion))
		Expect(VerticalPodAutoscalerV1Available()).To(BeTrue())
	})

	It("is false when the cluster does not serve the VerticalPodAutoscaler API", func() {
		useClient(clientWith("apps/v1", "autoscaling/v1"))
		Expect(VerticalPodAutoscalerV1Available()).To(BeFalse())
	})

	It("is false when discovery fails", func() {
		client := clientWith(vpaGroupVersion)
		failDiscovery(client, "group", errors.New("the API server is unreachable"))
		useClient(client)
		Expect(VerticalPodAutoscalerV1Available()).To(BeFalse())
	})

	It("is false when there is no client", func() {
		useClient(nil)
		Expect(VerticalPodAutoscalerV1Available()).To(BeFalse())
	})
})

var _ = DescribeTable("VerticalPodAutoscalerModuleEnabled",
	func(value *string, want bool) {
		const env = "VPA_ENABLED"

		old, had := os.LookupEnv(env)

		DeferCleanup(func() {
			if had {
				Expect(os.Setenv(env, old)).To(Succeed())
			} else {
				Expect(os.Unsetenv(env)).To(Succeed())
			}
		})

		if value == nil {
			Expect(os.Unsetenv(env)).To(Succeed())
		} else {
			Expect(os.Setenv(env, *value)).To(Succeed())
		}

		Expect(VerticalPodAutoscalerModuleEnabled()).To(Equal(want))
	},
	Entry("true", ptr.To("true"), true),
	Entry("false", ptr.To("false"), false),
	Entry("not set", nil, false),
	Entry("empty", ptr.To(""), false),
	Entry("not a boolean", ptr.To("enabled"), false),
)
