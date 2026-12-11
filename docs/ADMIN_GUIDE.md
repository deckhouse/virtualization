---
title: "Admin guide"
weight: 40
---

This guide describes how to configure the `virtualization` module and manage its cluster-wide resources.

Administrator permissions also cover project resources, which are described in the [user guide](./user_guide.html).

## Module parameters

You configure the `virtualization` module in the [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig) resource. The following example sets the Ingress controller class, the image storage, and the subnet for virtual machines:

{{< tabs name="moduleconfig" >}}

{{% tab name="Using the CLI" %}}

Apply the manifest with the required parameters:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: virtualization
spec:
  enabled: true
  version: 1
  settings:
    ingressClass: nginx # Optional parameter.
    dvcr:
      storage:
        persistentVolumeClaim:
          size: 50G
          storageClassName: rv-thin-r1
        type: PersistentVolumeClaim
    virtualMachineCIDRs:
      - 10.66.10.0/24
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **System** tab, then to **Deckhouse** → **Modules**.
1. Select the `virtualization` module from the list.
1. In the window that opens, select the **Configuration** tab.
1. To show the settings, click the **Advanced settings** toggle.
1. Set the parameters. The form field names match the parameter names in YAML.
1. Click **Save**.

{{% /tab %}}

{{< /tabs >}}

### Enabling and disabling the module

The [`.spec.enabled`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig-v1alpha1-spec-enabled) parameter controls the module state. Set it to `true` to enable the module, or to `false` to disable it.

Disabling the module stops every system component that creates and runs virtual machines (VMs), so the module can't be disabled by default.
To make it possible, add the `modules.deckhouse.io/allow-disabling` annotation set to `true` to the `virtualization` [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig).

Before disabling the module, prepare the cluster:

1. Delete all module resources, including virtual machines, disks, and images.
1. Verify that no active resources are left in the cluster:

   ```bash
   d8 k get virtualization -A
   d8 k get virtualization-cluster
   ```

Then edit the `virtualization` [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig):

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: virtualization
  annotations:
    modules.deckhouse.io/allow-disabling: "true"
spec:
  enabled: false
  version: 1
  settings:
    # Specify the existing settings.
```

{{< alert level="danger" >}}
If the module resources aren't deleted, disabling the module can lead to data loss.
{{< /alert >}}

### Configuration version

The [`.spec.version`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig-v1alpha1-spec-version) parameter defines the settings schema version. The parameter structure can change between versions; for the current values, see the [module settings](./configuration.html).

### Ingress settings

Virtual machine images are uploaded to the cluster through an [Ingress controller](/modules/ingress-nginx/), whose class is defined by the [`.spec.settings.ingressClass`](configuration.html#parameters-ingressclass) parameter.
The parameter is optional: if you leave it unset, the module uses the global value from the Deckhouse Platform (DP) configuration.
Set it only when image upload requires a separate Ingress controller.

Example:

```yaml
spec:
  settings:
    ingressClass: nginx
```

{{< alert level="info" >}}
Large virtual machine images take a long time to upload over a slow connection, and restarting or updating the Ingress controller interrupts the upload.
To avoid this, increase the worker shutdown timeout in the [IngressNginxController](/modules/ingress-nginx/cr.html#ingressnginxcontroller) resource.

Example:

```yaml
apiVersion: deckhouse.io/v1
kind: IngressNginxController
metadata:
  name: nginx
spec:
  config:
    worker-shutdown-timeout: 1800s  # 30 minutes or more, if required.
```

{{< /alert >}}

### Network settings

The [`.spec.settings.virtualMachineCIDRs`](configuration.html#parameters-virtualmachinecidrs) block lists the subnets in CIDR notation from which DP assigns IP addresses to virtual machines, either automatically or on request.
Specify the subnet start address aligned to the mask, for example `192.168.1.192/27`, not an arbitrary address from the range.

Example:

```yaml
spec:
  settings:
    virtualMachineCIDRs:
      - 10.66.10.0/24
      - 10.66.20.0/24
      - 10.77.20.0/16
```

The first and the last address of each subnet are reserved and never assigned to virtual machines. For example, in the `10.66.10.0/24` subnet, the `10.66.10.0` and `10.66.10.255` addresses are unavailable.

You can leave the block unset. The module still starts, but you can no longer work with virtual machine addresses:

- You can't create or use the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource.
- A virtual machine can't request the `Main` network in the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) parameter.
- The [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) parameter of a virtual machine can't be empty.

{{< alert level="warning" >}}
The subnets in the [`.spec.settings.virtualMachineCIDRs`](configuration.html#parameters-virtualmachinecidrs) block must not overlap with the cluster node subnets, the service subnet, or the pod subnet (`podCIDR`).

You can't delete a subnet while a [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource holds an address from it. You can clear the block entirely only when no such resource is left in the cluster. To release an address, move the VM that uses this resource to an additional network in the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) parameter.
{{< /alert >}}

#### Main network addresses served by the sdn module

A VM gets its main network address using an [IPAddress](/modules/sdn/cr.html#ipaddress) resource of the [`sdn`](/modules/sdn/) module, the one that also addresses additional networks. The former [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) and [VirtualMachineIPAddressLease](cr.html#virtualmachineipaddresslease) resources are deprecated, and running VMs move to the new mechanism without changing their addresses and without a restart.

You don't have to define the subnets for the new mechanism separately. DP creates the `d8-virtualization` address pool from the [`.spec.settings.virtualMachineCIDRs`](configuration.html#parameters-virtualmachinecidrs) block and keeps it up to date, so the block stays the only place where VM subnets are defined. If another pool already serves the main network, DP doesn't replace it.

The transition starts once the [`sdn`](/modules/sdn/) module serves the main cluster network. Until then, the former resources manage VM addresses. After the transition starts, DP still gives a deprecated [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource to each new VM without the [`ipAddressName`](cr.html#virtualmachine-v1alpha2-spec-networks-ipaddressname) parameter for the `Main` network. DP gives such resources until the [`sdn`](/modules/sdn/) module allocates the addresses of all VirtualMachineIPAddress resources in the cluster. This way, DP prevents the `sdn` module from giving a new VM an address that a running VM already uses. Such a VM moves to an [IPAddress](/modules/sdn/cr.html#ipaddress) resource together with the other VMs. The deprecated resource stays with the VM until the project owner moves the VM manually.

Follow the transition using the `d8_virtualization_deprecated_vmip_count` metric that shows the number of deprecated resources left, broken down by namespace and phase. The `D8VirtualizationDeprecatedVMIPExists` alert fires while such resources are still in the cluster. This doesn't affect how the VMs run.

A deprecated resource stays with every VM that got its address from it: both the VMs that name it in the [`.spec.virtualMachineIPAddressName`](cr.html#virtualmachine-v1alpha2-spec-virtualmachineipaddressname) parameter and the VMs DP created it for. Only a project owner can move such a VM to an [IPAddress](/modules/sdn/cr.html#ipaddress) resource: set the [`ipAddressName`](cr.html#virtualmachine-v1alpha2-spec-networks-ipaddressname) parameter of the `Main` network to the name of the deprecated resource, remove the `.spec.virtualMachineIPAddressName` parameter if it is set, and restart the VM. DP creates an IPAddress resource with this name and address in advance, so the VM address doesn't change. After the restart, the deprecated resource can be deleted.

{{< alert level="warning" >}}
After the transition to addresses served by the `sdn` module, downgrading the module to the previous version isn't supported.
{{< /alert >}}

## Virtual machine image storage

DP stores virtual machine images in an internal container image storage (DVCR) that resides on a persistent volume of the cluster. Images travel from there to virtual machine disks, so the size of the volume determines how many images fit into the cluster.

### Size and storage class

Set the volume size and the storage class in the [`.spec.settings.dvcr.storage`](configuration.html#parameters-dvcr-storage) block. To expand the storage, increase the volume size.

{{< alert level="warning" >}}
After the volume is created, you can't reduce its size or change its storage class.
{{< /alert >}}

### Storage classes for images and disks

The project owner chooses the storage class for an image or a disk. You can limit that choice and set a default class. The [`.spec.settings.virtualImages`](configuration.html#parameters-virtualimages) block covers images, and the [`.spec.settings.virtualDisks`](configuration.html#parameters-virtualdisks) block covers disks.

Example:

```yaml
spec:
  settings:
    virtualImages:
      allowedStorageClassSelector:
        matchNames:
          - sc-1
          - sc-2
      defaultStorageClassName: sc-1
    virtualDisks:
      allowedStorageClassSelector:
        matchNames:
          - sc-3
      defaultStorageClassName: sc-3
```

Both blocks work the same way and both are optional. The `allowedStorageClassSelector.matchNames` parameter lists the classes allowed in the [VirtualImage](cr.html#virtualimage) and [VirtualDisk](cr.html#virtualdisk) specification, and `defaultStorageClassName` sets the class for resources where the [`.spec.persistentVolumeClaim.storageClassName`](cr.html#virtualdisk-v1alpha2-spec-persistentvolumeclaim-storageclassname) parameter isn't set.

### Cleaning up image storage

When images and disks are deleted from the cluster, their data remains in DVCR for some time. To keep the storage from filling up with stale data, DP runs garbage collection on a schedule.
By default, it runs daily at 02:00. To set your own schedule, use the [`.spec.settings.dvcr.gc.schedule`](configuration.html#parameters-dvcr-gc-schedule) parameter in the `virtualization` [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig).

While garbage collection is running, the storage works in read-only mode, so creating images and disks is postponed until it completes.

{{< tabs name="dvcr-gc" >}}

{{% tab name="Using the CLI" %}}

Example configuration with a custom schedule:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: virtualization
spec:
  # ...
  settings:
    dvcr:
      gc:
        schedule: "0 20 * * *"
  # ...
```

To see how much space is occupied and which data will be removed during the next collection, run:

```bash
d8 k -n d8-virtualization exec deploy/dvcr -- dvcr-cleaner gc check
```

Example output:

