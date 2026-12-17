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

package kubeclient

import (
	"context"
	"net/http"
	"net/url"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	virtualizationv1alpha2 "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/typed/core/v1alpha2"
	subv1alpha2 "github.com/deckhouse/virtualization/api/subresources/v1alpha2"
)

var _ = Describe("Virtual machine subresources", func() {
	var (
		ctx    context.Context
		server *apiServer
		vms    virtualizationv1alpha2.VirtualMachineInterface
	)

	BeforeEach(func() {
		ctx = context.Background()
		server = newAPIServer()
		vms = server.client().VirtualMachines("ns")
	})

	It("freezes the guest file systems until the unfreeze timeout of the claim", func() {
		_, err := vms.Freeze(ctx, "vm", subv1alpha2.VirtualMachineFreeze{
			UnfreezeTimeout: &metav1.Duration{Duration: time.Minute},
			ClaimUID:        "uid-1",
		})
		Expect(err).NotTo(HaveOccurred())

		req := server.lastRequest()
		Expect(req.method).To(Equal(http.MethodPut))
		Expect(req.path).To(Equal(vmPath + "freeze"))
		Expect(req.query).To(Equal(url.Values{subv1alpha2.ClaimUIDParam: {"uid-1"}}))
		Expect(req.body).To(MatchJSON(`{"unfreezeTimeout":"1m0s"}`))
	})

	It("freezes the guest file systems without a timeout and a claim", func() {
		result, err := vms.Freeze(ctx, "vm", subv1alpha2.VirtualMachineFreeze{})
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(BeNil())

		req := server.lastRequest()
		Expect(req.query).To(BeEmpty())
		Expect(req.body).To(MatchJSON(`{"unfreezeTimeout":"0s"}`))
	})

	It("unfreezes the guest file systems of the claim", func() {
		Expect(vms.Unfreeze(ctx, "vm", subv1alpha2.VirtualMachineUnfreeze{ClaimUID: "uid-1"})).To(Succeed())

		req := server.lastRequest()
		Expect(req.method).To(Equal(http.MethodPut))
		Expect(req.path).To(Equal(vmPath + "unfreeze"))
		Expect(req.query).To(Equal(url.Values{subv1alpha2.ClaimUIDParam: {"uid-1"}}))

		Expect(vms.Unfreeze(ctx, "vm", subv1alpha2.VirtualMachineUnfreeze{})).To(Succeed())
		Expect(server.lastRequest().query).To(BeEmpty())
	})

	It("attaches a volume", func() {
		Expect(vms.AddVolume(ctx, "vm", subv1alpha2.VirtualMachineAddVolume{
			Name:       "vd-data",
			VolumeKind: "VirtualDisk",
			PVCName:    "pvc-data",
			Serial:     "abc",
			IsCdrom:    true,
		})).To(Succeed())

		req := server.lastRequest()
		Expect(req.method).To(Equal(http.MethodPut))
		Expect(req.path).To(Equal(vmPath + "addvolume"))
		Expect(req.query).To(Equal(url.Values{
			"name":       {"vd-data"},
			"volumeKind": {"VirtualDisk"},
			"pvcName":    {"pvc-data"},
			"image":      {""},
			"serial":     {"abc"},
			"isCdrom":    {"true"},
		}))
	})

	It("detaches a volume", func() {
		Expect(vms.RemoveVolume(ctx, "vm", subv1alpha2.VirtualMachineRemoveVolume{Name: "vd-data"})).To(Succeed())

		req := server.lastRequest()
		Expect(req.method).To(Equal(http.MethodPut))
		Expect(req.path).To(Equal(vmPath + "removevolume"))
		Expect(req.query).To(Equal(url.Values{"name": {"vd-data"}}))
	})

	It("cancels the evacuation", func() {
		Expect(vms.CancelEvacuation(ctx, "vm", []string{"All"})).To(Succeed())

		req := server.lastRequest()
		Expect(req.method).To(Equal(http.MethodPut))
		Expect(req.path).To(Equal(vmPath + "cancelevacuation"))
		Expect(req.query).To(Equal(url.Values{"dryRun": {"All"}}))
	})

	It("adds a resource claim", func() {
		Expect(vms.AddResourceClaim(ctx, "vm", subv1alpha2.VirtualMachineAddResourceClaim{
			Name:                      "gpu",
			ResourceClaimTemplateName: "gpu-template",
			RequestName:               "req",
			DryRun:                    []string{"All"},
		})).To(Succeed())

		req := server.lastRequest()
		Expect(req.method).To(Equal(http.MethodPut))
		Expect(req.path).To(Equal(vmPath + "addresourceclaim"))
		Expect(req.query).To(Equal(url.Values{
			"name":                      {"gpu"},
			"resourceClaimTemplateName": {"gpu-template"},
			"requestName":               {"req"},
			"dryRun":                    {"All"},
		}))
	})

	It("removes a resource claim", func() {
		Expect(vms.RemoveResourceClaim(ctx, "vm", subv1alpha2.VirtualMachineRemoveResourceClaim{
			Name:   "gpu",
			DryRun: []string{"All"},
		})).To(Succeed())

		req := server.lastRequest()
		Expect(req.method).To(Equal(http.MethodPut))
		Expect(req.path).To(Equal(vmPath + "removeresourceclaim"))
		Expect(req.query).To(Equal(url.Values{"name": {"gpu"}, "dryRun": {"All"}}))
	})

	It("returns the error of the API server", func() {
		server.handle(respond(http.StatusForbidden, "application/json",
			statusJSON(http.StatusForbidden, "Forbidden", "freeze is forbidden")))

		_, err := vms.Freeze(ctx, "vm", subv1alpha2.VirtualMachineFreeze{})
		Expect(apierrors.IsForbidden(err)).To(BeTrue(), "unexpected error: %v", err)
		Expect(err).To(MatchError("freeze is forbidden"))
	})

	Describe("probe of the session", func() {
		probe := map[string]func() (*subv1alpha2.VirtualMachineSession, error){
			"console": func() (*subv1alpha2.VirtualMachineSession, error) {
				stream, session, err := vms.SerialConsole(ctx, "vm", &virtualizationv1alpha2.SerialConsoleOptions{Probe: true})
				Expect(stream).To(BeNil())

				return session, err
			},
			"vnc": func() (*subv1alpha2.VirtualMachineSession, error) {
				stream, session, err := vms.VNC(ctx, "vm", &virtualizationv1alpha2.VNCOptions{Probe: true})
				Expect(stream).To(BeNil())

				return session, err
			},
			"spice": func() (*subv1alpha2.VirtualMachineSession, error) {
				stream, session, err := vms.SPICE(ctx, "vm", &virtualizationv1alpha2.SPICEOptions{Probe: true})
				Expect(stream).To(BeNil())

				return session, err
			},
		}

		for subresource, call := range probe {
			It("asks who holds the "+subresource, func() {
				server.handle(respond(http.StatusOK, "application/json", `{"holder":"alice","client":"d8 v"}`))

				session, err := call()
				Expect(err).NotTo(HaveOccurred())
				Expect(session).To(Equal(&subv1alpha2.VirtualMachineSession{Holder: "alice", Client: "d8 v"}))

				req := server.lastRequest()
				Expect(req.method).To(Equal(http.MethodGet))
				Expect(req.path).To(Equal(vmPath + subresource))
				Expect(req.query).To(Equal(url.Values{"probe": {"true"}}))
			})
		}

		It("reports an empty session when nobody is connected", func() {
			server.handle(respond(http.StatusOK, "application/json", `{}`))

			session, err := probe["vnc"]()
			Expect(err).NotTo(HaveOccurred())
			Expect(session.Holder).To(BeEmpty())
		})

		It("fails on a platform that does not know the probe", func() {
			server.handle(respond(http.StatusBadRequest, "text/plain", "Upgrade request required"))

			_, err := probe["console"]()
			Expect(err).To(HaveOccurred())
		})

		It("fails on an answer that is not a session", func() {
			server.handle(respond(http.StatusOK, "text/plain", "not json"))

			_, err := probe["spice"]()
			Expect(err).To(MatchError(ContainSubstring("cannot read the session of the virtual machine")))
		})
	})
})

var _ = Describe("Virtual machine pool subresources", func() {
	It("scales the pool down with the named members", func() {
		server := newAPIServer()
		pools := server.client().VirtualMachinePools("ns")

		Expect(pools.ScaleDownWith(context.Background(), "pool", subv1alpha2.VirtualMachinePoolScaleDownWith{
			Targets: []string{"pool-1", "pool-3"},
		})).To(Succeed())

		req := server.lastRequest()
		Expect(req.method).To(Equal(http.MethodPost))
		Expect(req.path).To(Equal("/apis/subresources.virtualization.deckhouse.io/v1alpha2/namespaces/ns/virtualmachinepools/pool/scaledownwith"))
		Expect(req.contentType).To(Equal("application/json"))
		Expect(req.body).To(MatchJSON(`{"targets":["pool-1","pool-3"]}`))
	})
})
