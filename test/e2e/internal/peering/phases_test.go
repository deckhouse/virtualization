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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
)

func phaseEvent(event watch.EventType, uid types.UID, phase string) watch.Event {
	obj := &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"phase": phase}}}
	obj.SetUID(uid)

	return watch.Event{Type: event, Object: obj}
}

var _ = Describe("Phase watch cleanup", func() {
	It("stops every watch and keeps the error from a failed watch", func() {
		var histories phaseHistories

		failedWatch := watch.NewRaceFreeFake()
		workingWatch := watch.NewRaceFreeFake()
		watchErr := errors.New("the watch failed")

		failed := &phaseHistory{id: "failed", stream: failedWatch, done: make(chan struct{}), err: watchErr}
		go failed.record()

		working := &phaseHistory{id: "working", stream: workingWatch, done: make(chan struct{})}
		working.observe(phaseEvent(watch.Added, "guest", "Running"))

		go working.record()

		Expect(histories.add(failed)).To(Succeed(), "register the failed watch")
		Expect(histories.add(working)).To(Succeed(), "register the working watch")
		Expect(histories.stop()).To(MatchError(watchErr), "preserve the watch error")
		Expect(failedWatch.IsStopped()).To(BeTrue(), "stop the failed watch")
		Expect(workingWatch.IsStopped()).To(BeTrue(), "stop the working watch")
		Expect(failed.done).To(BeClosed(), "wait for the failed recorder")
		Expect(working.done).To(BeClosed(), "wait for the working recorder")

		entries := CurrentSpecReport().ReportEntries
		Expect(entries).To(ContainElement(HaveField("Name", "Phase history (UID, phase): failed")), "report the failed watch")
		Expect(entries).To(ContainElement(And(
			HaveField("Name", "Phase history (UID, phase): working"),
			HaveField("StringRepresentation()", ContainSubstring("Running")),
		)), "report the last phase of the working watch")
	})

	It("stops a watch that opens after cleanup starts", func() {
		var histories phaseHistories
		Expect(histories.stop()).To(Succeed(), "start cleanup without active watches")

		lateWatch := watch.NewRaceFreeFake()

		late := &phaseHistory{id: "late", stream: lateWatch, done: make(chan struct{})}
		go late.record()

		Expect(histories.add(late)).To(MatchError(context.Canceled), "reject the late watch")
		Expect(lateWatch.IsStopped()).To(BeTrue(), "stop the late watch")
		Expect(late.done).To(BeClosed(), "wait for the late recorder")
	})
})

