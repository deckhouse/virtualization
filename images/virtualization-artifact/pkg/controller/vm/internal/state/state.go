/*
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
*/

package state

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	kvvmutil "github.com/deckhouse/virtualization-controller/pkg/common/kvvm"
	"github.com/deckhouse/virtualization-controller/pkg/common/network"
	"github.com/deckhouse/virtualization-controller/pkg/common/nodeaffinity"
	"github.com/deckhouse/virtualization-controller/pkg/common/object"
	commonvd "github.com/deckhouse/virtualization-controller/pkg/common/vd"
	"github.com/deckhouse/virtualization-controller/pkg/controller/indexer"
	"github.com/deckhouse/virtualization-controller/pkg/controller/powerstate"
	"github.com/deckhouse/virtualization-controller/pkg/controller/reconciler"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

type VirtualMachineState interface {
	Client() client.Client
	VirtualMachine() *reconciler.Resource[*v1alpha2.VirtualMachine, v1alpha2.VirtualMachineStatus]
	KVVM(ctx context.Context) (*virtv1.VirtualMachine, error)
	KVVMI(ctx context.Context) (*virtv1.VirtualMachineInstance, error)
	Pods(ctx context.Context) (*corev1.PodList, error)
	Pod(ctx context.Context) (*corev1.Pod, error)
	VirtualDisk(ctx context.Context, name string) (*v1alpha2.VirtualDisk, error)
	VirtualImage(ctx context.Context, name string) (*v1alpha2.VirtualImage, error)
	ClusterVirtualImage(ctx context.Context, name string) (*v1alpha2.ClusterVirtualImage, error)
	VirtualDisksByName(ctx context.Context) (map[string]*v1alpha2.VirtualDisk, error)
	VirtualImagesByName(ctx context.Context) (map[string]*v1alpha2.VirtualImage, error)
	ClusterVirtualImagesByName(ctx context.Context) (map[string]*v1alpha2.ClusterVirtualImage, error)
	VirtualMachineBlockDeviceAttachments(ctx context.Context) (map[v1alpha2.VMBDAObjectRef][]*v1alpha2.VirtualMachineBlockDeviceAttachment, error)
	IPAddress(ctx context.Context) (*v1alpha2.VirtualMachineIPAddress, error)
	VirtualMachineMACAddresses(ctx context.Context) ([]*v1alpha2.VirtualMachineMACAddress, error)
	Class(ctx context.Context) (*v1alpha2.VirtualMachineClass, error)
	VMOPs(ctx context.Context) ([]*v1alpha2.VirtualMachineOperation, error)
	Shared(fn func(s *Shared))
	ReadWriteOnceVirtualDisks(ctx context.Context) ([]*v1alpha2.VirtualDisk, error)
	PVNodeAffinityTerms(ctx context.Context) (terms, stayingTerms []corev1.NodeSelectorTerm, err error)
	USBDevice(ctx context.Context, name string) (*v1alpha2.USBDevice, error)
	PCIDevicesByName(ctx context.Context) (map[string]*v1alpha2.PCIDevice, error)
	USBDevicesByName(ctx context.Context) (map[string]*v1alpha2.USBDevice, error)
	UsesVMIP(ctx context.Context) (bool, error)
	MainInterfaceSpecEnabled(ctx context.Context) (bool, error)
}

func New(c client.Client, vm *reconciler.Resource[*v1alpha2.VirtualMachine, v1alpha2.VirtualMachineStatus]) VirtualMachineState {
	state := &state{client: c, vm: vm}
	state.fill()

	return state
}

type Shared struct {
	ShutdownInfo powerstate.ShutdownInfo
}

type state struct {
	client client.Client
	vm     *reconciler.Resource[*v1alpha2.VirtualMachine, v1alpha2.VirtualMachineStatus]
	shared Shared
	bdRefs []blockDeviceRef
	// Answers computed once per reconcile; nil until asked.
	usesVMIP                 *bool
	mainInterfaceSpecEnabled *bool

	pvNodeAffinity *pvNodeAffinity
}

// pvNodeAffinity holds the answer of PVNodeAffinityTerms for the reconcile this state was created
// for. Collecting it walks every block device of the machine down to its persistent volume, and
// more than one handler needs it, while a state does not outlive a single reconcile.
type pvNodeAffinity struct {
	terms        []corev1.NodeSelectorTerm
	stayingTerms []corev1.NodeSelectorTerm
	err          error
}

