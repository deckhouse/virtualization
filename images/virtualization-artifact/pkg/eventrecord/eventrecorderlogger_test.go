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

package eventrecord

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
)

func TestEventRecord(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "EventRecord Suite")
}

type capturingLogger struct {
	messages []string
}

func (l *capturingLogger) Info(msg string, _ ...any) {
	l.messages = append(l.messages, msg)
}

type fakeRecorderProducer struct {
	recorder *record.FakeRecorder
}

func (p fakeRecorderProducer) GetEventRecorderFor(_ string) record.EventRecorder {
	return p.recorder
}

var _ = Describe("EventRecorderLogger", func() {
	var (
		logger   *capturingLogger
		recorder *record.FakeRecorder
		erl      EventRecorderLogger
		pod      *corev1.Pod
	)

	BeforeEach(func() {
		logger = &capturingLogger{}
		recorder = record.NewFakeRecorder(1)
		erl = NewEventRecorderLogger(fakeRecorderProducer{recorder: recorder}, "test").WithLogging(logger)
		pod = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "ns"}}
	})

	DescribeTable("Event logs the message as is",
		func(message string) {
			erl.Event(pod, corev1.EventTypeNormal, "Reason", message)

			Expect(logger.messages).To(Equal([]string{message}))
			Expect(recorder.Events).To(Receive(Equal("Normal Reason " + message)))
		},
		Entry("plain text", "Restart initiated with VirtualMachineOperation"),
		Entry("text with a percent sign", "disk 100% full"),
	)

	It("Eventf formats the message", func() {
		erl.Eventf(pod, corev1.EventTypeWarning, "Reason", "failed %d times", 3)

		Expect(logger.messages).To(Equal([]string{"failed 3 times"}))
		Expect(recorder.Events).To(Receive(Equal("Warning Reason failed 3 times")))
	})
})