var _ = Describe("Migration phase history", func() {
	It("records short phases, drops repeated phases and separates objects with one name", func() {
		history := &phaseHistory{existing: "old-vm"}
		history.observe(phaseEvent(watch.Added, "old-vm", "Running"))
		history.observe(phaseEvent(watch.Deleted, "old-vm", "Terminating"))
		history.observe(phaseEvent(watch.Added, "new-vm", ""))
		history.observe(phaseEvent(watch.Modified, "new-vm", "Pending"))
		history.observe(phaseEvent(watch.Modified, "new-vm", "Pending"))
		history.observe(phaseEvent(watch.Modified, "new-vm", "Migrating"))
		history.observe(phaseEvent(watch.Modified, "new-vm", "Running"))
		history.observe(phaseEvent(watch.Deleted, "new-vm", "Terminating"))

		Expect(history.phases("old-vm")).To(Equal([]string{"Running", deleted}))
		Expect(history.created()).To(Equal(types.UID("new-vm")))
		Expect(history.uids()).To(Equal([]types.UID{"old-vm", "new-vm"}))
		Expect(history.phases("new-vm")).To(Equal([]string{"Pending", "Migrating", "Running", deleted}))
	})

	completed := []string{"Pending", "InProgress", "Completed"}
	failed := []string{"Pending", "InProgress", "Failed"}
	left := []string{"Running", "Migrating", "Stopped", "Terminating", deleted}
	stayed := []string{"Running", "Migrating", "Running"}
	received := []string{"Pending", "Migrating", "Running"}

	DescribeTable("checks the phases of a migration", func(outcome string, phases migrationPhases, valid bool) {
		err := phases.check(outcome)
		Expect(err == nil).To(Equal(valid), "error: %v", err)
	},
		Entry("accepts a completed migration", "Completed",
			migrationPhases{operation: completed, source: left, target: received}, true),
		Entry("accepts a received VM that shows Starting before Running", "Completed",
			migrationPhases{operation: completed, source: left, target: []string{"Pending", "Migrating", "Starting", "Running"}}, true),
		Entry("rejects a received VM that returned to Migrating", "Completed",
			migrationPhases{operation: completed, source: left, target: []string{"Pending", "Migrating", "Starting", "Migrating", "Running"}}, false),
		Entry("accepts an operation without the published Pending", "Completed",
			migrationPhases{operation: []string{"InProgress", "Completed"}, source: left, target: received}, true),
		Entry("ignores the arrival of the source VM and the next migration of the received VM", "Completed",
			migrationPhases{operation: completed, source: append([]string{"Pending", "Migrating"}, left...), target: append(received, "Migrating", "Stopped")}, true),
		Entry("rejects a received VM that returned to Pending", "Completed",
			migrationPhases{operation: completed, source: left, target: []string{"Pending", "Migrating", "Pending", "Migrating", "Running"}}, false),
		Entry("rejects a received VM that did not start in Pending", "Completed",
			migrationPhases{operation: completed, source: left, target: []string{"Migrating", "Running"}}, false),
		Entry("rejects a receiving VM that did not run", "Completed",
			migrationPhases{operation: completed, source: left, target: []string{"Pending", "Migrating", "Terminating", deleted}}, false),
		Entry("rejects a completed migration without a receiving VM", "Completed",
			migrationPhases{operation: completed, source: left}, false),
		Entry("rejects a completed migration with a source VM that stayed", "Completed",
			migrationPhases{operation: completed, source: stayed, target: received}, false),
		Entry("rejects a completed operation that skipped InProgress", "Completed",
			migrationPhases{operation: []string{"Pending", "Completed"}, source: left, target: received}, false),
		Entry("rejects an operation with another result", "Completed",
			migrationPhases{operation: failed, source: left, target: received}, false),
		Entry("rejects an operation that left its final phase", "Failed",
			migrationPhases{operation: []string{"Pending", "InProgress", "Failed", "InProgress", "Failed"}, source: stayed}, false),

		Entry("accepts a failure without a receiving VM", "Failed",
			migrationPhases{operation: failed, source: []string{"Running"}}, true),
		Entry("accepts a receiving VM that returned to Pending before its deletion", "Failed",
			migrationPhases{operation: failed, source: stayed, target: []string{"Pending", "Migrating", "Pending", "Terminating", deleted}}, true),
		Entry("accepts a cancellation before InProgress", "Terminating",
			migrationPhases{operation: []string{"Pending", deleted}, source: []string{"Running"}}, true),
		Entry("rejects a failed operation that skipped InProgress", "Failed",
			migrationPhases{operation: []string{"Pending", "Failed"}, source: []string{"Running"}}, false),
		Entry("rejects a cancelled operation that was not deleted", "Terminating",
			migrationPhases{operation: []string{"Pending", "InProgress", "Terminating"}, source: stayed}, false),
		Entry("rejects a receiving VM that ran", "Failed",
			migrationPhases{operation: failed, source: stayed, target: []string{"Pending", "Migrating", "Running", "Terminating", deleted}}, false),
		Entry("accepts a receiving VM that shows Terminating before its deletion starts", "Failed",
			migrationPhases{operation: failed, source: stayed, target: []string{"Pending", "Migrating", "Terminating", "Pending", "Terminating", deleted}}, true),
		Entry("rejects a receiving VM that remained", "Failed",
			migrationPhases{operation: failed, source: stayed, target: []string{"Pending", "Migrating"}}, false),
		Entry("rejects a failed migration with a source VM that stopped", "Failed",
			migrationPhases{operation: failed, source: []string{"Running", "Migrating", "Stopped"}}, false),
		Entry("rejects a failed migration without a source VM", "Failed",
			migrationPhases{operation: failed}, false),
	)
})