type blockDeviceRef struct {
	Name string
	Kind v1alpha2.BlockDeviceKind
}

func (s *state) fill() {
	mapRefs := make(map[blockDeviceRef]struct{})

	for _, bd := range s.vm.Current().Spec.BlockDeviceRefs {
		mapRefs[blockDeviceRef{Name: bd.Name, Kind: bd.Kind}] = struct{}{}
	}

	for _, bd := range s.vm.Current().Status.BlockDeviceRefs {
		mapRefs[blockDeviceRef{Name: bd.Name, Kind: bd.Kind}] = struct{}{}
	}

	s.bdRefs = make([]blockDeviceRef, 0, len(mapRefs))
	for ref := range mapRefs {
		s.bdRefs = append(s.bdRefs, ref)
	}
}

func (s *state) Client() client.Client {
	return s.client
}

func (s *state) Shared(fn func(s *Shared)) {
	fn(&s.shared)
}

func (s *state) VirtualMachine() *reconciler.Resource[*v1alpha2.VirtualMachine, v1alpha2.VirtualMachineStatus] {
	return s.vm
}

// UsesVMIP is computed once per reconcile: every handler acts on the same answer.
func (s *state) UsesVMIP(ctx context.Context) (bool, error) {
	if s.usesVMIP != nil {
		return *s.usesVMIP, nil
	}

	usesVMIP, err := network.UsesVMIP(ctx, s.client, s.vm.Current())
	if err != nil {
		return false, err
	}

	s.usesVMIP = &usesVMIP

	return usesVMIP, nil
}

// MainInterfaceSpecEnabled is computed once per reconcile: every handler acts on the same answer.
func (s *state) MainInterfaceSpecEnabled(ctx context.Context) (bool, error) {
	if s.mainInterfaceSpecEnabled != nil {
		return *s.mainInterfaceSpecEnabled, nil
	}

	kvvm, err := s.KVVM(ctx)
	if err != nil {
		return false, err
	}

	usesVMIP, err := s.UsesVMIP(ctx)
	if err != nil {
		return false, err
	}

	enabled, err := network.MainInterfaceSpecEnabled(ctx, s.client, usesVMIP, kvvm)
	if err != nil {
		return false, err
	}

	s.mainInterfaceSpecEnabled = &enabled

	return enabled, nil
}

func (s *state) KVVM(ctx context.Context) (*virtv1.VirtualMachine, error) {
	kvvm, err := object.FetchObject(ctx, s.vm.Name(), s.client, &virtv1.VirtualMachine{})
	if err != nil {
		return nil, fmt.Errorf("failed to fetch KVVM: %w", err)
	}

	return kvvm, nil
}

func (s *state) KVVMI(ctx context.Context) (*virtv1.VirtualMachineInstance, error) {
	kvvmi, err := object.FetchObject(ctx, s.vm.Name(), s.client, &virtv1.VirtualMachineInstance{})
	if err != nil {
		return nil, fmt.Errorf("failed to fetch KVVMI: %w", err)
	}

	return kvvmi, nil
}

func (s *state) Pods(ctx context.Context) (*corev1.PodList, error) {
	podList := corev1.PodList{}

	err := s.client.List(ctx, &podList, &client.ListOptions{
		Namespace:     s.vm.Current().GetNamespace(),
		LabelSelector: labels.SelectorFromSet(map[string]string{virtv1.DeprecatedVirtualMachineNameLabel: s.vm.Current().GetName()}),
	})
	if err != nil && !k8serrors.IsNotFound(err) {
		return nil, fmt.Errorf("unable to list virt-launcher Pod for KubeVirt VM %q: %w", s.vm.Current().GetName(), err)
	}

	return &podList, nil
}

func (s *state) Pod(ctx context.Context) (*corev1.Pod, error) {
	pods, err := s.Pods(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch pod for VirtualMachine %q: %w", s.vm.Current().GetName(), err)
	}

	kvvmi, err := s.KVVMI(ctx)
	if err != nil {
		return nil, err
	}

	var pod *corev1.Pod
	if len(pods.Items) > 0 {
		pod = kvvmutil.GetVMPod(kvvmi, pods)
	}

	return pod, nil
}

