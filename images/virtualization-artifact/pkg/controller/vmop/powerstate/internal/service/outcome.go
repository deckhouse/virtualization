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

package service

import (
	"context"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmopcondition"
)

const stoppedBeforeRunningMessage = "The VirtualMachine stopped before it reached the Running phase. See the VirtualMachine events for the reason."

// stoppedConfirmDelay keeps a start from failing on a Stopped phase that the caches of the
// virtual machine, its instance and the internal virtual machine have not agreed on yet.
const stoppedConfirmDelay = 5 * time.Second

var now = time.Now

// signalSentAt is the moment the operation sent its command, in the one-second precision of the
// phase transitions it is compared with.
func signalSentAt(vmop *v1alpha2.VirtualMachineOperation) time.Time {
	cond, found := conditions.GetCondition(vmopcondition.TypeSignalSent, vmop.Status.Conditions)
	if found && cond.Status == metav1.ConditionTrue {
		return cond.LastTransitionTime.Truncate(time.Second)
	}

	return vmop.GetCreationTimestamp().Truncate(time.Second)
}

func transitionsSince(vm *v1alpha2.VirtualMachine, since time.Time) []v1alpha2.VirtualMachinePhaseTransitionTimestamp {
	if vm.Status.Stats == nil {
		return nil
	}

	var result []v1alpha2.VirtualMachinePhaseTransitionTimestamp

	for _, t := range vm.Status.Stats.PhasesTransitions {
		if !t.Timestamp.Time.Before(since) {
			result = append(result, t)
		}
	}

	return result
}

func ranSince(vm *v1alpha2.VirtualMachine, since time.Time) bool {
	for _, t := range transitionsSince(vm, since) {
		if t.Phase == v1alpha2.MachineRunning {
			return true
		}
	}

	return false
}

// stoppedBeforeRunning reports a start that ended for good without the machine ever running:
// after the signal the machine tried to start, came back to Stopped and stays there, and
// nothing is going to start it again.
func stoppedBeforeRunning(ctx context.Context, c client.Client, vmop *v1alpha2.VirtualMachineOperation, vm *v1alpha2.VirtualMachine) (bool, error) {
	if vm.Status.Phase != v1alpha2.MachineStopped {
		return false, nil
	}

	since := signalSentAt(vmop)
	transitions := transitionsSince(vm, since)

	if len(transitions) == 0 || ranSince(vm, since) {
		return false, nil
	}

	last := transitions[len(transitions)-1]
	if last.Phase != v1alpha2.MachineStopped || now().Sub(last.Timestamp.Time) < stoppedConfirmDelay {
		return false, nil
	}

	tried := false

	for _, t := range transitions {
		if t.Phase == v1alpha2.MachinePending || t.Phase == v1alpha2.MachineStarting {
			tried = true
		}
	}

	if !tried {
		return false, nil
	}

	key := virtualMachineKeyByVmop(vmop)

	err := c.Get(ctx, key, &virtv1.VirtualMachineInstance{})
	switch {
	case err == nil:
		return false, nil
	case !apierrors.IsNotFound(err):
		return false, err
	}

	kvvm := &virtv1.VirtualMachine{}
	if err = c.Get(ctx, key, kvvm); err != nil {
		return false, client.IgnoreNotFound(err)
	}

	return !startStillPossible(kvvm), nil
}

// startStillPossible covers everyone who may still start the machine: a queued request,
// a start or restart that the virtual machine controller has not passed on yet, and KubeVirt,
// which retries a failed start by itself under RunStrategyAlways.
func startStillPossible(kvvm *virtv1.VirtualMachine) bool {
	if len(kvvm.Status.StateChangeRequests) > 0 || kvvm.Status.StartFailure != nil {
		return true
	}

	if kvvm.Annotations[annotations.AnnVMStartRequested] == "true" || kvvm.Annotations[annotations.AnnVMRestartRequested] == "true" {
		return true
	}

	return kvvm.Spec.RunStrategy != nil && *kvvm.Spec.RunStrategy == virtv1.RunStrategyAlways
}
