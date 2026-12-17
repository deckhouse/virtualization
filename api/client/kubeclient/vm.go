/*
Copyright 2018 The KubeVirt Authors
Copyright 2024 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

Initially copied from https://github.com/kubevirt/kubevirt/blob/main/staging/src/kubevirt.io/client-go/kubecli/vmi.go
*/

package kubeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	virtv1 "kubevirt.io/api/core/v1"

	virtualizationv1alpha2 "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/typed/core/v1alpha2"
	subv1alpha2 "github.com/deckhouse/virtualization/api/subresources/v1alpha2"
)

type vm struct {
	virtualizationv1alpha2.VirtualMachineInterface
	restClient *rest.RESTClient
	config     *rest.Config
	namespace  string
	resource   string
}

type connectionStruct struct {
	con virtualizationv1alpha2.StreamInterface
	err error
}

func (v vm) SerialConsole(ctx context.Context, name string, options *virtualizationv1alpha2.SerialConsoleOptions) (virtualizationv1alpha2.StreamInterface, *subv1alpha2.VirtualMachineSession, error) {
	if options != nil && options.Probe {
		session, err := v.probe(ctx, name, subv1alpha2.ConsoleSession)
		return nil, session, err
	}
	stream, err := v.serialConsole(name, options)
	return stream, nil, err
}

func (v vm) serialConsole(name string, options *virtualizationv1alpha2.SerialConsoleOptions) (virtualizationv1alpha2.StreamInterface, error) {
	if options != nil && options.ConnectionTimeout != 0 {
		ticker := time.NewTicker(options.ConnectionTimeout)
		connectionChan := make(chan connectionStruct)

		go func() {
			for {
				select {
				case <-ticker.C:
					connectionChan <- connectionStruct{
						con: nil,
						err: fmt.Errorf("timeout trying to connect to the virtual machine instance"),
					}
					return
				default:
				}

				con, err := asyncSubresourceHelper(v.config, v.resource, v.namespace, name, "console", url.Values{})
				if err != nil {
					var asyncSubresourceError *AsyncSubresourceError
					ok := errors.As(err, &asyncSubresourceError)
					// return if response status code does not equal to 400
					if !ok || asyncSubresourceError.GetStatusCode() != http.StatusBadRequest {
						connectionChan <- connectionStruct{con: nil, err: err}
						return
					}

					time.Sleep(1 * time.Second)
					continue
				}

				connectionChan <- connectionStruct{con: con, err: nil}
				return
			}
		}()
		conStruct := <-connectionChan
		return conStruct.con, conStruct.err
	} else {
		return asyncSubresourceHelper(v.config, v.resource, v.namespace, name, "console", url.Values{})
	}
}

func (v vm) VNC(ctx context.Context, name string, options *virtualizationv1alpha2.VNCOptions) (virtualizationv1alpha2.StreamInterface, *subv1alpha2.VirtualMachineSession, error) {
	if options != nil && options.Probe {
		session, err := v.probe(ctx, name, subv1alpha2.VNCSession)
		return nil, session, err
	}
	stream, err := asyncSubresourceHelper(v.config, v.resource, v.namespace, name, "vnc", url.Values{})
	return stream, nil, err
}

// probe reports who holds the serial console or the VNC of the virtual machine right now, or an
// empty session when nobody does. It asks the very endpoint it would connect to, the one the
// options belong to.
//
// This is a plain request on purpose, not a request to connect: a platform that does not know the
// probe parameter yet ignores it and would connect instead, disconnecting whoever is there. Plain,
// it fails with "Upgrade request required" on such a platform without ever reaching the virtual
// machine, so callers can treat any error as "unknown" and carry on.
func (v vm) probe(ctx context.Context, name string, kind subv1alpha2.SessionKind) (*subv1alpha2.VirtualMachineSession, error) {
	path := fmt.Sprintf(subresourceURLTpl, v.namespace, v.resource, name, string(kind))

	body, err := v.restClient.Get().AbsPath(path).Param("probe", "true").Do(ctx).Raw()
	if err != nil {
		return nil, err
	}

	session := &subv1alpha2.VirtualMachineSession{}
	if err := json.Unmarshal(body, session); err != nil {
		return nil, fmt.Errorf("cannot read the session of the virtual machine: %w", err)
	}
	return session, nil
}

// SPICE opens one SPICE channel connection. A client session needs several of
// them in parallel — one per channel — so callers are expected to invoke this
// once per accepted client connection rather than once per session.
func (v vm) SPICE(ctx context.Context, name string, options *virtualizationv1alpha2.SPICEOptions) (virtualizationv1alpha2.StreamInterface, *subv1alpha2.VirtualMachineSession, error) {
	if options != nil && options.Probe {
		session, err := v.probe(ctx, name, subv1alpha2.SPICESession)
		return nil, session, err
	}
	stream, err := asyncSubresourceHelper(v.config, v.resource, v.namespace, name, "spice", url.Values{})
	return stream, nil, err
}