func (s *state) VirtualMachineBlockDeviceAttachments(ctx context.Context) (map[v1alpha2.VMBDAObjectRef][]*v1alpha2.VirtualMachineBlockDeviceAttachment, error) {
	var vmbdas v1alpha2.VirtualMachineBlockDeviceAttachmentList

	err := s.client.List(ctx, &vmbdas, &client.ListOptions{
		Namespace: s.vm.Name().Namespace,
	})
	if err != nil {
		return nil, err
	}

	vmbdasByRef := make(map[v1alpha2.VMBDAObjectRef][]*v1alpha2.VirtualMachineBlockDeviceAttachment)

	for _, vmbda := range vmbdas.Items {
		if vmbda.Spec.VirtualMachineName != s.vm.Name().Name {
			continue
		}

		key := v1alpha2.VMBDAObjectRef{
			Kind: vmbda.Spec.BlockDeviceRef.Kind,
			Name: vmbda.Spec.BlockDeviceRef.Name,
		}

		vmbdasByRef[key] = append(vmbdasByRef[key], &vmbda)
	}

	return vmbdasByRef, nil
}

func (s *state) VirtualDisk(ctx context.Context, name string) (*v1alpha2.VirtualDisk, error) {
	return object.FetchObject(ctx, types.NamespacedName{
		Name:      name,
		Namespace: s.vm.Current().GetNamespace(),
	}, s.client, &v1alpha2.VirtualDisk{})
}

func (s *state) VirtualImage(ctx context.Context, name string) (*v1alpha2.VirtualImage, error) {
	return object.FetchObject(ctx, types.NamespacedName{
		Name:      name,
		Namespace: s.vm.Current().GetNamespace(),
	}, s.client, &v1alpha2.VirtualImage{})
}

func (s *state) ClusterVirtualImage(ctx context.Context, name string) (*v1alpha2.ClusterVirtualImage, error) {
	return object.FetchObject(ctx, types.NamespacedName{
		Name: name,
	}, s.client, &v1alpha2.ClusterVirtualImage{})
}

func (s *state) VirtualDisksByName(ctx context.Context) (map[string]*v1alpha2.VirtualDisk, error) {
	vdByName := make(map[string]*v1alpha2.VirtualDisk)

	for _, bd := range s.bdRefs {
		switch bd.Kind {
		case v1alpha2.DiskDevice:
			vd, err := object.FetchObject(ctx, types.NamespacedName{
				Name:      bd.Name,
				Namespace: s.vm.Current().GetNamespace(),
			}, s.client, &v1alpha2.VirtualDisk{})
			if err != nil {
				return nil, fmt.Errorf("unable to get virtual disk %q: %w", bd.Name, err)
			}

			if vd == nil {
				continue
			}

			vdByName[bd.Name] = vd
		default:
			continue
		}
	}

	return vdByName, nil
}

func (s *state) VirtualImagesByName(ctx context.Context) (map[string]*v1alpha2.VirtualImage, error) {
	viByName := make(map[string]*v1alpha2.VirtualImage)

	for _, bd := range s.bdRefs {
		switch bd.Kind {
		case v1alpha2.ImageDevice:
			vi, err := object.FetchObject(ctx, types.NamespacedName{
				Name:      bd.Name,
				Namespace: s.vm.Current().GetNamespace(),
			}, s.client, &v1alpha2.VirtualImage{})
			if err != nil {
				return nil, fmt.Errorf("unable to get VI %q: %w", bd.Name, err)
			}

			if vi == nil {
				continue
			}

			viByName[bd.Name] = vi
		default:
			continue
		}
	}

	return viByName, nil
}

func (s *state) ClusterVirtualImagesByName(ctx context.Context) (map[string]*v1alpha2.ClusterVirtualImage, error) {
	cviByName := make(map[string]*v1alpha2.ClusterVirtualImage)

	for _, bd := range s.bdRefs {
		switch bd.Kind {
		case v1alpha2.ClusterImageDevice:
			cvi, err := object.FetchObject(ctx, types.NamespacedName{
				Name:      bd.Name,
				Namespace: s.vm.Current().GetNamespace(),
			}, s.client, &v1alpha2.ClusterVirtualImage{})
			if err != nil {
				return nil, fmt.Errorf("unable to get CVI %q: %w", bd.Name, err)
			}

			if cvi == nil {
				continue
			}

			cviByName[bd.Name] = cvi
		default:
			continue
		}
	}

	return cviByName, nil
}

