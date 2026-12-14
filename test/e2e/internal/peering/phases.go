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

package peering

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	watchtools "k8s.io/client-go/tools/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
)

const (
	deleted = "Deleted"

	vmPending     = string(v1alpha2.MachinePending)
	vmMigrating   = string(v1alpha2.MachineMigrating)
	vmStarting    = string(v1alpha2.MachineStarting)
	vmRunning     = string(v1alpha2.MachineRunning)
	vmStopping    = string(v1alpha2.MachineStopping)
	vmStopped     = string(v1alpha2.MachineStopped)
	vmTerminating = string(v1alpha2.MachineTerminating)

	vmopPending     = string(v1alpha2.VMOPPhasePending)
	vmopInProgress  = string(v1alpha2.VMOPPhaseInProgress)
	vmopCompleted   = string(v1alpha2.VMOPPhaseCompleted)
	vmopTerminating = string(v1alpha2.VMOPPhaseTerminating)
)

type phaseChange struct {
	uid   types.UID
	phase string
}

// phaseHistory records the phase changes of the objects that have one name in
// one namespace. Different objects can have this name in turn, so each change
// keeps the UID of its object.
type phaseHistory struct {
	id     string
	stream watch.Interface
	done   chan struct{}

	mu       sync.Mutex
	existing types.UID // The object that existed when the recording started.
	changes  []phaseChange
	stopped  bool
	err      error
}

// phaseHistories owns the watches even if Ginkgo starts cleanup while a spec is still running.
type phaseHistories struct {
	mu      sync.Mutex
	active  []*phaseHistory
	closing bool
}

func (hs *phaseHistories) add(history *phaseHistory) error {
	hs.mu.Lock()
	if !hs.closing {
		hs.active = append(hs.active, history)
		hs.mu.Unlock()

		return nil
	}
	hs.mu.Unlock()

	history.stop()

	return context.Canceled
}

func (hs *phaseHistories) stop() error {
	hs.mu.Lock()
	hs.closing = true
	active := hs.active
	hs.active = nil
	hs.mu.Unlock()

	var errs []error

	for _, history := range active {
		history.stop()
		AddReportEntry("Phase history (UID, phase): "+history.id, ReportEntryVisibilityFailureOrVerbose, fmt.Sprint(history.changes))

		if history.err != nil {
			errs = append(errs, fmt.Errorf("watch %s: %w", history.id, history.err))
		}
	}

	return errors.Join(errs...)
}

func (hs *phaseHistories) start(ctx context.Context, f *framework.Framework, resource schema.GroupVersionResource, name string) *phaseHistory {
	GinkgoHelper()

	namespace := f.Namespace().Name
	history := &phaseHistory{id: fmt.Sprintf("%s %s/%s", resource.Resource, namespace, name), done: make(chan struct{})}
	resourceClient := f.DynamicClient().Resource(resource).Namespace(namespace)
	selector := fields.OneTermEqualSelector("metadata.name", name).String()

	list, err := resourceClient.List(ctx, metav1.ListOptions{FieldSelector: selector})
	Expect(err).NotTo(HaveOccurred(), "list %s", history.id)

	if len(list.Items) > 0 {
		history.existing = list.Items[0].GetUID()
		history.observe(watch.Event{Type: watch.Added, Object: &list.Items[0]})
	}

	// Keep recording until cleanup so the report includes the last phases after the body exits.
	history.stream, err = watchtools.NewRetryWatcherWithContext(context.WithoutCancel(ctx), list.GetResourceVersion(), phaseWatcher{resources: resourceClient, selector: selector})
	Expect(err).NotTo(HaveOccurred(), "watch %s", history.id)

	go history.record()

	Expect(hs.add(history)).To(Succeed(), "track the watch for %s", history.id)

	return history
}

// phaseWatcher starts the watch again when the API server closes the connection of a long spec.
type phaseWatcher struct {
	resources dynamic.ResourceInterface
	selector  string
}

func (w phaseWatcher) WatchWithContext(ctx context.Context, options metav1.ListOptions) (watch.Interface, error) {
	options.FieldSelector = w.selector

	return w.resources.Watch(ctx, options)
}