```console {.nowrap-default}
Found 2 cvi, 5 vi, 1 vd manifests in registry
Found 1 cvi, 5 vi, 11 vd resources in cluster
  Total     Used    Avail     Use%
36.3GiB  13.1GiB  22.4GiB      39%
Images eligible for cleanup:
KIND                   NAMESPACE            NAME
ClusterVirtualImage                         debian-12
VirtualDisk            default              debian-10-root
VirtualImage           default              ubuntu-2404
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **System** tab, then to **Deckhouse** → **Modules**.
1. Select the `virtualization` module from the list.
1. In the window that opens, on the **Configuration** tab, enable the **Advanced settings** toggle.
1. In the **Disk and ISO image storage** block, set the schedule in the **Cleanup schedule in Cron format** field.
1. Click **Save**.

{{% /tab %}}

{{< /tabs >}}

## Snapshots and data transfer

Deckhouse Platform lets project owners take snapshots of VMs and disks, export VMs from the cluster, and import them back. For this, the snapshot modules must run in the cluster, and the disk storages must support snapshots.

{{< alert level="info" >}}
VM snapshots and export require the [`storage-foundation`](/modules/storage-foundation/) and [`state-snapshotter`](/modules/state-snapshotter/) modules, which are enabled by default in the `Default` and `Managed` module bundles. Disable the deprecated [`snapshot-controller`](/modules/snapshot-controller/) module.
{{< /alert >}}

Snapshots taken before the `state-snapshotter` module was enabled can be used for recovery and cloning, but you can't export them from the cluster.

### Storage classes for snapshots

A disk snapshot is taken by the CSI driver of the storage, so the driver must support snapshots. Storages that support snapshots are listed in the [`storage-foundation` module documentation](/modules/storage-foundation/). Also, the storage class must have the `storage.deckhouse.io/volumesnapshotclass` annotation with the name of the VolumeSnapshotClass of this driver, otherwise a disk snapshot fails.

Check the annotation on the storage classes:

```bash
d8 k get storageclass -o custom-columns='NAME:.metadata.name,VOLUME_SNAPSHOT_CLASS:.metadata.annotations.storage\.deckhouse\.io/volumesnapshotclass'
```

If a storage class doesn't have the annotation, list the available snapshot classes and add the annotation with the class that belongs to the same CSI driver:

```bash
d8 k get volumesnapshotclasses
d8 k annotate storageclass <STORAGE_CLASS> storage.deckhouse.io/volumesnapshotclass=<VOLUME_SNAPSHOT_CLASS>
```

Here, `<STORAGE_CLASS>` is the storage class name, and `<VOLUME_SNAPSHOT_CLASS>` is the snapshot class name.

### Data transfer permissions

A user with the `admin` role in the project can export and import disk data. To grant this permission to a user with another role, bind the `d8:namespace-capability:storage-foundation:transfer_volume_data` ClusterRole in the project namespace.

An example of binding the role to a user in the `project` namespace:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: volume-transfer
  namespace: project
subjects:
  - kind: User
    name: <USER_NAME>
    apiGroup: rbac.authorization.k8s.io
roleRef:
  kind: ClusterRole
  name: d8:namespace-capability:storage-foundation:transfer_volume_data
  apiGroup: rbac.authorization.k8s.io
```

Here, `<USER_NAME>` is the user name. In Deckhouse Platform versions 1.76.9–1.77, the `admin` role doesn't grant this permission, so bind the `d8:use:capability:module:storage-foundation:transfer_volume_data` ClusterRole for all users.

## Images