func (s *state) VirtualMachineMACAddresses(ctx context.Context) ([]*v1alpha2.VirtualMachineMACAddress, error) {
	var vmmacs []*v1alpha2.VirtualMachineMACAddress
	// A VirtualMachineMACAddress referenced in the spec is also labeled with the virtual machine UID,
	// so it may be found by both lookups below: keep track of the added names to avoid counting it twice.
	added := make(map[string]struct{})

	for _, ns := range s.vm.Current().Spec.Networks {
		if ns.VirtualMachineMACAddressName == "" {
			continue
		}

		vmmacKey := types.NamespacedName{Name: ns.VirtualMachineMACAddressName, Namespace: s.vm.Current().GetNamespace()}

		vmmac, err := object.FetchObject(ctx, vmmacKey, s.client, &v1alpha2.VirtualMachineMACAddress{})
		if err != nil {
			return nil, fmt.Errorf("failed to fetch VirtualMachineMACAddress: %w", err)
		}

		if vmmac == nil {
			continue
		}

		if _, ok := added[vmmac.GetName()]; ok {
			continue
		}

		added[vmmac.GetName()] = struct{}{}
		vmmacs = append(vmmacs, vmmac)
	}

	vmmacList := &v1alpha2.VirtualMachineMACAddressList{}

	err := s.client.List(ctx, vmmacList, &client.ListOptions{
		Namespace:     s.vm.Current().GetNamespace(),
		LabelSelector: labels.SelectorFromSet(map[string]string{annotations.LabelVirtualMachineUID: string(s.vm.Current().GetUID())}),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list VirtualMachineMACAddress: %w", err)
	}

	for i := range vmmacList.Items {
		vmmac := &vmmacList.Items[i]
		if _, ok := added[vmmac.GetName()]; ok {
			continue
		}

		added[vmmac.GetName()] = struct{}{}
		vmmacs = append(vmmacs, vmmac)
	}

	return vmmacs, nil
}

func (s *state) IPAddress(ctx context.Context) (*v1alpha2.VirtualMachineIPAddress, error) {
	vmipName := s.vm.Current().Spec.VirtualMachineIPAddress
	if vmipName == "" {
		vmipList := &v1alpha2.VirtualMachineIPAddressList{}

		err := s.client.List(ctx, vmipList, &client.ListOptions{
			Namespace:     s.vm.Current().GetNamespace(),
			LabelSelector: labels.SelectorFromSet(map[string]string{annotations.LabelVirtualMachineUID: string(s.vm.Current().GetUID())}),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list VirtualMachineIPAddress: %w", err)
		}

		if len(vmipList.Items) == 0 {
			// TODO add search for resource by owner ref
			return nil, nil
		}

		return &vmipList.Items[0], nil
	}

	vmipKey := types.NamespacedName{Name: vmipName, Namespace: s.vm.Current().GetNamespace()}

	ipAddress, err := object.FetchObject(ctx, vmipKey, s.client, &v1alpha2.VirtualMachineIPAddress{})
	if err != nil {
		return nil, fmt.Errorf("failed to fetch VirtualMachineIPAddress: %w", err)
	}

	return ipAddress, nil
}

func (s *state) Class(ctx context.Context) (*v1alpha2.VirtualMachineClass, error) {
	className := s.vm.Current().Spec.VirtualMachineClassName
	classKey := types.NamespacedName{Name: className}

	class, err := object.FetchObject(ctx, classKey, s.client, &v1alpha2.VirtualMachineClass{})
	if err != nil {
		return nil, fmt.Errorf("failed to fetch VirtualMachineClass: %w", err)
	}

	return class, nil
}

func (s *state) VMOPs(ctx context.Context) ([]*v1alpha2.VirtualMachineOperation, error) {
	vm := s.vm.Current()
	vmops := &v1alpha2.VirtualMachineOperationList{}

	err := s.client.List(ctx, vmops,
		client.InNamespace(vm.Namespace),
		client.MatchingFields{indexer.IndexFieldVMOPByVM: vm.Name},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to list VirtualMachineOperation: %w", err)
	}

	resultVMOPs := make([]*v1alpha2.VirtualMachineOperation, 0, len(vmops.Items))

	for i := range vmops.Items {
		resultVMOPs = append(resultVMOPs, &vmops.Items[i])
	}

	return resultVMOPs, nil
}

func (s *state) ReadWriteOnceVirtualDisks(ctx context.Context) ([]*v1alpha2.VirtualDisk, error) {
	vdByName, err := s.VirtualDisksByName(ctx)
	if err != nil {
		return nil, err
	}

	var nonMigratableVirtualDisks []*v1alpha2.VirtualDisk

	for _, vd := range vdByName {
		pvcKey := types.NamespacedName{Name: vd.Status.Target.PersistentVolumeClaim, Namespace: vd.Namespace}

		pvc, err := object.FetchObject(ctx, pvcKey, s.client, &corev1.PersistentVolumeClaim{})
		if err != nil {
			return nil, fmt.Errorf("failed to fetch PersistentVolumeClaim: %w", err)
		}

		if pvc == nil {
			nonMigratableVirtualDisks = append(nonMigratableVirtualDisks, vd)
			continue
		}

		rwx := false

		for _, mode := range pvc.Spec.AccessModes {
			if mode == corev1.ReadWriteMany {
				rwx = true
				break
			}
		}

		if !rwx {
			nonMigratableVirtualDisks = append(nonMigratableVirtualDisks, vd)
		}
	}

	return nonMigratableVirtualDisks, nil
}

// PVNodeAffinityTerms returns the node affinity of the persistent volumes backing the block devices
// of the virtual machine.
//
// terms pins the machine to the nodes where all of its volumes are available. stayingTerms holds the
// same for the volumes that stay where they are while the machine migrates: volume migration replaces
// the claim of a VirtualDisk only (see ApplyMigrationVolumes), so the volume of an image keeps the
// machine on its node even when its disks travel along.
//
// The answer is collected once per reconcile and shared by the handlers that ask for it, so the
// terms it returns are to be read, not changed.
func (s *state) PVNodeAffinityTerms(ctx context.Context) (terms, stayingTerms []corev1.NodeSelectorTerm, err error) {
	if s.pvNodeAffinity == nil {
		terms, stayingTerms, err = s.collectPVNodeAffinityTerms(ctx)
		s.pvNodeAffinity = &pvNodeAffinity{terms: terms, stayingTerms: stayingTerms, err: err}
	}

	return s.pvNodeAffinity.terms, s.pvNodeAffinity.stayingTerms, s.pvNodeAffinity.err
}

func (s *state) collectPVNodeAffinityTerms(ctx context.Context) (terms, stayingTerms []corev1.NodeSelectorTerm, err error) {
	refs, err := s.collectBlockDeviceRefs(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("collect block device refs: %w", err)
	}

	vmMigrating, err := s.isVolumeMigrating(ctx, refs)
	if err != nil {
		return nil, nil, err
	}

	var perPVTerms, stayingPerPVTerms [][]corev1.NodeSelectorTerm

	namespace := s.vm.Current().GetNamespace()

	for _, ref := range refs {
		pvcName, err := s.resolvePVCName(ctx, ref.Kind, ref.Name, vmMigrating)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve PVC name for %s/%s: %w", ref.Kind, ref.Name, err)
		}

		if pvcName == "" {
			continue
		}

		refTerms, err := s.pvNodeAffinityTermsForPVC(ctx, ref.Kind, ref.Name, pvcName, namespace)
		if err != nil {
			return nil, nil, fmt.Errorf("get PV node affinity for PVC %s: %w", pvcName, err)
		}

		if refTerms == nil {
			continue
		}

		perPVTerms = append(perPVTerms, refTerms)
		if ref.Kind != v1alpha2.DiskDevice {
			stayingPerPVTerms = append(stayingPerPVTerms, refTerms)
			continue
		}

		// The disk travels along with the machine, so its current node says nothing about where the
		// machine may go. Its storage class still does: the volume of the target is provisioned on
		// the nodes that class lives on, and the pod of the migration carries those same nodes.
		scTerms, err := s.nodeAffinityTermsFromStorageClassOf(ctx, ref, pvcName)
		if err != nil {
			return nil, nil, fmt.Errorf("get storage class node affinity for %s/%s: %w", ref.Kind, ref.Name, err)
		}

		if scTerms != nil {
			stayingPerPVTerms = append(stayingPerPVTerms, scTerms)
		}
	}

	return nodeaffinity.IntersectTerms(perPVTerms), nodeaffinity.IntersectTerms(stayingPerPVTerms), nil
}

func (s *state) isVolumeMigrating(ctx context.Context, refs []blockDeviceRef) (bool, error) {
	for _, ref := range refs {
		if ref.Kind != v1alpha2.DiskDevice {
			continue
		}

		vd, err := s.VirtualDisk(ctx, ref.Name)
		if err != nil {
			return false, err
		}

		if vd == nil {
			continue
		}

		if commonvd.IsMigrating(vd) {
			return true, nil
		}
	}

	return false, nil
}

func (s *state) collectBlockDeviceRefs(ctx context.Context) ([]blockDeviceRef, error) {
	seen := make(map[blockDeviceRef]struct{})

	var refs []blockDeviceRef

	for _, bd := range s.vm.Current().Spec.BlockDeviceRefs {
		ref := blockDeviceRef{Name: bd.Name, Kind: bd.Kind}
		if _, ok := seen[ref]; !ok {
			seen[ref] = struct{}{}
			refs = append(refs, ref)
		}
	}

	var vmbdaList v1alpha2.VirtualMachineBlockDeviceAttachmentList

	err := s.client.List(ctx, &vmbdaList,
		client.InNamespace(s.vm.Current().GetNamespace()),
		client.MatchingFields{indexer.IndexFieldVMBDAByVM: s.vm.Current().GetName()},
	)
	if err != nil {
		return nil, fmt.Errorf("list VMBDAs: %w", err)
	}

	for _, vmbda := range vmbdaList.Items {
		if vmbda.Status.Phase == v1alpha2.BlockDeviceAttachmentPhaseTerminating || vmbda.DeletionTimestamp != nil {
			continue
		}

		ref := blockDeviceRef{
			Name: vmbda.Spec.BlockDeviceRef.Name,
			Kind: v1alpha2.BlockDeviceKind(vmbda.Spec.BlockDeviceRef.Kind),
		}
		if _, ok := seen[ref]; !ok {
			seen[ref] = struct{}{}
			refs = append(refs, ref)
		}
	}

	return refs, nil
}

func (s *state) resolvePVCName(ctx context.Context, kind v1alpha2.BlockDeviceKind, name string, vmMigrating bool) (string, error) {
	switch kind {
	case v1alpha2.DiskDevice:
		vd, err := s.VirtualDisk(ctx, name)
		if err != nil {
			return "", err
		}

		if vd == nil {
			return "", nil
		}

		if vmMigrating {
			return vd.Status.MigrationState.TargetPVC, nil
		}

		return vd.Status.Target.PersistentVolumeClaim, nil
	case v1alpha2.ImageDevice:
		vi, err := s.VirtualImage(ctx, name)
		if err != nil {
			return "", err
		}

		if vi == nil {
			return "", nil
		}

		if vi.Spec.Storage != v1alpha2.StorageKubernetes && vi.Spec.Storage != v1alpha2.StoragePersistentVolumeClaim {
			return "", nil
		}

		return vi.Status.Target.PersistentVolumeClaim, nil
	default:
		return "", nil
	}
}

func (s *state) resolveStorageClassName(ctx context.Context, kind v1alpha2.BlockDeviceKind, name, pvcName string) (string, error) {
	switch kind {
	case v1alpha2.DiskDevice:
		vd, err := s.VirtualDisk(ctx, name)
		if err != nil {
			return "", err
		}

		if vd == nil {
			return "", nil
		}
		// During migration, status.StorageClassName can still point to the old PVC's class.
		// Avoid using it for the target PVC; rely on target PVC fields instead.
		if commonvd.IsMigrating(vd) && vd.Status.MigrationState.TargetPVC == pvcName {
			return "", nil
		}

		return commonvd.ResolveStorageClassName(ctx, vd, nil)
	case v1alpha2.ImageDevice:
		vi, err := s.VirtualImage(ctx, name)
		if err != nil {
			return "", err
		}

		if vi == nil {
			return "", nil
		}

		if vi.Status.StorageClassName != "" {
			return vi.Status.StorageClassName, nil
		}

		if vi.Spec.PersistentVolumeClaim.StorageClass != nil {
			return *vi.Spec.PersistentVolumeClaim.StorageClass, nil
		}

		return "", nil
	default:
		return "", nil
	}
}

func (s *state) pvNodeAffinityTermsForPVC(ctx context.Context, kind v1alpha2.BlockDeviceKind, name, pvcName, namespace string) ([]corev1.NodeSelectorTerm, error) {
	pvc, err := object.FetchObject(ctx, types.NamespacedName{
		Name: pvcName, Namespace: namespace,
	}, s.client, &corev1.PersistentVolumeClaim{})
	if err != nil {
		return nil, err
	}

	if pvc == nil {
		return nil, nil
	}

	if pvc.Spec.VolumeName != "" {
		return s.nodeAffinityTermsFromBoundPV(ctx, pvc.Spec.VolumeName)
	}

	return s.nodeAffinityTermsFromUnboundPVC(ctx, kind, name, pvcName, pvc)
}

func (s *state) nodeAffinityTermsFromBoundPV(ctx context.Context, pvName string) ([]corev1.NodeSelectorTerm, error) {
	pv, err := object.FetchObject(ctx, types.NamespacedName{
		Name: pvName,
	}, s.client, &corev1.PersistentVolume{})
	if err != nil {
		return nil, err
	}

	if pv == nil {
		return nil, nil
	}

	if pv.Spec.NodeAffinity != nil && pv.Spec.NodeAffinity.Required != nil && len(pv.Spec.NodeAffinity.Required.NodeSelectorTerms) > 0 {
		return pv.Spec.NodeAffinity.Required.NodeSelectorTerms, nil
	}

	return nil, nil
}

// nodeAffinityTermsFromUnboundPVC determines node affinity for an unbound PVC by:
// 1. Looking for pre-provisioned Available PVs (static provisioning case).
// 2. If none found, deriving topology from StorageClass + LVMVolumeGroup (dynamic provisioning case).
func (s *state) nodeAffinityTermsFromUnboundPVC(ctx context.Context, kind v1alpha2.BlockDeviceKind, name, pvcName string, pvc *corev1.PersistentVolumeClaim) ([]corev1.NodeSelectorTerm, error) {
	storageClassName, err := s.resolveStorageClassName(ctx, kind, name, pvcName)
	if err != nil {
		return nil, fmt.Errorf("resolve StorageClass for %s/%s: %w", kind, name, err)
	}
	// During migration we intentionally do not trust VD status storage class for target PVC,
	// because it can still point to the source PVC class while the source VM pod is running.
	// In this case use target PVC storage class if it is already set.
	if storageClassName == "" && pvc.Spec.StorageClassName != nil {
		storageClassName = *pvc.Spec.StorageClassName
	}

	if storageClassName == "" {
		return nil, nil
	}

	var pvList corev1.PersistentVolumeList
	if err := s.client.List(ctx, &pvList, client.MatchingFields{indexer.IndexFieldPVByStorageClass: storageClassName}); err != nil {
		return nil, fmt.Errorf("list PVs: %w", err)
	}

	var allTerms []corev1.NodeSelectorTerm

	for i := range pvList.Items {
		pv := &pvList.Items[i]
		if pv.Status.Phase != corev1.VolumeAvailable {
			continue
		}

		// A freshly provisioned PV is Available for a moment while already reserved for another claim.
		if ref := pv.Spec.ClaimRef; ref != nil && (ref.Name != pvc.Name || ref.Namespace != pvc.Namespace) {
			continue
		}

		if pv.Spec.StorageClassName != storageClassName {
			continue
		}

		if pv.Spec.NodeAffinity == nil || pv.Spec.NodeAffinity.Required == nil {
			continue
		}

		allTerms = append(allTerms, pv.Spec.NodeAffinity.Required.NodeSelectorTerms...)
	}

	if len(allTerms) > 0 {
		return allTerms, nil
	}

	return s.nodeAffinityTermsFromStorageClassTopology(ctx, storageClassName)
}

const (
	localCSIProvisioner  = "local.csi.storage.deckhouse.io"
	lvmVolumeGroupsParam = "local.csi.storage.deckhouse.io/lvm-volume-groups"
)

// nodeAffinityTermsFromStorageClassTopology resolves node topology for dynamic provisioning
// by reading the StorageClass parameters and looking up LVMVolumeGroup resources to determine
// which nodes can provision volumes for this StorageClass.
// nodeAffinityTermsFromStorageClassOf returns the nodes the storage class of a block device lives
// on, as node affinity terms. An empty result means the class restricts nothing, which is the case
// for every class but a local one.
func (s *state) nodeAffinityTermsFromStorageClassOf(ctx context.Context, ref blockDeviceRef, pvcName string) ([]corev1.NodeSelectorTerm, error) {
	storageClassName, err := s.resolveStorageClassName(ctx, ref.Kind, ref.Name, pvcName)
	if err != nil {
		return nil, fmt.Errorf("resolve StorageClass: %w", err)
	}

	if storageClassName == "" {
		return nil, nil
	}

	return s.nodeAffinityTermsFromStorageClassTopology(ctx, storageClassName)
}

func (s *state) nodeAffinityTermsFromStorageClassTopology(ctx context.Context, storageClassName string) ([]corev1.NodeSelectorTerm, error) {
	sc, err := object.FetchObject(ctx, types.NamespacedName{Name: storageClassName}, s.client, &storagev1.StorageClass{})
	if err != nil {
		return nil, fmt.Errorf("get StorageClass %s: %w", storageClassName, err)
	}

	if sc == nil || sc.Provisioner != localCSIProvisioner {
		return nil, nil
	}

	lvgParam, ok := sc.Parameters[lvmVolumeGroupsParam]
	if !ok || lvgParam == "" {
		return nil, nil
	}

	var lvgs []struct {
		Name string `json:"name"`
	}
	if err := yaml.Unmarshal([]byte(lvgParam), &lvgs); err != nil {
		return nil, err
	}

	var nodeNames []string

	for _, lvg := range lvgs {
		nodeName, err := s.getNodeNameFromLVMVolumeGroup(ctx, lvg.Name)
		if err != nil {
			return nil, err
		}

		if nodeName != "" {
			nodeNames = append(nodeNames, nodeName)
		}
	}

	if len(nodeNames) == 0 {
		return nil, nil
	}

	return []corev1.NodeSelectorTerm{{
		MatchExpressions: []corev1.NodeSelectorRequirement{{
			Key:      corev1.LabelHostname,
			Operator: corev1.NodeSelectorOpIn,
			Values:   nodeNames,
		}},
	}}, nil
}

var lvmVolumeGroupGVK = schema.GroupVersionKind{
	Group:   "storage.deckhouse.io",
	Version: "v1alpha1",
	Kind:    "LVMVolumeGroup",
}

func (s *state) getNodeNameFromLVMVolumeGroup(ctx context.Context, name string) (string, error) {
	lvg := &unstructured.Unstructured{}
	lvg.SetGroupVersionKind(lvmVolumeGroupGVK)

	err := s.client.Get(ctx, types.NamespacedName{Name: name}, lvg)
	if err != nil {
		if k8serrors.IsNotFound(err) {
			return "", nil
		}

		return "", fmt.Errorf("get LVMVolumeGroup %s: %w", name, err)
	}

	nodeName, _, _ := unstructured.NestedString(lvg.Object, "spec", "local", "nodeName")

	return nodeName, nil
}

func (s *state) PCIDevicesByName(ctx context.Context) (map[string]*v1alpha2.PCIDevice, error) {
	pciDevicesByName := make(map[string]*v1alpha2.PCIDevice)

	for _, pciDeviceRef := range s.vm.Current().Spec.PCIDevices {
		pciDevice, err := object.FetchObject(ctx, types.NamespacedName{
			Name:      pciDeviceRef.Name,
			Namespace: s.vm.Current().GetNamespace(),
		}, s.client, &v1alpha2.PCIDevice{})
		if err != nil {
			return nil, fmt.Errorf("unable to get PCI device %q: %w", pciDeviceRef.Name, err)
		}

		if pciDevice == nil {
			continue
		}

		pciDevicesByName[pciDeviceRef.Name] = pciDevice
	}

	return pciDevicesByName, nil
}

func (s *state) USBDevice(ctx context.Context, name string) (*v1alpha2.USBDevice, error) {
	return object.FetchObject(ctx, types.NamespacedName{
		Name:      name,
		Namespace: s.vm.Current().GetNamespace(),
	}, s.client, &v1alpha2.USBDevice{})
}

func (s *state) USBDevicesByName(ctx context.Context) (map[string]*v1alpha2.USBDevice, error) {
	usbDevicesByName := make(map[string]*v1alpha2.USBDevice)

	for _, usbDeviceRef := range s.vm.Current().Spec.USBDevices {
		usbDevice, err := s.USBDevice(ctx, usbDeviceRef.Name)
		if err != nil {
			return nil, fmt.Errorf("unable to get USB device %q: %w", usbDeviceRef.Name, err)
		}

		if usbDevice == nil {
			continue
		}

		usbDevicesByName[usbDeviceRef.Name] = usbDevice
	}

	return usbDevicesByName, nil
}