func (h *phaseHistory) record() {
	defer GinkgoRecover()
	defer close(h.done)

	for event := range h.stream.ResultChan() {
		h.observe(event)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if !h.stopped && h.err == nil {
		h.err = errors.New("the watch ended before the end of the spec")
	}
}

func (h *phaseHistory) observe(event watch.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// A stopped watch can send an error for its closed connection.
	if h.stopped {
		return
	}

	if event.Type == watch.Error {
		h.err = apierrors.FromObject(event.Object)
		return
	}

	obj, ok := event.Object.(*unstructured.Unstructured)
	if !ok {
		h.err = fmt.Errorf("expected an unstructured object, got %T", event.Object)
		return
	}

	phase, _, err := unstructured.NestedString(obj.Object, "status", "phase")
	if err != nil {
		h.err = err
		return
	}

	if event.Type == watch.Deleted {
		phase = deleted
	}

	change := phaseChange{uid: obj.GetUID(), phase: phase}
	if len(h.changes) == 0 || h.changes[len(h.changes)-1] != change {
		h.changes = append(h.changes, change)
	}
}

func (h *phaseHistory) stop() {
	h.mu.Lock()
	h.stopped = true
	h.mu.Unlock()

	h.stream.Stop()
	<-h.done
}

// created returns the UID of the first object that appeared after the recording started.
func (h *phaseHistory) created() types.UID {
	h.mu.Lock()
	defer h.mu.Unlock()

	for _, change := range h.changes {
		if change.uid != h.existing {
			return change.uid
		}
	}

	return ""
}

func (h *phaseHistory) phases(uid types.UID) []string {
	h.mu.Lock()
	defer h.mu.Unlock()

	var phases []string

	for _, change := range h.changes {
		if change.uid == uid && change.phase != "" {
			phases = append(phases, change.phase)
		}
	}

	return phases
}

func (h *phaseHistory) uids() []types.UID {
	h.mu.Lock()
	defer h.mu.Unlock()

	var uids []types.UID

	for _, change := range h.changes {
		if !slices.Contains(uids, change.uid) {
			uids = append(uids, change.uid)
		}
	}

	return uids
}

type migrationHistory struct {
	operation, source, target *phaseHistory
}

func (h *PeerMigration) recordPhases(from *framework.Framework, op *v1alpha2.VirtualMachineOperation) {
	GinkgoHelper()

	to := h.Target
	if from == h.Target {
		to = h.Source
	}

	vm := v1alpha2.GroupVersionResource(v1alpha2.VirtualMachineResource)
	vmop := v1alpha2.GroupVersionResource(v1alpha2.VirtualmachineOperationResource)
	h.histories[client.ObjectKeyFromObject(op)] = &migrationHistory{
		operation: h.phaseHistories.start(h.Context, from, vmop, op.Name),
		source:    h.phaseHistories.start(h.Context, from, vm, h.VM.Name),
		target:    h.phaseHistories.start(h.Context, to, vm, h.VM.Name),
	}
}

// AssertPhases checks the phase order of the operation and of both VMs. The
// outcome is Completed, Failed, or Terminating for a deleted operation.
func (h *PeerMigration) AssertPhases(op *v1alpha2.VirtualMachineOperation, outcome v1alpha2.VMOPPhase) {
	GinkgoHelper()
	Expect(h.histories).To(HaveKey(client.ObjectKeyFromObject(op)), "the operation was created with Create")
	// The watches can deliver the last changes after the test has read them from the API.
	Eventually(h.Context, h.checkPhases).WithArguments(op, string(outcome)).
		WithTimeout(framework.ShortTimeout).WithPolling(framework.PollingInterval).
		Should(Succeed(), "the phases of %s/%s follow the path to %s", op.Namespace, op.Name, outcome)
}

func (h *PeerMigration) checkPhases(op *v1alpha2.VirtualMachineOperation, outcome string) error {
	history := h.histories[client.ObjectKeyFromObject(op)]
	phases := migrationPhases{
		operation: history.operation.phases(history.operation.created()),
		source:    history.source.phases(history.source.existing),
		target:    history.target.phases(history.target.created()),
	}

	return phases.check(outcome)
}

type migrationPhases struct {
	operation, source, target []string
}

func (p migrationPhases) check(outcome string) error {
	operation := []string{vmopPending, vmopInProgress, outcome}
	if outcome == vmopTerminating {
		operation = append(operation, deleted)
	} else if !slices.Contains(p.operation, vmopInProgress) {
		return fmt.Errorf("the operation did not enter InProgress, phases: %v", p.operation)
	}

	if err := checkPath("the operation", p.operation, operation...); err != nil {
		return err
	}

	// The phases before the first Running belong to the arrival of the VM in an earlier migration.
	source := p.source[max(0, slices.Index(p.source, vmRunning)):]
	target := p.target

	if outcome == vmopCompleted {
		if err := checkPath("the source VM", source, vmRunning, vmMigrating, vmRunning, vmStopping, vmStopped, vmTerminating, deleted); err != nil {
			return err
		}

		// The received VM can start its next migration at once.
		if index := slices.Index(target, vmRunning); index >= 0 {
			target = target[:index+1]
		}

		if len(target) > 0 && target[0] != vmPending {
			return fmt.Errorf("the receiving VM did not start in Pending, phases: %v", target)
		}

		return checkPath("the receiving VM", target, vmPending, vmMigrating, vmStarting, vmRunning)
	}

	if err := checkPath("the source VM", source, vmRunning, vmMigrating, vmRunning); err != nil {
		return err
	}

	// The order of the other phases is not fixed. A receiver that cannot start returns to Pending, and
	// it shows Terminating while its instance is removed before the VM itself.
	switch {
	case len(target) == 0:
		return nil
	case slices.Contains(target, vmRunning):
		return fmt.Errorf("the receiving VM ran, phases: %v", target)
	case target[len(target)-1] != deleted:
		return fmt.Errorf("the receiving VM was not deleted, phases: %v", target)
	}

	return nil
}

// checkPath checks that the phases follow the path and end with its last
// stage. Stages can be absent, because a short stage is not always published.
func checkPath(subject string, phases []string, path ...string) error {
	rest := path

	for _, phase := range phases {
		index := slices.Index(rest, phase)
		if index < 0 {
			return fmt.Errorf("%s phases %v do not follow %v", subject, phases, path)
		}

		rest = rest[index+1:]
	}

	last := path[len(path)-1]
	if len(phases) == 0 || phases[len(phases)-1] != last {
		return fmt.Errorf("%s did not reach %s, phases: %v", subject, last, phases)
	}

	return nil
}