An image holds the contents of a disk that project owners use to create virtual machine disks. A cluster image, [ClusterVirtualImage](cr.html#clustervirtualimage), is available in every namespace and project of the cluster, so an image uploaded once serves all projects at once.

An image appears in the cluster in three steps:

1. The administrator creates a [ClusterVirtualImage](cr.html#clustervirtualimage) resource and specifies a data source in it.
1. DP downloads the image from that source to the internal storage (DVCR).
1. The downloaded image becomes available for creating disks.

The image source can be an HTTP server hosting the image file, a container image registry, or a file on your computer that you upload from the command line. You can also create an image from another image, from a virtual machine disk, or from a disk snapshot.

The `PHASE` column in the `d8 k get cvi` output shows the progress of image creation; for its values, see the [`.status.phase`](cr.html#clustervirtualimage-v1alpha2-status-phase) field. To follow the creation in real time, add the `-w` flag. If an image stays not ready for a long time, check the [`.status.conditions`](cr.html#clustervirtualimage-v1alpha2-status-conditions) block and the `d8 k describe cvi` output for the reason.

Until an image reaches the `Ready` phase, you can change its `.spec` block, and the download restarts after each change. For a ready image, the `.spec` block can no longer be changed. For all image parameters, see [ClusterVirtualImage](cr.html#clustervirtualimage).

### Image types and formats

There are two types of images:

- **ISO image**: An installation image used for the initial installation of an operating system (OS). OS vendors publish such images and use them to install the OS on physical and virtual servers.
- **Disk image with a preinstalled system**: Contains an OS that is already installed and configured, and is ready to work as soon as the virtual machine (VM) is created. Distribution vendors publish such images, or you can build them yourself.

Distribution vendors publish ready-made images with a preinstalled system. The following table lists their download pages and the users configured in those images by default:

<a id="image-resources-table"></a>

| Distribution                                                                      | Default user |
| --------------------------------------------------------------------------------- | ------------ |
| [AlmaLinux](https://almalinux.org/get-almalinux/#Cloud_Images)                    | `almalinux`  |
| [AlpineLinux](https://alpinelinux.org/cloud/)                                     | `alpine`     |
| [AltLinux](https://ftp.altlinux.ru/pub/distributions/ALTLinux/)                   | `altlinux`   |
| [AstraLinux](https://download.astralinux.ru/ui/native/mg-generic/alse/cloudinit/) | `astra`      |
| [CentOS](https://cloud.centos.org/centos/)                                        | `cloud-user` |
| [Debian](https://cdimage.debian.org/images/cloud/)                                | `debian`     |
| [Rocky](https://rockylinux.org/download/)                                         | `rocky`      |
| [Ubuntu](https://cloud-images.ubuntu.com/)                                        | `ubuntu`     |

DP accepts image files in the following formats:

- `qcow2`
- `raw`
- `vmdk`
- `vdi`
- `vhd`
- `vhdx`

You can provide an image compressed with `gz`, `xz`, or `zst`. DP unpacks it during the upload.

DP detects the image type and size on its own and records them in the resource status. There are two sizes, and both appear in the `d8 k get cvi -o wide` output:

- `STOREDSIZE`: The space the image occupies in the storage. For an image uploaded in a compressed form, it's smaller than the unpacked size. Use this column to estimate how much space the images take in DVCR.
- `UNPACKEDSIZE`: The size of the image after unpacking. It defines the minimum size of a disk that can be created from this image.

{{< alert level="info" >}}
When creating a disk from an image, specify a size no smaller than the `UNPACKEDSIZE` value.
If you don't specify a size, the disk is created with exactly the unpacked size of the image.
{{< /alert >}}

### Creating a cluster image from an HTTP server

The simplest way to create an image is to provide a link to a file hosted on an HTTP server.

{{< tabs name="cvi-http" >}}

{{% tab name="Using the CLI" %}}

1. Create a [ClusterVirtualImage](cr.html#clustervirtualimage) resource:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: ClusterVirtualImage
   metadata:
     name: ubuntu-24-04
   spec:
     # Source for the image.
     dataSource:
       type: HTTP
       http:
         url: https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
   EOF
   ```

1. Verify that the image is created:

   ```bash
   d8 k get clustervirtualimage ubuntu-24-04

   # Short form of the command.
   d8 k get cvi ubuntu-24-04
   ```

   Example output:

   ```console
   NAME           PHASE   CDROM   PROGRESS   AGE
   ubuntu-24-04   Ready   false   100%       23h
   ```

To make DP verify the downloaded file against a checksum, add the [`checksum`](cr.html#clustervirtualimage-v1alpha2-spec-datasource-http-checksum) block to the source. If the file doesn't match any of the specified checksums, the image moves to the `Failed` phase.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **System** tab, then to **Virtualization** → **Cluster images**.
1. Click **Create**, then select **By link** in the **Source** block.
1. In the **Image name** field, enter the image name.
1. In the **URL** field, specify the link to the image.
1. Click **Create**.
1. Wait until the image reaches the **Ready** state.

{{% /tab %}}

{{< /tabs >}}

### Creating a cluster image from a container image registry

DP can pull an image from an external container image registry, but the disk file must be located in the container image under the `/disk` path. The following steps show how to prepare such a container image and create a cluster image from it.

{{< tabs name="cvi-registry" >}}

{{% tab name="Using the CLI" %}}

1. Download the image file to your local machine:

   ```bash
   curl -L https://cloud-images.ubuntu.com/minimal/releases/noble/release/ubuntu-24.04-minimal-cloudimg-amd64.img -o ubuntu2404.img
   ```

1. Create a `Dockerfile` with the following contents:

   ```Dockerfile
   FROM scratch
   COPY ubuntu2404.img /disk/ubuntu2404.img
   ```

1. Build the container image. The example uses the [docker.com](https://www.docker.com/) registry, which requires an account and a configured environment:

   ```bash
   docker build -t docker.io/<USERNAME>/ubuntu2404:latest
   ```

   Where `<USERNAME>` is the username you specified when registering in the registry.

1. Push the built container image to the registry:

   ```bash
   docker push docker.io/<USERNAME>/ubuntu2404:latest
   ```

1. Create a [ClusterVirtualImage](cr.html#clustervirtualimage) resource that points to the container image:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: ClusterVirtualImage
   metadata:
     name: ubuntu-2404
   spec:
     dataSource:
       type: ContainerImage
       containerImage:
         image: docker.io/<USERNAME>/ubuntu2404:latest
   EOF
   ```

DP works only with registries that have TLS enabled. If the registry uses its own certificate authority, provide the certificate chain in the [`caBundle`](cr.html#clustervirtualimage-v1alpha2-spec-datasource-containerimage-cabundle) parameter, and take the credentials for a private registry from the secret specified in the `imagePullSecret` parameter.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **System** tab, then to **Virtualization** → **Cluster images**.
1. Click **Create**, then select **From registry** in the **Source** block.
1. In the **Image name** field, enter the image name.
1. In the **Image in container registry** field, specify the link to the image.
1. Click **Create**.
1. Wait until the image reaches the **Ready** state.

{{% /tab %}}

{{< /tabs >}}

### Uploading a cluster image from the command line

If the image file is on your computer, upload it directly. DP creates a temporary upload endpoint for this and waits for the data.

{{< tabs name="cvi-upload" >}}

{{% tab name="Using the CLI" %}}

1. Create a [ClusterVirtualImage](cr.html#clustervirtualimage) resource with the `Upload` source:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: ClusterVirtualImage
   metadata:
     name: some-image
   spec:
     # Image source settings.
     dataSource:
       type: Upload
   EOF
   ```

   The resource moves to the `WaitForUserUpload` phase and is ready to accept the file. Start the upload within 10 minutes, otherwise the resource moves to the `Failed` phase and you have to create it again.

1. Get the addresses that accept the file:

   ```bash
   d8 k get cvi some-image -o jsonpath="{.status.imageUploadURLs}" | jq
   ```

   Example output:

   ```console {.nowrap-default}
   {
     "external":"https://virtualization.example.com/upload/<SECRET_URL>",
     "inCluster":"http://10.222.165.239/upload"
   }
   ```

   Use the `inCluster` address if you upload the file from one of the cluster nodes, and `external` in all other cases.

1. Upload the file to the selected address. The example first downloads the Cirros image and then sends it to the cluster:

   ```bash
   curl -L http://download.cirros-cloud.net/0.5.1/cirros-0.5.1-x86_64-disk.img -o cirros.img
   curl https://virtualization.example.com/upload/<SECRET_URL> --progress-bar -T cirros.img | cat
   ```

   Where `<SECRET_URL>` is the last part of the address from the previous step.

1. Verify that the image has reached the `Ready` phase:

   ```bash
   d8 k get cvi some-image
   ```

   Example output:

   ```console
   NAME         PHASE   CDROM   PROGRESS   AGE
   some-image   Ready   false   100%       1m
   ```

You can also verify the uploaded file against a checksum. To do this, specify the [`checksum`](cr.html#clustervirtualimage-v1alpha2-spec-datasource-upload-checksum) block in the data source.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **System** tab, then to **Virtualization** → **Cluster images**.
1. Click **Create**, then select **Upload** in the **Source** block.
1. In the **Image name** field, enter the image name.
1. In the **Upload file** block, drag the file to the highlighted area or click **select on your computer**.
1. Select the file in the file manager that opens.
1. Click **Create**.
1. Wait until the image reaches the **Ready** state.

{{% /tab %}}

{{< /tabs >}}

## Virtual machine classes

A virtual machine (VM) class defines what the project owner doesn't configure: the virtual CPU model, the allowed combinations of cores and memory, and the nodes where a VM can run. These rules are described by the [VirtualMachineClass](cr.html#virtualmachineclass) resource, which you use to control how project workloads are distributed across cluster nodes.

On the initial installation, the module creates the `generic` class with the Nehalem CPU model. This model is old but supported by any modern CPU, so VMs of this class start on any cluster node and migrate between nodes without restrictions.

{{< alert level="info" >}}
The `generic` class matches a CPU with the smallest instruction set, so it isn't suitable for production workloads.

Once all nodes are added to the cluster and configured, create at least one class with the `Discovery` CPU type. DP selects an instruction set available on all nodes at once, so virtual machines can make fuller use of the CPUs while still being able to migrate between nodes. The instruction set is fixed when the resource is created and doesn't change as nodes are added or removed.

For an example of such a class, see [vCPU Discovery configuration example](#vcpu-discovery-configuration-example).
{{< /alert >}}

Classes exist at the cluster level. To list them, run the following command:

```bash
d8 k get virtualmachineclass
```

Example output:

```console
NAME      PHASE   ISDEFAULT   AGE
generic   Ready               6d1h
```

In any class, you can change everything except the [`.spec.cpu`](cr.html#virtualmachineclass-v1alpha3-spec-cpu) block, because the CPU model is fixed when the resource is created. You can both modify and delete the `generic` class, but it won't be created again, because the module adds it only on the initial installation.

The project owner specifies the class in the [`.spec.virtualMachineClassName`](cr.html#virtualmachine-v1alpha2-spec-virtualmachineclassname) parameter of a virtual machine:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachine
metadata:
  name: linux-vm
spec:
  virtualMachineClassName: generic # Name of the VirtualMachineClass resource.
  # ...
```

### Default VirtualMachineClass

You can designate one of the classes as the default. DP inserts its name into the [`.spec.virtualMachineClassName`](cr.html#virtualmachine-v1alpha2-spec-virtualmachineclassname) parameter if the project owner doesn't specify a class.

The default class is marked with the `virtualmachineclass.virtualization.deckhouse.io/is-default-class` annotation set to `true`. A cluster can have only one such class, so to designate a new one, first remove the annotation from the current one.

Don't add the annotation to the `generic` class, because a module update can remove it. Create your own class and designate it as the default instead.

1. Check which classes exist in the cluster:

   ```bash
   d8 k get vmclass
   ```

   Example output with no default class:

   ```console {.nowrap-default}
   NAME                      PHASE   ISDEFAULT   AGE
   generic                   Ready               1d
   host-passthrough-custom   Ready               1d
   ```

1. Designate the default class:

   ```bash
   d8 k annotate vmclass host-passthrough-custom virtualmachineclass.virtualization.deckhouse.io/is-default-class=true
   ```

1. Verify that the annotation is set:

   ```bash
   d8 k get vmclass
   ```

   Example output:

   ```console {.nowrap-default}
   NAME                      PHASE   ISDEFAULT   AGE
   generic                   Ready               1d
   host-passthrough-custom   Ready   true        1d
   ```

From now on, virtual machines created without a class get the `host-passthrough-custom` class.

### VirtualMachineClass settings

A class consists of three blocks, each responsible for its own group of settings:

{{< tabs name="vmclass-create" >}}

{{% tab name="Using the CLI" %}}

Describe the class in a VirtualMachineClass resource:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineClass
metadata:
  name: <VMCLASS_NAME>
  # The annotation designates the class as the default one. It's optional.
  # annotations:
  #   virtualmachineclass.virtualization.deckhouse.io/is-default-class: "true"
spec:
  # Virtual CPU parameters. The block is required and can't be changed after the resource is created.
  cpu: ...

  # Rules for placing virtual machines on nodes. The block is optional.
  # Changes apply to all VMs of this class.
  nodeSelector: ...

  # Resource allocation policy for virtual machines. The block is optional.
  # Changes apply to all VMs of this class.
  sizingPolicies: ...
```

Where `<VMCLASS_NAME>` is the name of the class you're creating.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **System** tab, then to **Virtualization** → **VM classes**.
1. Click **Create**.
1. In the form that opens, enter the VM class name in the **Name** field.

{{% /tab %}}

{{< /tabs >}}

The blocks are described separately in the following sections.

#### Virtual processor

The [`.spec.cpu`](cr.html#virtualmachineclass-v1alpha3-spec-cpu) block defines the CPU that the guest OS sees. It also determines which nodes a VM can migrate between.

{{< alert level="warning" >}}
The [`.spec.cpu`](cr.html#virtualmachineclass-v1alpha3-spec-cpu) block can't be changed after the resource is created. To use a different CPU, create a new class.
{{< /alert >}}

The following examples cover each CPU type.

- A set of CPU instructions required for a VM. Set with the `Features` type:

  ```yaml
  spec:
    cpu:
      features:
        - vmx
      type: Features
  ```

  To configure the vCPU in the web interface, in the [VM class creation form](#virtualmachineclass-settings):

  1. In the **CPU settings** block, select `Features` in the **Type** field.
  1. In the **Required set of supported instructions** field, select the instructions you need.
  1. Click **Create**.

- A universal CPU for a given set of nodes. Set with the `Discovery` type:

  ```yaml
  spec:
    cpu:
      discovery:
        nodeSelector:
          matchExpressions:
            - key: node-role.kubernetes.io/control-plane
              operator: DoesNotExist
      type: Discovery
  ```

  To do the same in the web interface, in the [VM class creation form](#virtualmachineclass-settings):

  1. In the **CPU settings** block, select `Discovery` in the **Type** field.
  1. Click **Add** in the **Conditions for creating a universal CPU** → **Labels and expressions** block.
  1. Set **Key**, **Operator**, and **Value**. They correspond to the [`.spec.cpu.discovery.nodeSelector`](cr.html#virtualmachineclass-v1alpha3-spec-cpu-discovery-nodeselector) parameter.
  1. Press **Enter** to confirm the key parameters.
  1. Click **Create**.

- A CPU close to the node CPU. Set with the `Host` type. The guest OS gets almost the full instruction set of the node, so performance is higher than with a fixed model.
  A VM of this class migrates only between nodes with similar CPUs. For example, migration between nodes with Intel and AMD CPUs isn't possible, and neither is migration between CPU generations with different instruction sets.

  ```yaml
  spec:
    cpu:
      type: Host
  ```

  To do the same in the web interface, in the [VM class creation form](#virtualmachineclass-settings):

  1. In the **CPU settings** block, select `Host` in the **Type** field.
  1. Click **Create**.

- The node CPU without changes. Set with the `HostPassthrough` type. A VM of this class migrates only to a node whose CPU exactly matches the CPU of the source node.

  ```yaml
  spec:
    cpu:
      type: HostPassthrough
  ```

  To do the same in the web interface, in the [VM class creation form](#virtualmachineclass-settings):

  1. In the **CPU settings** block, select `HostPassthrough` in the **Type** field.
  1. Click **Create**.

- A specific CPU model with a known instruction set. Set with the `Model` type.
  First, check which models the target node supports:

  ```bash
  d8 k get nodes <NODE_NAME> -o json | jq '.metadata.labels | to_entries[] | select(.key | test("cpu-model.node.virtualization.deckhouse.io")) | .key | split("/")[1]' -r
  ```

  Where `<NODE_NAME>` is the name of a cluster node.

  Example output:

  ```console
  Broadwell-noTSX
  Broadwell-noTSX-IBRS
  Haswell-noTSX
  Haswell-noTSX-IBRS
  IvyBridge
  IvyBridge-IBRS
  Nehalem
  Nehalem-IBRS
  Penryn
  SandyBridge
  SandyBridge-IBRS
  Skylake-Client-noTSX-IBRS
  Westmere
  Westmere-IBRS
  ```

  Then specify the selected model in the class specification:

  ```yaml
  spec:
    cpu:
      model: IvyBridge
      type: Model
  ```

  To do the same in the web interface, in the [VM class creation form](#virtualmachineclass-settings):

  1. In the **CPU settings** block, select `Model` in the **Type** field.
  1. In the **Model** field, select the CPU model.
  1. Click **Create**.

#### vCPU Discovery configuration example

The following example shows how to choose the processor types in a cluster with heterogeneous nodes.

![VirtualMachineClass configuration example](./images/vmclass-examples.png)

The example below uses a cluster of four nodes. Two nodes labeled `group=blue` are equipped with the "CPU X" processor with three instruction sets, and the other two labeled `group=green` have the newer "CPU Y" processor with four sets.

{{< alert level="info" >}}
A CPU instruction set is every command the processor can execute, from addition to memory operations. The set determines which programs run and how fast, and it differs between CPU generations.
{{< /alert >}}

Three classes suit such a cluster:

- `universal`: VMs start on any node and migrate between all four. DP takes the instruction set common to both processors, so compatibility is maximal, while some capabilities of "CPU Y" stay unused.
- `cpuX`: VMs start only on nodes with "CPU X" and migrate between them, using all instructions of that processor.
- `cpuY`: The same for nodes with "CPU Y".

The classes for such a cluster look as follows:

```yaml
---
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineClass
metadata:
  name: universal
spec:
  cpu:
    # An empty discovery means that all cluster nodes are taken into account.
    discovery: {}
    type: Discovery
---
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineClass
metadata:
  name: cpuX
spec:
  cpu:
    discovery:
      nodeSelector:
        matchExpressions:
          - key: group
            operator: In
            values: ["blue"]
    type: Discovery
---
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineClass
metadata:
  name: cpuY
spec:
  cpu:
    discovery:
      nodeSelector:
        matchExpressions:
          - key: group
            operator: In
            values: ["green"]
    type: Discovery
```

#### Nested virtualization

Nested virtualization lets a VM run its own hypervisor, for example, to deploy a test cluster inside the VM. By default, all classes have nested virtualization enabled.

To disable nested virtualization for a class, set the [`.spec.cpu.enableNestedVirtualization`](cr.html#virtualmachineclass-v1alpha3-spec-cpu-enablenestedvirtualization) parameter to `false`:

```yaml
spec:
  cpu:
    enableNestedVirtualization: false
    type: Host
```

On Intel nodes, a hypervisor in a VM of a `Discovery` or `Features` class works only if the class instruction set includes `vmx`. For the `Discovery` type, all nodes that Deckhouse Platform uses to build the set must support `vmx`. For the `Features` type, add `vmx` to the instruction list. You can't add `vmx` or `svm` to the list and disable nested virtualization at the same time.

You can't change the parameter value after you create the class. To enable or disable nested virtualization for existing VMs, switch them to a class with the required value. If a VM is running, it switches to the new class after a restart.

#### Placement across nodes

The optional [`.spec.nodeSelector`](cr.html#virtualmachineclass-v1alpha3-spec-nodeselector) block limits the set of nodes where virtual machines (VMs) of this class run. Nodes are selected by labels:

```yaml
spec:
  nodeSelector:
    matchExpressions:
      - key: node.deckhouse.io/group
        operator: In
        values:
          - green
```

{{< alert level="warning" >}}
A change to the [`.spec.nodeSelector`](cr.html#virtualmachineclass-v1alpha3-spec-nodeselector) block affects all virtual machines of the class at once. Those running on nodes that no longer match the new conditions have to be moved:

- In commercial DP editions, DP migrates such VMs to suitable nodes.
- In DP Open, the VMs are restarted, and the restart time depends on the [`.spec.disruptions.restartApprovalMode`](cr.html#virtualmachine-v1alpha2-spec-disruptions-restartapprovalmode) parameter of the virtual machine, which defaults to `Manual` and requires the project owner's approval.
{{< /alert >}}

To do the same in the web interface, in the [VM class creation form](#virtualmachineclass-settings):

1. Click **Add** in the **Conditions for scheduling VMs on nodes** → **Labels and expressions** block.
1. Set **Key**, **Operator**, and **Value**. They correspond to the [`.spec.nodeSelector`](cr.html#virtualmachineclass-v1alpha3-spec-nodeselector) parameter.
1. Press **Enter** to confirm the key parameters.
1. Click **Create**.

#### Sizing policy

The [`.spec.sizingPolicies`](cr.html#virtualmachineclass-v1alpha3-spec-sizingpolicies) block defines which combinations of cores, core fraction, and memory are allowed for virtual machines (VMs) of this class.

{{< alert level="warning" >}}
Changes to the [`.spec.sizingPolicies`](cr.html#virtualmachineclass-v1alpha3-spec-sizingpolicies) block affect existing virtual machines.
For virtual machines that no longer meet the new requirements, the `SizingPolicyMatched` condition in the [`.status.conditions`](cr.html#virtualmachineclass-v1alpha2-status-conditions) block gets the `False` status.

When defining policies, take the [CPU topology](./user_guide.html#cpu-topologies) of virtual machines into account.
{{< /alert >}}

A policy consists of a list of rules, each applying to its own range of cores. The range is set in the required `cores` block, and ranges of different rules must not overlap, otherwise DP rejects the class.

A valid structure, where the ranges follow one another without overlapping:

```yaml
- cores:
    min: 1
    max: 4
  # ...
- cores:
    min: 5 # The next range starts one above the previous max.
    max: 8
```

An invalid structure, where the value `4` falls into two ranges at once:

```yaml
- cores:
    min: 1
    max: 4
  # ...
- cores:
    min: 4
    max: 8
```

DP doesn't forbid gaps between ranges, but a virtual machine whose number of cores falls outside every range is left without a policy. For this reason, start each range with the value that follows the `max` of the previous one.

Within a range, you set the requirements for memory and for the core fraction:

- `memory`: The minimum and maximum amount of memory. Set either for the whole range or per core, in the nested `memory.perCore` block.
- `coreFractions`: The list of allowed core fractions, for example `[25, 50, 100]` for 25%, 50%, and 100%. If the project owner sets the `coreFraction` parameter of a virtual machine explicitly, the value must come from this list.
- `defaultCoreFraction`: The core fraction that a virtual machine gets if `coreFraction` isn't set in it. The value must be in the `coreFractions` list. If the parameter isn't specified, 100% applies.

A rule with neither `memory` nor `coreFractions` doesn't limit anything, so set at least one of them.

In commercial DP editions, you can set the `defaultCoreFraction` parameter to `Auto`. In that case, the core fraction for VMs without an explicit `coreFraction` is chosen by [vertical autoscaling](./user_guide.html#automatic-corefraction-auto). `Auto` is a mode, not a share of a core, so it must not appear in the `coreFractions` list.

```yaml
spec:
  sizingPolicies:
    - cores:
        min: 1
        max: 8
      coreFractions: [10, 25, 50, 100]
      defaultCoreFraction: Auto
```

The `Auto` value is accepted only when both capabilities are available:

- Vertical autoscaling of virtual machines, which is enabled automatically in commercial DP editions when the [`vertical-pod-autoscaler`](/modules/vertical-pod-autoscaler/) module is enabled.
- Changing the number of cores and the amount of memory without a restart, which is enabled by the `HotplugCPUAndMemoryWithInPlaceResize` feature in the [`.spec.settings.featureGates`](configuration.html#parameters-featuregates) parameter of the module.

If at least one of them is unavailable, DP rejects the creation of such a class.

A new default applies only to the virtual machines created after the change. An existing machine already carries the previous value in its specification, and the value stays there until the project owner sets another one.

The following examples show how the amount of memory depends on the number of cores:

- The `memory` parameter sets the same limits for the whole range of cores:

  ```yaml
  - cores:
      min: 1
      max: 4
    memory:
      min: 2Gi
      max: 8Gi
  ```

  A virtual machine with any number of cores from 1 to 4 gets from 2 to 8 GiB of memory, and the number of cores doesn't affect these limits.

- The `memory.perCore` parameter sets the limits per core, and the resulting limits are the product of that value and the number of cores:

  ```yaml
  - cores:
      min: 1
      max: 4
    memory:
      perCore:
        min: 1Gi
        max: 2Gi
  ```

  With such a policy, the allowed amount of memory grows with the number of cores:

  - 1 core: From 1 to 2 GiB.
  - 2 cores: From 2 to 4 GiB.
  - 3 cores: From 3 to 6 GiB.
  - 4 cores: From 4 to 8 GiB.

- The `memory.step` parameter limits the allowed memory values to a grid, so that the project owner can't choose arbitrary amounts.

  Together with `memory.min` and `memory.max`, the step is counted from the minimum:

  ```yaml
  - cores:
      min: 1
      max: 4
    memory:
      min: 2Gi
      max: 8Gi
      step: 1Gi
  ```

  Only the values 2, 3, 4, 5, 6, 7, and 8 GiB are allowed; 2.5 or 7.5 GiB can't be set.

  Together with `memory.perCore`, the step is counted from the memory per core, and the resulting value is then multiplied by the number of cores:

  ```yaml
  - cores:
      min: 1
      max: 4
    memory:
      perCore:
        min: 1Gi
        max: 2Gi
      step: 512Mi
  ```

  Per core, 1, 1.5, and 2 GiB are allowed, so the resulting amount depends on the number of cores:

  - 1 core: 1, 1.5, or 2 GiB.
  - 2 cores: 2, 3, or 4 GiB.
  - 3 cores: 3, 4.5, or 6 GiB.
  - 4 cores: 4, 6, or 8 GiB.

An example of a policy that covers ranges from 1 to 248 cores:

```yaml
spec:
  sizingPolicies:
    # For 1-4 cores, from 1 to 8 GiB of memory is available with a 512 MiB step,
    # that is, 1 GiB, 1.5 GiB, 2 GiB, 2.5 GiB, and so on.
    # All core fractions are available.
    - cores:
        min: 1
        max: 4
      memory:
        min: 1Gi
        max: 8Gi
        step: 512Mi
      coreFractions: [5, 10, 20, 50, 100]
      defaultCoreFraction: 50 # Default core fraction for the 1-4 core range.
    # For 5-8 cores, from 5 to 16 GiB of memory is available with a 1 GiB step,
    # that is, 5 GiB, 6 GiB, 7 GiB, and so on.
    # Core fractions are limited to three values.
    - cores:
        min: 5
        max: 8
      memory:
        min: 5Gi
        max: 16Gi
        step: 1Gi
      coreFractions: [20, 50, 100]
      defaultCoreFraction: 100 # Default core fraction for the 5-8 core range.
    # For 9-16 cores, from 9 to 32 GiB of memory is available with a 1 GiB step.
    # Core fractions are limited to two values.
    - cores:
        min: 9
        max: 16
      memory:
        min: 9Gi
        max: 32Gi
        step: 1Gi
      coreFractions: [50, 100]
    # For 17-248 cores, from 1 to 2 GiB of memory is available per core.
    # The core fraction is 100% only.
    - cores:
        min: 17
        max: 248
      memory:
        perCore:
          min: 1Gi
          max: 2Gi
      coreFractions: [100]
```

To configure sizing policies in the web interface, in the [VM class creation form](#virtualmachineclass-settings):

1. Click **Add** in the **Resource allocation rules for virtual machines** block.
1. In the **CPU** block, enter `1` in the **Min** field and `4` in the **Max** field.
1. In the **CPU** block, in the **Allow setting core fractions** field, select the values `5%`, `10%`, `20%`, `50%`, `100%` in order.
1. In the **Memory** block, set the toggle to **Amount per 1 core**.
1. In the **Memory** block, enter `1` in the **Min** field and `8` in the **Max** field.
1. In the **Memory** block, enter `1` in the **Discretization step** field.
1. Add other ranges with the **Add** button, if required.
1. Click **Create**.

### CPU oversubscription

Oversubscription lets you give the virtual machines (VMs) on a node more virtual cores than the node physically has. This makes sense because VMs rarely load the CPU at the same time and at full capacity.

The degree of oversubscription is controlled by the `coreFraction` parameter of a virtual machine, and you define its allowed values in the sizing policy of the class. The parameter defines the share of a core's capacity guaranteed to a VM. For example, with `coreFraction: 20%`, a VM always gets a fifth of a core, and it can take a whole core when the node has spare resources.

{{< alert level="info" >}}
If the `coreFractions` list isn't set in the class or contains several values, the project owner chooses the degree of oversubscription by specifying `coreFraction` when creating a VM.
{{< /alert >}}

When placing a VM on a node, DP sums the guaranteed shares of all VMs on that node using the `Σ(cores × coreFraction / 100)` formula. If the sum exceeds the number of physical cores, the VM doesn't start on that node.

Consider a node with 4 physical cores and 5 VMs, each with 2 cores and `coreFraction: 20%`. The guaranteed load is `5 × 2 × 0.2 = 2` cores, with 10 virtual cores on 4 physical ones, which is an oversubscription of 2.5 to 1. All five VMs fit on the node, because 2 cores is less than the available 4.

#### Fixed oversubscription

A list with a single value leaves the project owner no choice, and you define the degree of oversubscription for all VMs of the class:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineClass
metadata:
  name: oversubscribed
spec:
  sizingPolicies:
    - cores:
        min: 1
        max: 8
      memory:
        perCore:
          min: 1Gi
          max: 8Gi
      coreFractions: [20] # The only allowed value.
      defaultCoreFraction: 20
```

All VMs of this class get 20% of a core each, which gives an oversubscription of 5 to 1.

#### Oversubscription chosen by the project owner

A list with several values leaves the choice to the project owner:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineClass
metadata:
  name: standard
spec:
  sizingPolicies:
    - cores:
        min: 1
        max: 4
      memory:
        perCore:
          min: 1Gi
          max: 8Gi
      coreFractions: [5, 10, 20, 50, 100]
      defaultCoreFraction: 20
```

The project owner selects `coreFraction` from the list, and if they don't, the VM gets 20%.

## Node maintenance and VM fault tolerance

This section covers the tools that help virtual machines (VMs) survive node maintenance and node failure. Some of them work on their own, others require your action.

### VM migration and node maintenance

Live migration moves a running virtual machine from one node to another without shutting it down. It's needed in three situations:

- Load balancing, to distribute VMs evenly across nodes.
- Node maintenance or update, to free the node from VMs.
- Virtual machine firmware update, which would otherwise require a restart.

{{< alert level="info" >}}
Live migration is limited in speed and in the number of concurrent moves:

- A node prepares and sends the memory of only one VM at a time, and accepts only one incoming migration at a time.
- This also sets the cluster limit: no more concurrent migrations than there are nodes allowed to run virtual machines.
- The transfer rate of a single migration is limited to 640 MiB/s, which is about 5 Gbit/s. On a [dedicated migration network](#dedicated-migration-network), the rate is unlimited.
{{< /alert >}}

{{< alert level="warning" >}}
Use the same Linux kernel version on all nodes that run VMs. A VM gets the features of its virtual network devices from the kernel of the node it starts on. A migration to a node with an older kernel that does not support these features fails. The message of the `Completed` condition in the [`.status.conditions`](cr.html#virtualmachineoperation-v1alpha2-status-conditions) block of the VirtualMachineOperation resource names the kernel of the target node as the likely cause. During a rolling OS update, migrate VMs only to nodes that are already updated. If a VM can't migrate, restart it so that it gets the features of the node it starts on.
{{< /alert >}}

#### Moving a selected VM to another node

The following steps show how to move a selected VM to another node.

{{< tabs name="vm-migrate" >}}

{{% tab name="Using the CLI" %}}

1. Check which node the VM currently runs on:

   ```bash
   d8 k get vm
   ```

   Example output:

   ```console {.nowrap-default}
   NAME       PHASE     UPTIME   NODE           IPADDRESS     AGE
   linux-vm   Running   79m      virtlab-pt-1   10.66.10.14   79m
   ```

   The VM runs on the `virtlab-pt-1` node.

1. Create a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource with the `Evict` type. DP selects a new node for the VM, respecting its placement requirements:

   ```bash
   d8 k create -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualMachineOperation
   metadata:
     generateName: evict-linux-vm-
   spec:
     # Virtual machine name.
     virtualMachineName: linux-vm
     # Operation for the migration.
     type: Evict
   EOF
   ```

1. Right after creating the resource, follow the migration progress:

   ```bash
   d8 k get vm -w
   ```

   Example output:

   ```console {.nowrap-default}
   NAME       PHASE       UPTIME   NODE           IPADDRESS     AGE
   linux-vm   Running     79m      virtlab-pt-1   10.66.10.14   79m
   linux-vm   Migrating   79m      virtlab-pt-1   10.66.10.14   79m
   linux-vm   Migrating   79m      virtlab-pt-1   10.66.10.14   79m
   linux-vm   Running     79m      virtlab-pt-2   10.66.10.14   79m
   ```

   The VM keeps its IP address during the move; only the node in the `NODE` column changes.

1. To interrupt the migration, delete the created resource while it's in the `Pending` or `InProgress` phase.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the virtual machine from the list and click the ellipsis button.
1. In the menu that opens, select **Migrate**.
1. In the **Virtual machine migration** window, select **Migrate to an arbitrary node** or **Migrate to a selected node** and specify the node in the **Nodes available for migration** field.
1. If required, enable **Migrate disks** to move the VM disks along with the VM, and **Force (slow down guest CPU)** to make sure the migration completes for an actively running VM.
1. Click **Migrate**, or cancel the operation with **Cancel**.

{{% /tab %}}

{{< /tabs >}}

#### Dedicated migration network

By default, live migration traffic goes over the main node network and competes for bandwidth with workloads. You can route it through a dedicated VLAN provided by the [`sdn`](/modules/sdn/) module.

This requires the [`sdn`](/modules/sdn/) module to be enabled and a [SystemNetwork](/modules/sdn/cr.html#systemnetwork) resource to be created and in the `Ready` state.

To route the traffic to the dedicated network, set the [`.spec.settings.liveMigration.network`](configuration.html#parameters-livemigration-network) block in the `virtualization` ModuleConfig. Specify `type: SystemNetwork` in it and the name of the prepared network in the `systemNetwork.name` field. After that, all migrations in the cluster go over the VLAN of that network.

```yaml
spec:
  settings:
    liveMigration:
      network:
        type: SystemNetwork
        systemNetwork:
          name: migration-net
```

To return migration traffic to the main node network, delete the `network` block. When it isn't set, the node network is used by default.

To create a system network in the web interface:

1. Go to the **System** tab, then to **Network** → **SDN** → **System networks**.
1. Click **Create**.
1. In the **Create resource** window that opens, enter the network name in the **Name** field.
1. On the **Configuration** tab, select the type (`VLAN`, `Access`, or `SRIOVVirtualFunction`) in the **Type** field, the underlay network in the **Underlay network** field, and the VLAN identifier in the **VLAN** block. Set the **IPAM** block parameters, if required.
1. Click **Apply**.
1. Review the created networks in the list, which shows the **Status**, **Type**, **Underlay network**, **VLAN ID**, and **IP pool** columns.

Beforehand, create a network class (VLAN ID ranges and parent network interfaces of nodes) and an underlay network (participating network interfaces of nodes and the **Dedicated** or **Shared** mode) in the **Network** → **SDN** → **Network classes** and **Underlay networks** sections.

#### Checking VMs before node maintenance

It's better to find the VMs that won't be able to migrate off a node before maintenance starts, before the node is made unschedulable:

```bash
d8 k get vm -o wide | grep <NODE_NAME>
```

VMs with the `False` value in the `MIGRATABLE` column have to be stopped when the node is drained. Live migration isn't possible for them, and the evacuation fails.

The column value alone isn't enough. A VM with the `True` value and the `VirtualMachineWaitingForMigrationTarget` reason won't move anywhere either, until a suitable node returns to scheduling, so before maintenance, look at the reasons for all VMs on the node:

```bash
d8 k get vm -o json | jq -r '.items[] | [.metadata.name, (.status.conditions[] | select(.type=="Migratable") | .reason)] | @tsv'
```

#### Maintenance mode

Work on a node that runs virtual machines can disrupt them. To prevent this, switch the node to maintenance mode, and DP moves the VMs to other nodes.

{{< tabs name="node-drain" >}}

{{% tab name="Using the CLI" %}}

To free the node from all resources, including system ones, run:

```bash
d8 k drain <NODE_NAME> --ignore-daemonsets --delete-emptydir-data
```

To evict only virtual machines from the node, add a label selector:

```bash
d8 k drain <NODE_NAME> --pod-selector vm.kubevirt.internal.virtualization.deckhouse.io/name --delete-emptydir-data
```

Where `<NODE_NAME>` is the name of the node scheduled for maintenance.

After the command runs, the node switches to maintenance mode, and virtual machines can't be started on it.

To return the node to service, stop the `drain` command with `Ctrl+C`, and then run:

```bash
d8 k uncordon <NODE_NAME>
```

![Diagram of virtual machine migration to another node](./images/drain.png)

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **System** tab, then to **Nodes**.
1. Select the node from the list, click the ellipsis button, and select **Cordon + Drain** in the menu that opens.
1. To take the node out of maintenance mode, select **Uncordon** in the same menu.

{{% /tab %}}

{{< /tabs >}}

#### Restarting virtual machines during node maintenance

A virtual machine can't always be moved to another node by live migration. It can be pinned to the node by placement rules or use a device passed through from the node. The `Migratable` condition in the VM status shows the reason. Such a VM keeps running and holds the node, so maintenance can't complete until the VM is restarted.

When DP finds such a VM while switching the node to maintenance mode, it adds the `virtualization.deckhouse.io/virtualmachines-restart-required` annotation to the node. To allow the restart, add the matching annotation to the node:

```bash
d8 k annotate node <NODE_NAME> virtualization.deckhouse.io/virtualmachines-restart-approved=""
```

Where `<NODE_NAME>` is the name of the node being switched to maintenance mode.

Only the VMs that can't be moved by live migration are restarted. The guest OS shuts down gracefully, after which the VM starts according to the [`.spec.runPolicy`](cr.html#virtualmachine-v1alpha2-spec-runpolicy) run policy. For each restart, a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource named `node-maintenance-restart-*` is created. A restart interrupts the applications inside the VM, so coordinate it with the project owners.

The approval doesn't apply to VMs that can be moved by live migration, including those with no suitable node at the moment. Such VMs are moved by live migration as soon as a suitable node appears.

You can grant the approval in advance, while planning the work. Until the node is switched to maintenance mode, the annotation has no effect. DP removes both annotations once the node is free, so one approval covers one maintenance of one node.

DP reacts to VM eviction from a node. If eviction stopped on timeout (the [`.spec.nodeDrainTimeoutSecond`](/modules/node-manager/cr.html#nodegroup-v1-spec-nodedraintimeoutsecond) parameter of the [NodeGroup](/modules/node-manager/cr.html#nodegroup) resource, 10 minutes by default), eviction isn't retried. An approval granted after that doesn't trigger a restart, and you have to free the node manually.

A restart frees the node but doesn't guarantee that the VM starts on another one right away. The limitation that prevents live migration usually prevents the start on another node as well. In that case, the VM stays in the `Pending` phase, and the `Running` condition reports the reason received from the scheduler. Maintenance can continue meanwhile. The VM starts as soon as a suitable node appears, including after the node returns to service with `d8 k uncordon`.

The VM owner sees the same information in the `EvictionRequired` condition of the VM status. While the node is only being prepared for maintenance, the condition is a warning. Once eviction starts, the condition shows what happens to the VM: a move by live migration, a restart by DP, or a wait if the restart isn't approved.

#### Shutting down and rebooting a node with virtual machines

Running virtual machines postpone the shutdown and reboot of their node. DP labels their workloads with `pod.deckhouse.io/inhibit-node-shutdown` and uses this label to delay the node shutdown. The mechanism is available in commercial DP editions, is described in the [`node-manager` module documentation](/modules/node-manager/), and doesn't need to be enabled.

If a shutdown or reboot is requested on a node that still runs virtual machines:

- The node shutdown is postponed for up to three days.
- A message about the workloads holding the shutdown is periodically printed to the node console.

On nodes where the delay mechanism works, the `GracefulShutdownPostpone` condition is always present. While the mechanism waits for a shutdown signal or holds the node, the condition has the `True` status, and once there's nothing left to hold, it switches to `False`. What actually happens to the node is shown by the reason in the `reason` field of this condition:

- `WaitingForShutdownSignal`: The mechanism is active and waiting for a node shutdown request.
- `PodsWithLabelAreRunningOnNode`: A node shutdown is requested and postponed, because virtual machines are still running on the node.
- `NoRunningPodsWithLabel`: No virtual machines are left on the node, there's nothing to hold the shutdown with, and it continues.

To check the reason, run the following command:

```bash
d8 k get node <NODE_NAME> -o jsonpath='{range .status.conditions[?(@.type=="GracefulShutdownPostpone")]}{.reason}{"\n"}{end}'
```

The shutdown delay doesn't move virtual machines to other nodes, it only keeps the node from shutting down. For this reason, free the node from virtual machines before any work that requires a shutdown or a reboot:

- If the VMs can be migrated, that is, the `Migratable` condition has the `True` status, switch the node to maintenance mode with `d8 k drain`.
- If a VM can't be migrated, that is, the `Migratable` condition has the `False` status because of local disks or devices passed through from the node, stop it with `d8 v stop <VM_NAME>`, and start it with `d8 v start <VM_NAME>` once the work is done.

  Stopping is available only for the `Manual` and `AlwaysOnUnlessStoppedManually` run policies. Check the VM policy:

  ```bash
  d8 k -n <NAMESPACE> get vm <VM_NAME> -o jsonpath='{.spec.runPolicy}'
  ```

  With the `AlwaysOn` policy, the stop command is rejected with the `NotApplicableForVirtualMachineRunPolicy` reason. In that case, change the policy first, and restore the previous value once the work is done:

  ```bash
  d8 k -n <NAMESPACE> patch vm <VM_NAME> --type merge -p '{"spec":{"runPolicy":"AlwaysOnUnlessStoppedManually"}}'
  ```

  Where `<NAMESPACE>` is the project namespace, and `<VM_NAME>` is the virtual machine name.

Instead of stopping VMs manually, you can [let DP restart such VMs](#restarting-virtual-machines-during-node-maintenance) for the duration of the node maintenance. The run policy doesn't have to be changed in that case.

If you do none of this, the node doesn't shut down. Two alerts report this situation. The `D8VirtualizationVirtualMachineHoldsNodeMaintenance` alert lists the VMs that hold the node and wait for an administrator's decision. The `D8VirtualizationNodeEvacuationStuck` alert fires if a VM was evicted from a node but neither migrated nor restarted within 15 minutes.

### VM rebalancing

Over time, the distribution of virtual machines across nodes stops being even. The [`descheduler`](/modules/descheduler/) module restores the balance by moving VMs with live migration, without interrupting them. Enable this module, and the distribution is maintained without your involvement.

Rebalancing solves two tasks:

- It evens out CPU utilization. DP moves VMs from overloaded nodes to underutilized nodes according to the policy below.
- It restores correct placement. DP checks whether the current node meets the VM requirements and the rules of mutual VM placement. For example, if the rules forbid keeping certain VMs on the same node, the extra ones are moved.

DP uses CPU utilization averaged over 15 minutes from Prometheus. Source nodes exceed the cluster average by more than five percentage points. Target nodes are at least five percentage points below the average. This strategy has a per-node eviction limit of two, which also counts background evictions in progress. This limit does not apply to placement corrections.

{{< alert level="info" >}}
Deckhouse versions below 1.78 use absolute CPU thresholds: above 80% for source nodes and at or below 50% for target nodes. The platform selects the metric source: pod requests or node usage from the Metrics API.
{{< /alert >}}

DP sets the rebalancing parameters itself: with the `descheduler` module enabled, it creates a Descheduler resource named `virtualization` and selects in it only the machines that can be moved by live migration.

{{< tabs name="descheduler" >}}

{{% tab name="Using the CLI" %}}

To view the rebalancing settings, run the following command:

```bash
d8 k get descheduler virtualization -o yaml
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **System** tab, then to **Configuration** → **Deschedulers**.
1. Click **Create**.
1. In the **Create resource** window that opens, enter the resource name in the **Name** field.
1. On the **Configuration** tab, in the **Strategies** block, enable the strategies you need. The **Low node utilization (balancing)** strategy moves VMs from overloaded nodes, while **Inter-Pod Anti-Affinity violations** and **Node Affinity violations** restore correct placement.
1. Click **Apply**.

{{% /tab %}}

{{< /tabs >}}

The created resources and the strategies enabled in them appear in the list of the section.

Rebalancing covers only the VMs that can leave their node by live migration. A VM that can't be live migrated, for example one with a passed-through device, is never moved by rebalancing, because the only other way off the node is a restart. Such a VM is restarted only during [node maintenance](#restarting-virtual-machines-during-node-maintenance) and only with the permission of an administrator.

### Diagnosing a slow VM

A slowdown of a virtual machine has two different causes. The guest OS is either busy with its own computations, or waiting for the node to give it processor time. From the outside both cases look the same, as a loaded processor of the machine.

The virtualization metrics tell them apart, so you don't have to log in to the guest system. The "Virtualization VM Happiness" Grafana dashboard shows how long each machine waits for a processor and what it lacks, as well as which nodes are loaded more than the rest.

What to do next depends on which of the causes is confirmed.

- **The machine consumes its entire guaranteed processor share.** Moving it to another node doesn't help, because the same share is guaranteed there. Raise the core fraction [`.spec.cpu.coreFraction`](cr.html#virtualmachine-v1alpha2-spec-cpu-corefraction) or reduce the number of virtual cores, so that the guest OS doesn't spread the load across the cores that get no processor time. With the `Auto` value, DP picks the share from actual consumption, so you can't change it manually and have to change the number of cores or set an explicit percentage.
- **The machine waits for processor time without consuming its guaranteed share.** The node doesn't deliver the declared guarantee, and moving the machine to a less loaded node eliminates the delays.

The guarantee isn't absolute under [CPU oversubscription](#cpu-oversubscription). Processor time is distributed between machines in proportion to their shares, so a machine with a few loaded cores among many competing ones can get less than it's guaranteed.

When freeing up a node, move the machine with the highest consumption rather than the one that has slowed down. Moving the main consumer frees the node resources, while moving the other machines has little effect.

Before a move, [check whether migration is possible](#checking-vms-before-node-maintenance), so that freeing up a node doesn't turn into a restart of a machine. DP in many cases moves a machine held by its storage along with its disks, while a machine with a passed-through device can't be moved by live migration at all.

Make sure as well that the cluster has a suitable node. The [VirtualMachineClass](cr.html#virtualmachineclass) limits the choice to the nodes whose processors match the class. If only the current node is left on that list, migration is impossible under any resource shortage, and what's left is freeing up the node itself by moving the other machines off it, or assigning the machine a class with a wider choice of nodes.

DP measures storage and network latency by comparison with the rest of the cluster rather than against a fixed threshold, because the same disk latency is normal for a replicated volume and indicates a problem for a local one. If the storage is equally slow across the cluster, moving a machine doesn't eliminate the delays.

### ColdStandby

The ColdStandby mechanism returns a virtual machine to service after the failure of the node it was running on.

For the mechanism to work, meet two requirements:

- The [`.spec.runPolicy`](cr.html#virtualmachine-v1alpha2-spec-runpolicy) run policy of the virtual machine must be set to `AlwaysOnUnlessStoppedManually` or `AlwaysOn`.
- The [Fencing](/modules/node-manager/cr.html#nodegroup-v1-spec-fencing-mode) mechanism must be enabled on the nodes that run virtual machines.

Without Fencing, the mechanism doesn't work. An unavailable VM doesn't move in that case, but stays on the failed node and resumes together with it.

Here's the recovery sequence, using a cluster of three nodes, `master`, `workerA`, and `workerB`, where Fencing is enabled on both worker nodes and the `linux-vm` VM runs on `workerA`:

1. The `workerA` node fails, for example because of a power or network loss.
1. The controller checks node availability and finds that `workerA` doesn't respond.
1. The controller removes `workerA` from the cluster.
1. The `linux-vm` VM starts on another suitable node, `workerB` in this example.

![ColdStandBy mechanism diagram](./images/coldstandby.png)

## Moving a VM to another site

Deckhouse Platform moves a running virtual machine (VM) to another site with live migration and does not reboot the guest OS. A site is a Deckhouse Platform cluster that the current cluster is connected to with a peering. Use the move to free a site for maintenance or to move the workload to another data center, and bring the VM back after the work. The project owner starts the move, and you prepare both sites for it.

{{< alert level="info" >}}
Moving VMs to another site is available in commercial Deckhouse Platform editions.
{{< /alert >}}

The [`peering`](/modules/peering/) module connects sites with ClusterPeer resources. In each cluster, this resource describes the other site, and the project owner selects the name of this resource as the destination site when they start a move. The `peering` module pairs the projects with the same name on the connected sites automatically, and a move works only between paired projects.

### Site requirements

The platform does not map the resources of one site to the resources of the other, so a move works only between sites that you prepare in the same way. Prepare both sites to meet the following conditions:

- Both sites have the `peering` module enabled, and the peering between them is established.
- Both sites run the same version of the `virtualization` module.
- The nodes that run VMs on both sites use the same Linux kernel version.
- The destination site has a project with the same name as the project of the VM on the source site.
- The destination site has the VM classes ([VirtualMachineClass](cr.html#virtualmachineclass)), storage classes (StorageClass), and priority classes (PriorityClass) that the VMs use, with the same names and settings, and the storage classes give volumes of the same mode (`Block` or `Filesystem`) as on the source site.
- The subnets in the [`virtualMachineCIDRs`](configuration.html#parameters-virtualmachinecidrs) parameter of the destination site include the addresses of the VMs, because a VM keeps its IP address.
- The nodes of the two sites connect directly, without NAT, and the ports from the table below are open between them.

| Port              | Purpose                                              | Where to open               |
| ----------------- | ---------------------------------------------------- | --------------------------- |
| `4135`–`4199`/TCP | Transfer of VM memory and disks                      | On the nodes that run VMs   |
| `4102`/TCP        | Synchronization of the migration state between sites | On all nodes of the cluster |

The destination site itself creates the VM, its disks, and its IP address, so the project quotas and checks of the destination site apply to them.

### Enabling the move

To enable the move, do the following steps on both sites:

1. Make sure that the `virtualization` module has declared the `virtualization` capability for the peering:

   ```bash
   d8 k get peeringcapabilities virtualization
   ```

   The `ACCEPTED` column must show `True`.

1. Add the `virtualization` capability to the `.spec.capabilities` field of the ClusterPeer resource that describes the other site:

   ```yaml
   spec:
     capabilities:
       - virtualization
   ```

1. Check the state of the ClusterPeer resource:

   ```bash
   d8 k get clusterpeer <CLUSTER_PEER_NAME>
   ```

   Here, `<CLUSTER_PEER_NAME>` is the name of the ClusterPeer resource. The `PHASE` column must show `Active`, and the `EFFECTIVE` column must show the `virtualization` capability. It appears there when both sites have opened the capability.

The sites that the VMs of a project can move to are listed in the ProjectPeer resources of the project:

```bash
d8 k -n <PROJECT> get projectpeers
```

Here, `<PROJECT>` is the project name. The name of a ProjectPeer resource is the name of the ClusterPeer resource of the site, and the `STATE` column must show `Paired`. Give the names of the sites to the project owners, because the owner selects this name as the destination site.

### Move limitations

When you plan a move, consider the following limitations:

- After the move, the source site releases the IP address that the VM got automatically and can give this address to a new VM while the moved VM still uses it.
- The platform does not change the routes to the VM address outside the sites. This is a task of the network infrastructure.
- When the destination site confirms the move, the platform deletes the VM and its disks on the source site. If the destination site fails after that, only the disk snapshots of the VM stay.

## USB devices

{{< alert level="info" >}}
USB device passthrough is available in commercial DP editions.
{{< /alert >}}

USB device passthrough to virtual machines (VMs) is handled by the `virtualization-dra` system component, which needs three kernel modules on the node:

- `usbip_core`
- `usbip_host`
- `vhci_hcd`

DP loads them on the nodes itself. A node where all three modules are available gets the `virtualization.deckhouse.io/usbip=true` label, and the `virtualization-dra` component runs only on such nodes. If the kernel modules stop being available, the label is removed and the component is deleted from the node.

To see which nodes are ready for USB device passthrough, run the following command:

```bash
d8 k get nodes -l virtualization.deckhouse.io/usbip=true
```

Example output:

```console
NAME     STATUS   ROLES    AGE   VERSION
node-1   Ready    worker   10d   v1.34.1
```

To verify that the component is actually running on these nodes, run the following command:

```bash
d8 k -n d8-virtualization get pods -l app=virtualization-dra -o wide
```

A node missing from the output failed to load the kernel modules, and USB devices on that node aren't detected. Install the kernel modules yourself from your operating system package, or build them for the kernel in use. DP detects them on its own and assigns the label to the node within a few minutes.

### Path of a USB device from a node to a VM

A USB device travels from the node to a virtual machine in four steps:

1. The DRA driver detects USB devices on the nodes and publishes information about them to the Kubernetes API as a [ResourceSlice](https://kubernetes.io/docs/concepts/scheduling-eviction/dynamic-resource-allocation/). DP creates [NodeUSBDevice](cr.html#nodeusbdevice) resources from this data.

1. The administrator assigns a namespace to the [NodeUSBDevice](cr.html#nodeusbdevice) resource by setting the [`.spec.assignedNamespace`](cr.html#nodeusbdevice-v1alpha2-spec-assignednamespace) parameter. This makes the device available in that namespace.

1. Once the namespace is assigned, DP creates a [USBDevice](cr.html#usbdevice) resource in it.

1. The project owner attaches the [USBDevice](cr.html#usbdevice) device to a virtual machine by adding it to the [`.spec.usbDevices`](cr.html#virtualmachine-v1alpha2-spec-usbdevices) parameter of the [VirtualMachine](cr.html#virtualmachine) resource.

### Discovered devices (NodeUSBDevice)

The [NodeUSBDevice](cr.html#nodeusbdevice) resource describes a physical USB device detected on a node. The resource exists at the cluster level, so you see all detected devices in a single list:

```bash
d8 k get nodeusbdevice
```

Example output:

```console {.nowrap-default}
NAME              NODE     READY   ASSIGNED   ATTACHED   NAMESPACE    AGE
usb-flash-drive   node-1   True    False      False                   10m
logitech-webcam   node-2   True    True       True       my-project   15m
```

The conditions in the [`.status.conditions`](cr.html#nodeusbdevice-v1alpha2-status-conditions) block reflect the readiness of the device and its state. The `Ready` and `Attached` conditions match the [USBDevice conditions](./user_guide.html#usbdevice-conditions), and the `Assigned` condition shows whether a namespace is assigned to the device:

- `Available`: No namespace is assigned.
- `InProgress`: A namespace is assigned and the [USBDevice](cr.html#usbdevice) resource is being created.
- `Assigned`: The [USBDevice](cr.html#usbdevice) resource is created and the device is available in the namespace.

#### Assigning a namespace to a USB device

Until a namespace is assigned to a device, the project owner doesn't see it. To make the device available in a project, follow these steps.

1. Connect the USB device to a node that is ready for passthrough and wait for a [NodeUSBDevice](cr.html#nodeusbdevice) resource to appear.

1. Assign the namespace with the [`.spec.assignedNamespace`](cr.html#nodeusbdevice-v1alpha2-spec-assignednamespace) parameter:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: NodeUSBDevice
   metadata:
     name: logitech-webcam
   spec:
     assignedNamespace: my-project
   EOF
   ```

1. Verify that a [USBDevice](cr.html#usbdevice) resource appears in the namespace:

   ```bash
   d8 k get usbdevice -n my-project
   ```

After that, the project owner attaches the device to a virtual machine.

### Viewing USB device details

Full details about a device and its current state are available in the resource status.

{{< alert level="info" >}}
When a device is physically disconnected from the node, the `Attached` condition gets the `False` value, and the `Ready` condition gets the `NotFound` reason. The same is reflected in the status of the [USBDevice](cr.html#usbdevice) resource in the project namespace.
{{< /alert >}}

{{< tabs name="usb-view" >}}

{{% tab name="Using the CLI" %}}

The device identifiers, its location, and the current conditions are stored in the resource status:

```bash
d8 k get nodeusbdevice <DEVICE_NAME> -o yaml
```

Where `<DEVICE_NAME>` is the name of the [NodeUSBDevice](cr.html#nodeusbdevice) resource.

To get only the device attributes, query the fields you need directly:

```bash
d8 k get nodeusbdevice <DEVICE_NAME> \
  -o jsonpath='{.status.attributes.manufacturer}{" "}{.status.attributes.product}{" ("}{.status.attributes.vendorID}{":"}{.status.attributes.productID}{")\n"}'
```

Example output:

```console
Logitech Webcam C920 (046d:082d)
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **System** tab, then to **Virtualization** → **Node USB devices**.
1. Review the list, which shows the device status, manufacturer, product, serial number, node, bus, device number, and assigned namespace.

{{% /tab %}}

{{< /tabs >}}

The project owner sees the devices assigned to their project in the **Virtualization** → **USB devices** section of that project.

### Requirements and limitations

When planning USB device passthrough, consider the following requirements and limitations:

- A node where USB devices must be detected has to carry the `virtualization.deckhouse.io/usbip=true` label and run containerd version 2, otherwise the `virtualization-dra` component doesn't start there.
- A device is passed to a virtual machine over the network using USBIP, so the VM can run on a node other than the one the device is physically connected to.
- Only a device that reports the USB 2.0 speed (480 Mbps) or a USB 3.x speed (5 Gbps and higher) can be passed through. DP doesn't let you attach a slower device to a VM, for example a mouse or a keyboard at 1.5 or 12 Mbps.
- A node connects no more than 16 devices, 8 per USB 2.0 hub and 8 per USB 3.0 hub.
- The hub is selected by the device speed and can't be changed manually. A USB 2.0 device doesn't connect to a USB 3.0 hub, and vice versa.
- A device can be attached to a running VM and detached from it without stopping the VM.

## GPU devices

{{< alert level="info" >}}
GPU device passthrough is an experimental feature available in commercial DP editions.
{{< /alert >}}

DP attaches physical GPU devices to virtual machines using DRA (Dynamic Resource Allocation). A project owner requests a device by a reference to a `GPUClass` in the [`.spec.gpus`](cr.html#virtualmachine-v1alpha2-spec-gpus) block of their machine, and you prepare the cluster for this.

To make passthrough work, provide the following:

- [Kubernetes](/products/kubernetes-platform/documentation/v1/reference/supported_versions.html#kubernetes) 1.34 or later with the DRA feature gates required by your cluster configuration.
- The `GPU` feature gate in the `virtualization` module settings.
- The enabled [`gpu`](/modules/gpu/) module in the DRA mode, which is set by the [`dra.enabled` parameter](/modules/gpu/configuration.html#parameters-dra).
- A `GPUClass` resource that selects devices of the model you need. The `gpu` module creates a DeviceClass resource with the same name from it, and the device is allocated to a machine through that class.

To enable the feature gate, add it to the module settings:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: virtualization
spec:
  settings:
    featureGates:
      - GPU
```

After that, tell the project owners the names of the available `GPUClass` resources. A single machine takes no more than 16 devices, and a change to the [`.spec.gpus`](cr.html#virtualmachine-v1alpha2-spec-gpus) block applies only after the machine restarts.

## PCI devices

{{< alert level="info" >}}
PCI device passthrough is available in commercial DP editions.
{{< /alert >}}

PCI device passthrough lets you attach a physical device of a node to a virtual machine (VM), for example an industrial controller, a hardware security module, a capture card, an FPGA, or an entire network card. In the guest operating system, such a device works under its own driver, so a VM can use the hardware DP doesn't support directly.

A device reaches a machine in two steps. First you assign it to a project namespace, and then the project owner lists the device in the specification of their machine. The device is granted for exclusive use, so it's available in one namespace and to one machine only.

DP switches the device drivers itself, and you don't need to configure them on the node manually. When a machine starts, DP unbinds the device from the regular kernel driver and binds it to the `vfio-pci` driver, and once the machine is stopped, it returns the device to the regular driver. While the machine is running, the node doesn't use the device.

### Node requirements

PCI device passthrough is handled by the `virtualization-dra-pci` system component. It runs only on nodes with containerd version 2 and hardware I/O virtualization enabled. DP checks the nodes itself and assigns the `virtualization.deckhouse.io/vfio=true` label to the suitable ones.

To enable hardware I/O virtualization, turn on `VT-d` on Intel or `AMD-Vi` on AMD in the node BIOS and add the `intel_iommu=on` or `amd_iommu=on` kernel parameter.

To see which nodes are ready for PCI device passthrough, run the following command:

```bash
d8 k get nodes -l virtualization.deckhouse.io/vfio=true,virtualization.deckhouse.io/containerd-version=v2
```

Example output:

```console
NAME     STATUS   ROLES    AGE   VERSION
node-1   Ready    worker   10d   v1.34.1
```

A node missing from the output has not been assigned the label. Check the `/sys/kernel/iommu_groups` directory on it. An empty directory means that hardware I/O virtualization is disabled. Enable it and reboot the node, and the label is assigned automatically within a few minutes.

To verify that the component is actually running on these nodes, run the following command:

```bash
d8 k -n d8-virtualization get pods -l app=virtualization-dra-pci -o wide
```

### Assigning a namespace to a PCI device

DP detects the devices on the suitable nodes and creates a [NodePCIDevice](cr.html#nodepcidevice) resource for each of them. The component scans the PCI bus at startup and then every five minutes, so a newly installed device appears in the list within a few minutes.

To make a device available to a project, follow these steps.

1. Find the device among the detected ones:

   ```bash
   d8 k get nodepcidevice
   ```

   Example output:

   ```console {.nowrap-default}
   NAME                                            NODE     ADDRESS        READY   ASSIGNED   ATTACHED   NAMESPACE    AGE
   pci-4f2c0b1e8d9a3c5b7e1f0a2d4c6b8e0f1a3c5d7e    node-1   0000:3b:00.0   True    False      False                   10m
   pci-9a1b3c5d7e9f0a2b4c6d8e0f1a3b5c7d9e1f0a2b    node-2   0000:65:00.0   True    True       False      my-project   15m
   ```

   The resource name is a hash of the device parameters and the node name, so look up the device you need by the `NODE` and `ADDRESS` columns. To verify the choice, use the [`.status.attributes`](cr.html#nodepcidevice-v1alpha2-status-attributes) block, which holds the PCI bus address and the vendor and model identifiers. They let you find the same device in the `lspci -nn` output on the node.

1. Assign a namespace with the [`.spec.assignedNamespace`](cr.html#nodepcidevice-v1alpha2-spec-assignednamespace) parameter:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: NodePCIDevice
   metadata:
     name: pci-4f2c0b1e8d9a3c5b7e1f0a2d4c6b8e0f1a3c5d7e
   spec:
     assignedNamespace: my-project
   EOF
   ```

1. Make sure that a [PCIDevice](cr.html#pcidevice) resource has appeared in the namespace:

   ```bash
   d8 k get pcidevice -n my-project
   ```

After that, the project owner attaches the device to their machine by specifying the [PCIDevice](cr.html#pcidevice) resource name in the [`.spec.pciDevices`](cr.html#virtualmachine-v1alpha2-spec-pcidevices) parameter of the [VirtualMachine](cr.html#virtualmachine) resource.

To make the device unavailable to the project, clear the [`.spec.assignedNamespace`](cr.html#nodepcidevice-v1alpha2-spec-assignednamespace) parameter or set a different namespace. The [PCIDevice](cr.html#pcidevice) resource in the previous namespace is deleted.

While the device is listed in a machine specification, the [PCIDevice](cr.html#pcidevice) resource isn't deleted and the machine keeps running. Ask the project owner to remove the device from the specification. If you set a different namespace instead of clearing the parameter, the resource appears in it right away, but the machine of the new project stays in the `Pending` phase while the device is occupied by the previous machine.

### Requirements and limitations for PCI devices

When planning PCI device passthrough, consider the following requirements and limitations:

- Passthrough works in a cluster with [Kubernetes](/products/kubernetes-platform/documentation/v1/reference/supported_versions.html#kubernetes) 1.34 or higher and containerd version 2 on the nodes, and the `DRAResourceClaimDeviceStatus`, `DRADeviceBindingConditions`, and `DRAConsumableCapacity` feature gates have to be enabled in kube-apiserver.
- DP doesn't detect every device of a node, because the hardware the node itself depends on stays at its disposal. The following devices never appear in the list:
  - Display adapters, which are passed through as [GPU devices](#gpu-devices).
  - Devices integrated into the chipset, bridges, memory controllers, and system peripherals.
  - Network controllers with active interfaces.
  - Storage controllers whose disks are used by the node.
  - Devices that share an IOMMU group with any of the above, because a group goes to the VM as a whole.
- A VM starts only on the node that holds the device attached to it, so all its PCI devices have to be on the same node, otherwise the specification is rejected.
- A VM with a PCI device can't be moved by live migration, and the `Migratable` condition gets the `VirtualMachineHostDevicesNotMigratable` reason, so such machines have to be stopped before the node is put into maintenance.
- Devices are attached when the VM starts, so a change to the [`.spec.pciDevices`](cr.html#virtualmachine-v1alpha2-spec-pcidevices) parameter requires its restart.
- A single device is attached to one VM only, and a VM takes no more than eight devices.
- A network card that's passed through works around the cluster network subsystem. It doesn't appear in the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) parameter, and DP neither assigns nor tracks its IP and MAC addresses.

## Connecting to a physical network through SR-IOV

{{< alert level="info" >}}
Connecting to a physical network through SR-IOV is an experimental feature available in commercial Deckhouse Platform editions.
{{< /alert >}}

Deckhouse Platform can connect a virtual machine (VM) directly to a physical network through a virtual function (VF) of a network card that supports SR-IOV. The VF goes to the VM as a PCI device, and the guest OS works with it under the vendor driver, bypassing the node network subsystem. This gives the VM the full bandwidth of the link and lets it use DPDK. The project owner connects a VM to the network in the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) block, and you prepare the network and the project namespace for this.

To make the connection work, provide the following:

- [Kubernetes](/products/kubernetes-platform/documentation/v1/reference/supported_versions.html#kubernetes) 1.34 or later with the `DRAResourceClaimDeviceStatus`, `DRADeviceBindingConditions`, and `DRAConsumableCapacity` feature gates enabled in kube-apiserver.
- The enabled [`sdn`](/modules/sdn/) module.
- Network cards that support SR-IOV on the nodes where VMs will run.
- Hardware I/O virtualization enabled on these nodes.

To enable hardware I/O virtualization, turn on `VT-d` on Intel or `AMD-Vi` on AMD in the node BIOS and add the `intel_iommu=on` or `amd_iommu=on` kernel parameter.

### Preparing a physical network

A physical network for VMs is described by the [UnderlayNetwork](/modules/sdn/cr.html#underlaynetwork) resource of the `sdn` module. To provide such a network to a project, follow these steps.

1. Create an [UnderlayNetwork](/modules/sdn/cr.html#underlaynetwork) resource in the `Shared` mode with SR-IOV enabled:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: network.deckhouse.io/v1alpha1
   kind: UnderlayNetwork
   metadata:
     name: fast-net
   spec:
     mode: Shared
     memberNodeNetworkInterfaces:
       - labelSelector:
           matchLabels:
             nic-group: fast
     shared:
       sriov:
         enabled: true
         numVFs: 8
   EOF
   ```

   The network includes the network card ports whose [NodeNetworkInterface](/modules/sdn/cr.html#nodenetworkinterface) resources have the label from the [`memberNodeNetworkInterfaces`](/modules/sdn/cr.html#underlaynetwork-v1alpha1-spec-membernodenetworkinterfaces) parameter. Each VM connection to the network takes one VF, so the [`numVFs`](/modules/sdn/cr.html#underlaynetwork-v1alpha1-spec-shared-sriov-numvfs) parameter defines how many VMs can connect through one port.

1. Make sure the network is ready:

   ```bash
   d8 k get underlaynetwork fast-net -o jsonpath='{.status.conditions[?(@.type=="InterfacesAvailable")].status}'
   ```

   The `True` value means that the VFs are available for connection. Until the network is ready, VMs start without its interface.

1. Assign the `direct-nic-access.network.deckhouse.io/enabled` label to the project namespace:

   ```bash
   d8 k label namespace my-project direct-nic-access.network.deckhouse.io/enabled=""
   ```

   Without this label, VMs connected to a physical network don't start in the namespace.

After that, tell the project owner the name of the UnderlayNetwork resource.

### Limitations of the SR-IOV connection

When planning to connect VMs to a physical network, consider the following limitations:

- A VM starts only on a node with a free VF of this network. If there are no free VFs, the VM stays in the `Pending` phase.
- A VM connected to a physical network can't be moved by live migration, so you have to stop it before the node is put into maintenance. The `Migratable` condition of such a VM gets the `VirtualMachineHostDevicesNotMigratable` reason.
- The platform doesn't assign IP addresses on the physical network interface, so addressing is configured in the guest OS.

## Security event audit

The audit records actions on virtual machines (VMs) and on the module itself, so that you can investigate an incident and reconstruct the sequence of events.

{{< alert level="info" >}}
Available in commercial DP editions.
{{< /alert >}}

### Enabling the audit

To enable the security event audit, follow these steps:

1. Enable the [`log-shipper`](/modules/log-shipper/) and [`runtime-audit-engine`](/modules/runtime-audit-engine/) modules.
1. Enable the Kubernetes API audit by setting [`.spec.settings.apiserver.auditPolicyEnabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-auditpolicyenabled) to `true` in the [`control-plane-manager`](/modules/control-plane-manager/) module.
1. Set [`.spec.settings.audit.enabled`](configuration.html#parameters-audit-enabled) to `true` in the `virtualization` module:

   ```yaml
   spec:
     settings:
       audit:
         enabled: true
   ```

Until all three conditions are met, the audit component doesn't start in the cluster. For the other parameters, see the [module settings](./configuration.html).

### Event types

The event type is recorded in the `type` field. The audit distinguishes the following types:

- `Access to VM`: A connection to a VM over the console, VNC, or port forwarding. Both the start and the end of the session are recorded.
- `Manage VM`: Creating, updating, or deleting a [VirtualMachine](cr.html#virtualmachine) resource.
- `Control VM`: A change of the VM state, including start, stop, restart, migration, and eviction through the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource, as well as a shutdown or restart from the guest OS and an abnormal termination.
- `Module control`: Creating, updating, disabling, or deleting a [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig).
- `Virtualization control`: Creating or deleting a system component of the module in the `d8-virtualization` namespace.
- `Integrity check`: A mismatch between the VM configuration checksum and the reference one.
- `Forbidden operation`: An attempt to perform a forbidden operation.

Regardless of the type, every event contains the same fields:

- `name`: A description of what happened.
- `datetime`: The time of the event.
- `request_subject`: The user or ServiceAccount that performed the action.
- `operation_result`: The result of the operation.
- `uid`: The identifier of the record in the Kubernetes audit.

Additional fields depend on the event type. For example, VM events contain the `virtual_machine_name` and `virtual_machine_namespace` fields, while forbidden operations report the request source in the `source_ip` field and the denial reason in the `forbid_reason` field.

### Viewing events

Events are collected by the `virtualization-audit` system component in the `d8-virtualization` namespace. To forward them to the cluster logging system, for example to [Loki](/modules/loki/), create a [ClusterLoggingConfig](/modules/log-shipper/cr.html#clusterloggingconfig):

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ClusterLoggingConfig
metadata:
  name: virtualization-audit-logs
spec:
  destinationRefs:
    - d8-loki
  kubernetesPods:
    namespaceSelector:
      matchNames:
        - d8-virtualization
    labelSelector:
      matchLabels:
        app: virtualization-audit
  type: KubernetesPods
```

To view the events in [Grafana](/modules/prometheus/), use a [Loki](/modules/loki/) query:

```logql
{namespace="d8-virtualization", pod=~"virtualization-audit-.*"}
```