func (v vm) PortForward(name string, opts subv1alpha2.VirtualMachinePortForward) (virtualizationv1alpha2.StreamInterface, error) {
	params := url.Values{}
	if opts.Port > 0 {
		params.Add("port", strconv.Itoa(opts.Port))
	}
	if opts.Protocol != "" {
		params.Add("protocol", opts.Protocol)
	}
	return asyncSubresourceHelper(v.config, v.resource, v.namespace, name, "portforward", params)
}

// Freeze freezes the guest filesystems and returns which filesystems were frozen.
func (v vm) Freeze(ctx context.Context, name string, opts subv1alpha2.VirtualMachineFreeze) (*subv1alpha2.VirtualMachineFreezeResult, error) {
	path := fmt.Sprintf(subresourceURLTpl, v.namespace, v.resource, name, "freeze")

	unfreezeTimeout := virtv1.FreezeUnfreezeTimeout{
		UnfreezeTimeout: &metav1.Duration{},
	}

	if opts.UnfreezeTimeout != nil {
		unfreezeTimeout.UnfreezeTimeout = opts.UnfreezeTimeout
	}

	body, err := json.Marshal(&unfreezeTimeout)
	if err != nil {
		return nil, err
	}

	req := v.restClient.Put().AbsPath(path).Body(body)
	if opts.ClaimUID != "" {
		req = req.Param(subv1alpha2.ClaimUIDParam, opts.ClaimUID)
	}

	for _, disk := range opts.VirtualDisks {
		req = req.Param(subv1alpha2.VirtualDisksParam, disk)
	}

	res := req.Do(ctx)
	if err := res.Error(); err != nil {
		return nil, err
	}

	raw, err := res.Raw()
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil, err
	}

	var result subv1alpha2.VirtualMachineFreezeResult
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("parse the freeze result %q: %w", raw, err)
	}

	return &result, nil
}

func (v vm) Unfreeze(ctx context.Context, name string, opts subv1alpha2.VirtualMachineUnfreeze) error {
	path := fmt.Sprintf(subresourceURLTpl, v.namespace, v.resource, name, "unfreeze")

	req := v.restClient.Put().AbsPath(path)
	if opts.ClaimUID != "" {
		req = req.Param(subv1alpha2.ClaimUIDParam, opts.ClaimUID)
	}

	return req.Do(ctx).Error()
}

func (v vm) AddVolume(ctx context.Context, name string, opts subv1alpha2.VirtualMachineAddVolume) error {
	path := fmt.Sprintf(subresourceURLTpl, v.namespace, v.resource, name, "addvolume")
	return v.restClient.
		Put().
		AbsPath(path).
		Param("name", opts.Name).
		Param("volumeKind", opts.VolumeKind).
		Param("pvcName", opts.PVCName).
		Param("image", opts.Image).
		Param("serial", opts.Serial).
		Param("isCdrom", strconv.FormatBool(opts.IsCdrom)).
		Do(ctx).
		Error()
}

func (v vm) RemoveVolume(ctx context.Context, name string, opts subv1alpha2.VirtualMachineRemoveVolume) error {
	path := fmt.Sprintf(subresourceURLTpl, v.namespace, v.resource, name, "removevolume")
	return v.restClient.
		Put().
		AbsPath(path).
		Param("name", opts.Name).
		Do(ctx).
		Error()
}

func (v vm) CancelEvacuation(ctx context.Context, name string, dryRun []string) error {
	path := fmt.Sprintf(subresourceURLTpl, v.namespace, v.resource, name, "cancelevacuation")
	c := v.restClient.Put().AbsPath(path)
	for _, value := range dryRun {
		c.Param("dryRun", value)
	}
	return c.Do(ctx).Error()
}

func (v vm) AddResourceClaim(ctx context.Context, name string, opts subv1alpha2.VirtualMachineAddResourceClaim) error {
	path := fmt.Sprintf(subresourceURLTpl, v.namespace, v.resource, name, "addresourceclaim")
	c := v.restClient.
		Put().
		AbsPath(path).
		Param("name", opts.Name).
		Param("resourceClaimTemplateName", opts.ResourceClaimTemplateName).
		Param("requestName", opts.RequestName)

	for _, value := range opts.DryRun {
		c.Param("dryRun", value)
	}
	return c.Do(ctx).Error()
}

func (v vm) RemoveResourceClaim(ctx context.Context, name string, opts subv1alpha2.VirtualMachineRemoveResourceClaim) error {
	path := fmt.Sprintf(subresourceURLTpl, v.namespace, v.resource, name, "removeresourceclaim")
	c := v.restClient.
		Put().
		AbsPath(path).
		Param("name", opts.Name)
	for _, value := range opts.DryRun {
		c.Param("dryRun", value)
	}
	return c.Do(ctx).Error()
}
