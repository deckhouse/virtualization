---
title: "User guide"
weight: 50
---

This guide describes how to create and modify `virtualization` module resources in a project or cluster namespace.

## Quick start on creating a virtual machine

This section walks through a minimal scenario: you create an Ubuntu 24.04 image, a disk from that image, and a virtual machine (VM), connect to it over the console, and then delete the created resources.

{{< tabs name="quickstart" >}}

{{% tab name="Using the CLI" %}}

1. Create a [VirtualImage](cr.html#virtualimage) from an external source:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualImage
   metadata:
     name: ubuntu
   spec:
     storage: ContainerRegistry
     dataSource:
       type: HTTP
       http:
         url: https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
   EOF
   ```

1. Create a [VirtualDisk](cr.html#virtualdisk) from that image. Make sure the cluster has a default StorageClass, then apply the manifest:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualDisk
   metadata:
     name: linux-disk
   spec:
     dataSource:
       type: ObjectRef
       objectRef:
         kind: VirtualImage
         name: ubuntu
   EOF
   ```

1. Create a [VirtualMachine](cr.html#virtualmachine). The example uses a cloud-init script that creates the `cloud` user:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualMachine
   metadata:
     name: linux-vm
   spec:
     virtualMachineClassName: generic
     cpu:
       cores: 1
     memory:
       size: 1Gi
     provisioning:
       type: UserData
       userData: |
         #cloud-config
         ssh_pwauth: True
         users:
           - name: cloud
             passwd: <PASSWORD_HASH>
             shell: /bin/bash
             sudo: ALL=(ALL) NOPASSWD:ALL
             lock_passwd: False
     blockDeviceRefs:
       - kind: VirtualDisk
         name: linux-disk
   EOF
   ```

   Where `<PASSWORD_HASH>` is the hash of the user password, in quotes. Generate it with `mkpasswd --method=SHA-512 --rounds=4096`: the command prompts for the password and prints the ready value. The script format is described in the [cloud-init documentation](https://cloudinit.readthedocs.io/).

1. Verify that the image and the disk are created and the VM is running. Resources don't become ready instantly, so wait for the expected values in the `PHASE` column:

   ```bash
   d8 k get vi,vd,vm
   ```

   Example output:

   ```console {.nowrap-default}
   NAME                                                 PHASE   CDROM   PROGRESS   AGE
   virtualimage.virtualization.deckhouse.io/ubuntu      Ready   false   100%       7h50m

   NAME                                                 PHASE   CAPACITY   VIRTUALMACHINE   AGE
   virtualdisk.virtualization.deckhouse.io/linux-disk   Ready   4Gi        linux-vm         7h40m

   NAME                                                 PHASE     UPTIME   NODE           IPADDRESS    AGE
   virtualmachine.virtualization.deckhouse.io/linux-vm  Running   7h30m    virtlab-pt-2   10.66.10.2   7h46m
   ```

1. Connect to the VM over the console:

   ```bash
   d8 v console linux-vm
   ```

   Example output:

   ```console {.nowrap-default}
   Successfully connected to linux-vm console. The escape sequence is ^]

   linux-vm login: cloud
   Password:
   ...
   cloud@linux-vm:~$
   ```

   To exit the console, press `Ctrl+]`.

1. Delete the created resources:

   ```bash
   d8 k delete vm linux-vm
   d8 k delete vd linux-disk
   d8 k delete vi ubuntu
   ```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Create an image from an external source:

   1. Go to the **Projects** tab and select the project you need.
   1. Go to **Virtualization** → **Images**.
   1. Click **Create**.
   1. In the **Source** block, select **By link**.
   1. In the form that opens, enter `ubuntu` in the **Image name** field.
   1. In the **Storage** block, select `ContainerRegistry` in the **Storage type** field.
   1. In the **URL** field, paste `https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img`.
   1. Click **Create**.
   1. Check the image status on its page.

1. Create a disk from that image. You can skip this step and create the disk while creating the VM.

   1. Go to **Virtualization** → **Disks**.
   1. Click **Create**.
   1. In the form that opens, enter `linux-disk` in the **Disk name** field.
   1. In the **Source** field, select the `ubuntu` image from the drop-down list.
   1. If required, specify a larger size in the **Size** field, for example `5Gi`.
   1. In the **Storage class** field, select a StorageClass or keep the default one.
   1. Click **Create**.
   1. Check the disk status on its page.

   > If the selected StorageClass uses the `WaitForFirstConsumer` mode, the disk waits for the VM that uses it.
   > Until then, the disk shows the "CREATING 0%" status, but you can already select it when creating a VM.

1. Create a virtual machine:

   1. Go to **Virtualization** → **Virtual machines**.
   1. Click **Create**.
   1. In the form that opens, enter `linux-vm` in the **Name** field.
   1. In the **Platform** and **Resources** sections, keep the default settings.
   1. In the **Disks** section, click **Add**.

      If the disk is already created, select **Existing** in the **Disks / Images** window that opens and pick `linux-disk` from the list.

      If the disk isn't created, select **Create from** in the same window and set the parameters:

      - In the **Name** field, enter `linux-disk`.
      - In the **Source** field, select the `ubuntu` image from the drop-down list. The list shows the resource type.
      - If required, specify a larger size in the **Size** field, for example `5Gi`.
      - In the **Storage** field, select a StorageClass or keep the default one.

      Click **Add**.

   1. Scroll down to the **Cloud-init** toggle and enable it.
   1. Paste the script into the field that appears, replacing `<PASSWORD_HASH>` with the password hash in quotes, generated with `mkpasswd --method=SHA-512 --rounds=4096`:

      ```yaml
      #cloud-config
      ssh_pwauth: True
      users:
        - name: cloud
          passwd: <PASSWORD_HASH>
          shell: /bin/bash
          sudo: ALL=(ALL) NOPASSWD:ALL
          lock_passwd: False
      ```

   1. Click **Create**.
   1. Check the VM status on its page.

1. Connect to the VM over the console:

   1. Go to **Virtualization** → **Virtual machines**.
   1. Select the VM from the list and click its name.
   1. In the form that opens, go to the **TTY** tab and log in to the console window.

1. Delete the created resources:

   1. Go to **Virtualization** and select the section you need, for example **Virtual machines**, **Disks**, or **Images**.
   1. In the resource row, click the ellipsis button and select **Delete**. In some lists, for example in the list of VM snapshots, deletion is a separate button.
   1. In the confirmation window, click **Delete** or cancel the action with **Don't delete**.

   > **Important:** Deleting a resource is irreversible. A disk attached to a running virtual machine can't be deleted, and the **Delete** item is inactive for it.

{{% /tab %}}

{{< /tabs >}}

## Images

An image holds the contents of a disk that you use to create virtual machine disks. A [VirtualImage](cr.html#virtualimage) is created in a project and available only in the project or namespace where it was created.

{{< alert level="warning" >}}
To make the same image available to every project in the cluster, you need a cluster image, [ClusterVirtualImage](cr.html#clustervirtualimage). Only an administrator can create it; the procedure is described in the [admin guide](admin_guide.html#images).
{{< /alert >}}

A virtual machine accesses an attached image in read-only mode.

An image appears in a project in three steps:

1. You create a [VirtualImage](cr.html#virtualimage) resource and specify a data source in it.
1. Deckhouse Platform (DP) downloads the image from that source to the storage, which is either DVCR or a PVC, depending on the selected type.
1. The downloaded image becomes available for creating disks.

### Sources and storage options

The image source can be an HTTP server hosting the image file, a container image registry, or a file on your computer that you upload from the command line. You can also create an image from another image, from a virtual machine disk, or from a disk snapshot.

Image types, supported file formats, and compression algorithms are described in [Image types and formats](admin_guide.html#image-types-and-formats) in the admin guide.

The downloaded image is stored in one of two ways, set by the [`.spec.storage`](cr.html#virtualimage-v1alpha2-spec-storage) parameter:

- `ContainerRegistry`: The default option, the image is stored in DVCR.
- `PersistentVolumeClaim`: The image is stored in a PVC. This option is preferable if the storage can clone PVCs quickly, because disks are created from such an image faster.

{{< alert level="warning" >}}
An image stored with `storage: PersistentVolumeClaim` can only be used to create disks in the same storage class.
{{< /alert >}}

The `PHASE` column in the `d8 k get vi` output shows the progress of image creation; for its values, see the [`.status.phase`](cr.html#virtualimage-v1alpha2-status-phase) field. To follow the creation in real time, add the `-w` flag. If an image stays not ready for a long time, check the [`.status.conditions`](cr.html#virtualimage-v1alpha2-status-conditions) block and the `d8 k describe vi` output for the reason.

Until an image reaches the `Ready` phase, you can change its `.spec` block, and the download restarts after each change. For a ready image, the `.spec` block can no longer be changed. For all image parameters, see [VirtualImage](cr.html#virtualimage).

### Creating an image from an HTTP server

The simplest way to create an image is to provide a link to a file hosted on an HTTP server.

{{< tabs name="vi-http" >}}

{{% tab name="Using the CLI" %}}

1. Create a [VirtualImage](cr.html#virtualimage) resource. In the example, the image is stored in DVCR:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualImage
   metadata:
     name: ubuntu-24-04
   spec:
     # Store the image in DVCR.
     storage: ContainerRegistry
     # Source for the image.
     dataSource:
       type: HTTP
       http:
         url: https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
   EOF
   ```

1. Verify that the image is created:

   ```bash
   d8 k get virtualimage ubuntu-24-04

   # Short form of the command.
   d8 k get vi ubuntu-24-04
   ```

   Example output:

   ```console
   NAME           PHASE   CDROM   PROGRESS   AGE
   ubuntu-24-04   Ready   false   100%       23h
   ```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Images**.
1. Click **Create**.
1. In the **Source** block, select **By link**.
1. In the form that opens, enter the image name in the **Image name** field.
1. In the **Storage** block, select `ContainerRegistry` in the **Storage type** field.
1. In the **URL** field, specify the link to the image.
1. Click **Create**.
1. Check the image status on its page.

{{% /tab %}}

{{< /tabs >}}

#### Verifying the integrity of a downloaded image

The [`checksum`](cr.html#virtualimage-v1alpha2-spec-datasource-http-checksum) block makes DP verify what it downloaded from the HTTP server. The image reaches the `Ready` phase only if the downloaded file matches every specified checksum, otherwise the resource ends up in the `Failed` phase:

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualImage
metadata:
  name: ubuntu-24-04
spec:
  storage: ContainerRegistry
  dataSource:
    type: HTTP
    http:
      url: https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
      checksum:
        sha256: 78be890d71dde316c412da2ce8332ba47b9ce7a29d573801d2777e01aa20b9b5
EOF
```

Take the checksum from the mirror that publishes the image and put it in the field of the matching algorithm:

| Field         | Algorithm                             | Verification speed |
| ------------- | ------------------------------------- | ------------------ |
| `sha1`        | SHA-1                                 | ~1.6 GB/s          |
| `sha256`      | SHA-256                               | ~1.5 GB/s          |
| `md5`         | MD5                                   | ~700 MB/s          |
| `sha512`      | SHA-512                               | ~570 MB/s          |
| `streebog256` | GOST R 34.11-2012 (Streebog), 256-bit | ~17 MB/s           |
| `streebog512` | GOST R 34.11-2012 (Streebog), 512-bit | ~17 MB/s           |

The speeds are an order of magnitude, not a promise. They were measured on an x86-64 CPU with the SHA instruction set, and a CPU without it computes SHA-1 and SHA-256 several times slower. What holds on any CPU is the distance between the rows. SHA-1 and SHA-256 are computed by dedicated instructions, MD5 and SHA-512 by hand-written assembly, and all four hash data faster than it arrives over the network, so their cost stays invisible against the download itself.

The Streebog algorithms have no hardware support anywhere and are about two orders of magnitude slower. For a 10 GiB image, that's around ten minutes of hashing alone, and image creation becomes CPU-bound rather than network-bound. Use them only when a GOST checksum is actually required. Both lengths cost the same, because GOST R 34.11-2012 uses one compression function for 256 and 512 bits, and the shorter variant differs only in the initial value.

Checksums are computed in a single pass over the downloaded data, so specifying several checksums at once costs the sum of their times. Empty fields cost nothing.

The same block is available for the `Upload` source in the [`dataSource.upload.checksum`](cr.html#virtualimage-v1alpha2-spec-datasource-upload-checksum) parameter and works the same way. The uploaded data is verified against every specified checksum, and on a mismatch the resource stays in the `Failed` phase.

#### Storing an image in a PVC

To create disks from an image faster, store it in a PVC. DP can then clone the volume instead of unpacking the image again.

{{< tabs name="vi-pvc" >}}

{{% tab name="Using the CLI" %}}

1. Create a [VirtualImage](cr.html#virtualimage) resource with the `PersistentVolumeClaim` storage type:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualImage
   metadata:
     name: ubuntu-24-04-pvc
   spec:
     # Storage settings for the project image.
     storage: PersistentVolumeClaim
     persistentVolumeClaim:
       # Specify the name of your StorageClass.
       storageClassName: rv-thin-r2
     # Source for the image.
     dataSource:
       type: HTTP
       http:
         url: https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
   EOF
   ```

   If the [`.spec.persistentVolumeClaim.storageClassName`](cr.html#virtualimage-v1alpha2-spec-persistentvolumeclaim-storageclassname) parameter isn't set, DP uses the cluster-wide default StorageClass or the class set for images in the [module settings](./admin_guide.html#storage-classes-for-images-and-disks).

1. Verify that the image is created:

   ```bash
   d8 k get vi ubuntu-24-04-pvc
   ```

   Example output:

   ```console {.nowrap-default}
   NAME               PHASE   CDROM   PROGRESS   AGE
   ubuntu-24-04-pvc   Ready   false   100%       23h
   ```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Images**.
1. Click **Create**.
1. In the **Source** block, select **By link**.
1. In the form that opens, enter the image name in the **Image name** field.
1. In the **Storage** block, select `PersistentVolumeClaim` in the **Storage type** field.
1. In the **Storage class** field, select a StorageClass or keep the default one.
1. In the **URL** field, specify the link to the image.
1. Click **Create**.
1. Check the image status on its page.

{{% /tab %}}

{{< /tabs >}}

### Creating an image from a container image registry

DP can pull an image from an external container image registry, but the disk file must be located in the container image under the `/disk` path. The following steps show how to prepare such a container image and create a project image from it.

{{< tabs name="vi-registry" >}}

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

1. Create a [VirtualImage](cr.html#virtualimage) resource that points to the container image:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualImage
   metadata:
     name: ubuntu-2404
   spec:
     storage: ContainerRegistry
     dataSource:
       type: ContainerImage
       containerImage:
         image: docker.io/<USERNAME>/ubuntu2404:latest
   EOF
   ```

DP works only with registries that have TLS enabled. If the registry uses its own certificate authority, provide the certificate chain in the [`caBundle`](cr.html#virtualimage-v1alpha2-spec-datasource-containerimage-cabundle) parameter, and take the credentials for a private registry from the secret specified in the `imagePullSecret` parameter.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Images**.
1. Click **Create**.
1. In the **Source** block, select **From registry**.
1. In the form that opens, enter the image name in the **Image name** field.
1. In the **Storage** block, select `ContainerRegistry` in the **Storage type** field.
1. In the **Image in container registry** field, specify the path to the container image.
1. Click **Create**.
1. Check the image status on its page.

{{% /tab %}}

{{< /tabs >}}

### Uploading an image from the command line

If the image file is on your computer, upload it directly. DP creates a temporary upload endpoint for this and waits for the data.

{{< tabs name="vi-upload" >}}

{{% tab name="Using the CLI" %}}

1. Create a [VirtualImage](cr.html#virtualimage) resource with the `Upload` source:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualImage
   metadata:
     name: some-image
   spec:
     # Storage settings for the project image.
     storage: ContainerRegistry
     # Image source settings.
     dataSource:
       type: Upload
   EOF
   ```

   The resource moves to the `WaitForUserUpload` phase and is ready to accept the file. Start the upload within 10 minutes, otherwise the resource moves to the `Failed` phase and you have to create it again.

1. Get the addresses that accept the file:

   ```bash
   d8 k get vi some-image -o jsonpath="{.status.imageUploadURLs}" | jq
   ```

   Example output:

   ```console {.nowrap-default}
   {
     "external": "https://virtualization.example.com/upload/<SECRET_URL>",
     "inCluster": "http://10.222.165.239/upload"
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
   d8 k get vi some-image
   ```

   Example output:

   ```console
   NAME         PHASE   CDROM   PROGRESS   AGE
   some-image   Ready   false   100%       1m
   ```

You can also verify the uploaded file against a checksum. To do this, specify the [`checksum`](cr.html#virtualimage-v1alpha2-spec-datasource-upload-checksum) block in the data source. The checksums are computed over the bytes the client sends, and on a mismatch the resource stays in the `Failed` phase, so the upload has to be repeated on a recreated resource.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Images**.
1. Click **Create**, then select **Upload** in the **Source** block.
1. In the **Image name** field, enter the image name.
1. In the **Upload file** block, drag the file to the highlighted area or click **select on your computer**.
1. Select the file in the file manager that opens.
1. Click **Create**.
1. Wait until the image reaches the **Ready** state.

{{% /tab %}}

{{< /tabs >}}

### Creating an image from a disk

You can create an image from a [disk](#disks) if the disk isn't attached to any virtual machine, or if the machine it's attached to is powered off.

{{< tabs name="vi-from-disk" >}}

{{% tab name="Using the CLI" %}}

Create an image using the required disk as the source:

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualImage
metadata:
  name: linux-vm-root
spec:
  storage: ContainerRegistry
  dataSource:
    type: ObjectRef
    objectRef:
      kind: VirtualDisk
      name: linux-vm-root
EOF
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Images**.
1. Click **Create**.
1. In the **Source** block, select **Create from**.
1. In the form that opens, enter `linux-vm-root` in the **Image name** field.
1. In the **Storage** block, select `ContainerRegistry` in the **Storage type** field.
1. In the **Source** field, select the disk you need from the drop-down list.
1. Click **Create**.
1. Check the image status on its page.

{{% /tab %}}

{{< /tabs >}}

### Creating an image from a disk snapshot

You can create an image from a [disk snapshot](#creating-disk-snapshots) if the snapshot is in the `Ready` phase.

{{< tabs name="vi-from-snapshot" >}}

{{% tab name="Using the CLI" %}}

Create an image using the disk snapshot as the source:

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualImage
metadata:
  name: linux-vm-root
spec:
  storage: ContainerRegistry
  dataSource:
    type: ObjectRef
    objectRef:
      kind: VirtualDiskSnapshot
      name: linux-vm-root-snapshot
EOF
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Images**.
1. Click **Create**.
1. In the form that opens, enter the image name in the **Image name** field.
1. In the **Storage** block, select the image storage type in the **Storage type** field.
1. In the **Source** block, select **Create from**.
1. In the **Source** field, expand the list and select the snapshot you need in the **Disk snapshots** group.
1. Click **Create**.
1. Check the image status on its page.

{{% /tab %}}

{{< /tabs >}}

Image properties are convenient to review in the web interface, in **Virtualization** → **Images**:

- The list shows the image name, status, size, format in the **Type** column, and visibility scope in the **Availability** column, and the filters narrow it down by status, image, and type.
- On the image page, the **Information** tab collects the creation parameters in the **Storage** and **Source** blocks, and the **State** block shows the average download speed, format, unpacked size, size in storage, creation time, the **CD-ROM** flag, and the image path in DVCR.
- The **Meta** and **YAML** tabs show labels with annotations and the full resource specification.

## Disks

A disk stores virtual machine (VM) data, including the operating system and application files. A disk is described by the [VirtualDisk](cr.html#virtualdisk) resource, and its specification consists of two blocks:

- [`persistentVolumeClaim`](cr.html#virtualdisk-v1alpha2-spec-persistentvolumeclaim): Storage parameters, that is, the StorageClass and the size.
- [`dataSource`](cr.html#virtualdisk-v1alpha2-spec-datasource): The data source, which can be an image, another disk, or a snapshot.

Without the `dataSource` block, an empty disk is created, and then you have to specify at least the size in `persistentVolumeClaim`. If a source is set, you can omit the `persistentVolumeClaim` block, and DP takes the size from the source and picks the storage class based on it too. When no class can be picked, DP uses the cluster-wide default StorageClass or the class set for disks in the [module settings](./admin_guide.html#storage-classes-for-images-and-disks).

The `PHASE` column in the `d8 k get vd` output shows the progress of disk creation; for its values, see the [`.status.phase`](cr.html#virtualdisk-v1alpha2-status-phase) field. If a disk stays not ready for a long time, the [`.status.conditions`](cr.html#virtualdisk-v1alpha2-status-conditions) block tells you the reason.

Until a disk reaches the `Ready` phase, you can change any field of the `.spec` block, and the creation restarts after the change. For a ready disk, only the size and the storage class remain editable, in the [`.spec.persistentVolumeClaim.size`](cr.html#virtualdisk-v1alpha2-spec-persistentvolumeclaim-size) and [`.spec.persistentVolumeClaim.storageClassName`](cr.html#virtualdisk-v1alpha2-spec-persistentvolumeclaim-storageclassname) parameters.

{{< alert level="warning" >}}
You can't create a disk from an ISO image.
{{< /alert >}}

### How storage affects a disk

Disk behavior depends on the storage behind the selected StorageClass. The differences show up in two properties.

The volume type determines the format in which DP creates the disk. On file system volumes (`FileSystem`, for example NFS), the disk is created in the `qcow2` format, and on block devices (`Block`, for example iSCSI or Ceph RBD), data is written directly. Some storage types support both.

The volume binding mode determines when the disk is created:

- `Immediate`: The disk is created right away, independently of virtual machines, and you can attach it to a machine on any cluster node.

  ![VolumeBindingMode: Immediate](images/vd-immediate.png)

- `WaitForFirstConsumer`: The disk is created only after it's attached to a virtual machine, and it's placed on the node where that machine starts.

  ![VolumeBindingMode: WaitForFirstConsumer](images/vd-wffc.png)

DP determines the remaining parameters, including the disk format, on its own from the capabilities of the selected StorageClass.

To view the available storage types, run the following command:

```bash
d8 k get storageclass
```

Example output:

```console {.nowrap-default}
NAME                   PROVISIONER                           RECLAIMPOLICY   VOLUMEBINDINGMODE      ALLOWVOLUMEEXPANSION   AGE
rv-thin-r1 (default)   replicated.csi.storage.deckhouse.io   Delete          Immediate              true                   48d
rv-thin-r2             replicated.csi.storage.deckhouse.io   Delete          Immediate              true                   48d
nfs-4-1-wffc           nfs.csi.k8s.io                        Delete          WaitForFirstConsumer   true                   30d
```

In the web interface, the same list is available on the **System** tab, in **Storage** → **Storage classes**.

### Creating an empty disk

An empty disk is what you need to install an operating system on it or to store data separately from the system disk.

{{< tabs name="vd-blank" >}}

{{% tab name="Using the CLI" %}}

1. Create a [VirtualDisk](cr.html#virtualdisk) resource with the size and the storage class:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualDisk
   metadata:
     name: blank-disk
   spec:
     # Disk storage parameters.
     persistentVolumeClaim:
       # Specify the name of your StorageClass.
       storageClassName: rv-thin-r2
       size: 100Mi
   EOF
   ```

1. Verify that the disk is created:

   ```bash
   d8 k get vd blank-disk
   ```

   Example output:

   ```console {.nowrap-default}
   NAME         PHASE   CAPACITY   VIRTUALMACHINE   AGE
   blank-disk   Ready   100Mi                       1m2s
   ```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

You can skip this step and create the disk while creating the VM.

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Disks**.
1. Click **Create**.
1. In the form that opens, enter `blank-disk` in the **Disk name** field.
1. In the **Size** field, specify the size with units, for example `100Mi`.
1. In the **Storage class** field, select a StorageClass or keep the default one.
1. Click **Create**.
1. Check the disk status on its page.

{{% /tab %}}

{{< /tabs >}}

### Creating a disk from an image

You can fill a disk with data from an image created earlier, either a project [VirtualImage](cr.html#virtualimage) or a cluster [ClusterVirtualImage](cr.html#clustervirtualimage).

Specifying the disk size is optional. If you don't set it, DP creates the disk exactly at the unpacked size of the image, and if you do set it, the size must be no smaller than the unpacked one.

{{< tabs name="vd-from-image" >}}

{{% tab name="Using the CLI" %}}

1. Check the unpacked image size in the `UNPACKEDSIZE` column:

   ```bash
   d8 k get vi ubuntu-24-04 -o wide
   ```

   Example output:

   ```console {.nowrap-default}
   NAME           PHASE   CDROM   PROGRESS   STOREDSIZE   UNPACKEDSIZE   REGISTRY URL                                                                              TARGETPVC   AGE
   ubuntu-24-04   Ready   false   100%       285.9Mi      2.5Gi          dvcr.d8-virtualization.svc/vi/default/ubuntu-24-04:eac95605-7e0b-4a32-bb50-cc7284fd89d0               122m
   ```

1. Create a disk with a size larger than the unpacked one:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualDisk
   metadata:
     name: linux-vm-root
   spec:
     # Disk storage parameters.
     persistentVolumeClaim:
       # The size is larger than the unpacked image size.
       size: 10Gi
       # Specify the name of your StorageClass.
       storageClassName: rv-thin-r2
     # The source the disk is created from.
     dataSource:
       type: ObjectRef
       objectRef:
         kind: VirtualImage
         name: ubuntu-24-04
   EOF
   ```

1. Create a second disk without specifying the size:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualDisk
   metadata:
     name: linux-vm-root-2
   spec:
     # Disk storage parameters.
     persistentVolumeClaim:
       # Specify the name of your StorageClass.
       storageClassName: rv-thin-r2
     # The source the disk is created from.
     dataSource:
       type: ObjectRef
       objectRef:
         kind: VirtualImage
         name: ubuntu-24-04
   EOF
   ```

1. Compare the sizes of the created disks:

   ```bash
   d8 k get vd
   ```

   Example output:

   ```console {.nowrap-default}
   NAME              PHASE   CAPACITY   VIRTUALMACHINE   AGE
   linux-vm-root     Ready   10Gi                        7m52s
   linux-vm-root-2   Ready   2590Mi                      7m15s
   ```

   The first disk got the specified 10 GiB, and the second one got the unpacked image size.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

You can skip this step and create the disk while creating the VM.

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Disks**.
1. Click **Create**.
1. In the form that opens, enter `linux-vm-root` in the **Disk name** field.
1. In the **Source** field, select the image you need from the drop-down list.
1. If required, specify a larger size in the **Size** field or keep the default value.
1. In the **Storage class** field, select a StorageClass or keep the default one.
1. Click **Create**.
1. Check the disk status on its page.

{{% /tab %}}

{{< /tabs >}}

### Uploading a disk from the command line

If the image file is on your computer, upload it straight into a disk. DP creates a temporary upload endpoint for this and waits for the data.

{{< tabs name="vd-upload" >}}

{{% tab name="Using the CLI" %}}

1. Create a [VirtualDisk](cr.html#virtualdisk) resource with the `Upload` source:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualDisk
   metadata:
     name: uploaded-disk
   spec:
     dataSource:
       type: Upload
   EOF
   ```

   The resource moves to the `WaitForUserUpload` phase and is ready to accept the file. Start the upload within 10 minutes, otherwise the resource moves to the `Failed` phase and you have to create it again.

1. Get the addresses that accept the file:

   ```bash
   d8 k get vd uploaded-disk -o jsonpath="{.status.imageUploadURLs}" | jq
   ```

   Example output:

   ```console {.nowrap-default}
   {
     "external": "https://virtualization.example.com/upload/<SECRET_URL>",
     "inCluster": "http://10.222.165.239/upload"
   }
   ```

   Use the `inCluster` address if you upload the file from one of the cluster nodes, and `external` in all other cases.

1. Upload the file to the selected address:

   ```bash
   curl https://virtualization.example.com/upload/<SECRET_URL> --progress-bar -T <IMAGE_FILE> | cat
   ```

   Where `<SECRET_URL>` is the address from the previous step, and `<IMAGE_FILE>` is the path to the image file on your computer.

1. Verify that the disk has reached the `Ready` phase:

   ```bash
   d8 k get vd uploaded-disk
   ```

   Example output:

   ```console {.nowrap-default}
   NAME            PHASE   CAPACITY   VIRTUALMACHINE   AGE
   uploaded-disk   Ready   3Gi                         7d23h
   ```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Disks**.
1. Click **Create**.
1. In the form that opens, enter the disk name in the **Disk name** field.
1. In the **Disk** block, select **Upload** in the **Data source** field.
1. Drag the file to the highlighted area, or click it and select the file on your computer.
1. In the **Size** field, specify the disk size, and in the **Storage class** field, select a StorageClass.
1. Click **Create**.

> If the selected storage class uses the `WaitForFirstConsumer` volume binding mode, the **Upload** option isn't available. Without a consumer, the disk isn't created and there's nowhere to upload the file, so select a storage class with the `Immediate` mode or upload the data as an image.
>
> For the same reason, an empty disk created in advance with such a storage class stays in the "WAITING FOR VM" status and isn't offered in the **Disks / Images** window when attaching to a virtual machine, because only a ready disk can be selected. Create such disks right from the virtual machine form with the **Blank** or **Create from** options.

{{% /tab %}}

{{< /tabs >}}

Disk properties are convenient to review in the web interface, in **Virtualization** → **Disks**:

- The list shows the disk name, status, size, storage class in the **Class** column, the virtual machine that uses the disk in the **Used by** column, and the resource age.
- On the disk page, the **Configuration** tab shows the data source, size, storage class, and the list of VMs in the **Used in** row.
- The **Diagnostics** tab shows the PVC name, its phase, size, storage class, PV name, and age, as well as the duration of the disk creation stages in the **Diagnostics summary** block.

### Changing the disk size

You can grow a disk even while it's attached to a running virtual machine (VM). You can't shrink a disk.

{{< tabs name="vd-resize" >}}

{{% tab name="Using the CLI" %}}

1. Check the current disk size:

   ```bash
   d8 k get vd linux-vm-root
   ```

   Example output:

   ```console {.nowrap-default}
   NAME            PHASE   CAPACITY   VIRTUALMACHINE   AGE
   linux-vm-root   Ready   10Gi       linux-vm         10m
   ```

1. Set the new size in the [`.spec.persistentVolumeClaim.size`](cr.html#virtualdisk-v1alpha2-spec-persistentvolumeclaim-size) parameter:

   ```bash
   d8 k patch vd linux-vm-root --type merge -p '{"spec":{"persistentVolumeClaim":{"size":"11Gi"}}}'

   # You can achieve the same result by editing the resource.
   d8 k edit vd linux-vm-root
   ```

1. Verify that the size has changed:

   ```bash
   d8 k get vd linux-vm-root
   ```

   Example output:

   ```console {.nowrap-default}
   NAME            PHASE   CAPACITY   VIRTUALMACHINE   AGE
   linux-vm-root   Ready   11Gi       linux-vm         12m
   ```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

You can change the size from the virtual machine page:

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM the disk is attached to from the list and click its name.
1. On the **Configuration** tab, in the **Disks** section, click the pencil icon next to the disk size.
1. In the window that opens, specify a larger size.
1. Click **Apply**.

Or from the disk page itself:

1. Go to **Virtualization** → **Disks**.
1. Select the disk you need and click its name.
1. On the **Configuration** tab, specify a larger size in the **Size** field.
1. Click the **Save** button that appears.
1. Check the disk status on its page.

{{% /tab %}}

{{< /tabs >}}

### Migrating disks to other storage

In commercial DP editions, you can move a disk to another storage by changing its storage class. The move works both for disks defined in the VM specification and for disks attached as a separate resource.

{{< alert level="warning" >}}
The virtual machine must be in the `Running` phase, and the source and target storage must be of the same type. You can't move a disk from a file system volume to a block device or the other way around.
{{< /alert >}}

To move a disk, specify the new storage class in the [`.spec.persistentVolumeClaim.storageClassName`](cr.html#virtualdisk-v1alpha2-spec-persistentvolumeclaim-storageclassname) parameter:

```bash
d8 k patch vd disk --type=merge --patch '{"spec":{"persistentVolumeClaim":{"storageClassName":"new-storage-class-name"}}}'

# You can achieve the same result by editing the resource.
d8 k edit vd disk
```

After that, a live migration of the VM starts, during which the disk moves to the new storage.

If you need to move several disks of the same machine, change the storage class one disk at a time:

```bash
d8 k patch vd disk1 --type=merge --patch '{"spec":{"persistentVolumeClaim":{"storageClassName":"new-storage-class-name"}}}'
d8 k patch vd disk2 --type=merge --patch '{"spec":{"persistentVolumeClaim":{"storageClassName":"new-storage-class-name"}}}'
```

DP retries a failed migration with a growing delay. The first attempt runs immediately, the next ones after 5 and 10 seconds, then the delay doubles and from the seventh attempt stays at 300 seconds. To cancel the migration, restore the previous storage class in the specification.

## Virtual machines

To create a virtual machine (VM), use the [VirtualMachine](cr.html#virtualmachine) resource. Its parameters let you configure:

- the [virtual machine class](admin_guide.html#virtual-machine-classes);
- the resources required for the virtual machine to run (CPU, memory, disks, and images);
- the placement rules for the virtual machine on cluster nodes;
- the bootloader settings and optimal parameters for the guest OS;
- the virtual machine startup policy and the policy for applying changes;
- the initial configuration scripts (cloud-init);
- the list of block devices.

For a full description of virtual machine configuration parameters, see the [configuration reference](cr.html#virtualmachine).

### Creating a virtual machine

The following steps show how to start an Ubuntu 24.04 virtual machine on the disk you [created earlier](#creating-a-disk-from-an-image). The cloud-init script installs the `qemu-guest-agent` agent and the `nginx` service, and creates the `cloud` user with the `cloud` password.

{{< tabs name="vm-create" >}}

{{% tab name="Using the CLI" %}}

1. Create a [VirtualMachine](cr.html#virtualmachine) resource:

   ```bash
   d8 k apply -f - <<"EOF"
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualMachine
   metadata:
     name: linux-vm
   spec:
     # VM class name.
     virtualMachineClassName: generic
     # OS type: Generic for Linux and Windows for Windows. Generic by default.
     # osType: Generic
     # Bootloader type: BIOS, EFI, or EFIWithSecureBoot. BIOS by default.
     # bootloader: BIOS
     # VM initialization script.
     provisioning:
       type: UserData
       userData: |
         #cloud-config
         package_update: true
         packages:
           - nginx
           - qemu-guest-agent
         runcmd:
           - systemctl daemon-reload
           - systemctl enable --now nginx.service
           - systemctl enable --now qemu-guest-agent.service
         ssh_pwauth: True
         users:
           - name: cloud
             passwd: <PASSWORD_HASH>
             shell: /bin/bash
             sudo: ALL=(ALL) NOPASSWD:ALL
             lock_passwd: False
         final_message: "The system is finally up, after $UPTIME seconds"
     # VM resource settings.
     cpu:
       # Number of CPU cores.
       cores: 1
       # Guaranteed share of the CPU time of one core.
       coreFraction: 10%
     memory:
       # Amount of RAM.
       size: 1Gi
     # List of disks and images attached to the VM.
     blockDeviceRefs:
       # The order in this block sets the boot priority.
       - kind: VirtualDisk
         name: linux-vm-root
   EOF
   ```

   Where `<PASSWORD_HASH>` is the hash of the `cloud` user password, in quotes, generated with `mkpasswd --method=SHA-512 --rounds=4096`.

1. Verify that the machine has started:

   ```bash
   d8 k get vm linux-vm
   ```

   Example output:

   ```console {.nowrap-default}
   NAME       PHASE     UPTIME   NODE           IPADDRESS     AGE
   linux-vm   Running   11m      virtlab-pt-2   10.66.10.12   11m
   ```

   The machine gets an IP address automatically from the range that the administrator sets in the [module settings](admin_guide.html#network-settings).

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Click **Create**.
1. In the form that opens, enter `linux-vm` in the **Name** field.
1. In the **Resources** section, set `1` in the **CPU cores** field, `10%` in the **Core fraction** field, and `1Gi` in the **Memory size** field.
1. In the **Disks** section, click **Add**.
1. In the **Disks / Images** window that opens, select **Existing** and pick the `linux-vm-root` disk from the list.
1. Scroll down to the **Cloud-init** toggle and enable it.
1. Paste the script into the field that appears, replacing `<PASSWORD_HASH>` with the password hash in quotes:

   ```yaml
   #cloud-config
   package_update: true
   packages:
     - nginx
     - qemu-guest-agent
   runcmd:
     - systemctl daemon-reload
     - systemctl enable --now nginx.service
     - systemctl enable --now qemu-guest-agent.service
   ssh_pwauth: True
   users:
     - name: cloud
       passwd: <PASSWORD_HASH>
       shell: /bin/bash
       sudo: ALL=(ALL) NOPASSWD:ALL
       lock_passwd: False
   final_message: "The system is finally up, after $UPTIME seconds"
   ```

1. Click **Create**.
1. Check the VM status on its page.

{{% /tab %}}

{{< /tabs >}}

### Virtual machine life cycle

From creation to deletion, a virtual machine goes through several phases. The current one is shown by the [`.status.phase`](cr.html#virtualmachine-v1alpha2-status-phase) field, and the details of what's happening to the machine are in the [`.status.conditions`](cr.html#virtualmachine-v1alpha2-status-conditions) block.

![Diagram of virtual machine phase transitions](./images/vm-lifecycle.png)

The conditions in the [`.status.conditions`](cr.html#virtualmachine-v1alpha2-status-conditions) block answer the question of why the machine is in its current phase. To view the ones that have a message, run the following command:

```bash
d8 k get vm <VM_NAME> -o json | jq '.status.conditions[] | select(.message != "")'
```

Where `<VM_NAME>` is the virtual machine name.

#### Diagnostics by phase

While a VM is in the `Pending` phase, it waits for its dependent resources to become ready, that is, disks, images, the VM class, and the secret with the initial configuration script. A delay in this phase means that one of the resources isn't ready or that the namespace or project quotas are exhausted. The conditions ending in `Ready` show what exactly blocks the startup:

```bash
d8 k get vm <VM_NAME> -o json | jq '.status.conditions[] | select(.type | test(".*Ready"))'
```

In the `Starting` phase, the dependent resources are ready and DP starts the VM on one of the nodes. If the startup drags on, there's no suitable node, or the suitable nodes lack CPU or memory. The `Running` condition reports the reason:

```bash
d8 k get vm <VM_NAME> -o json | jq '.status.conditions[] | select(.type=="Running")'
```

In the `Migrating` phase, the machine moves to another node by live migration. The migration doesn't start or gets interrupted if the CPU instruction sets on the nodes are incompatible, the kernel versions differ, no node matches the placement rules, or the suitable nodes lack resources. The `Migrating` condition together with the [`.status.migrationState`](cr.html#virtualmachine-v1alpha2-status-migrationstate) block shows the migration progress:

```bash
d8 k get vm <VM_NAME> -o json | jq '.status | {condition: .conditions[] | select(.type=="Migrating"), migrationState}'
```

The `Terminating` phase is irreversible, all resources associated with the VM are released, but the resources themselves aren't deleted.

#### Conditions of a running VM

For a running machine, a few conditions are worth watching:

- `AgentReady` with the `True` status means that `qemu-guest-agent` is running in the guest system, and then the [`.status.guestOSInfo`](cr.html#virtualmachine-v1alpha2-status-guestosinfo) block contains information about the guest OS.
- `FirmwareUpToDate` with the `False` status means that it's time to update the VM firmware.
- `ConfigurationApplied` with the `False` status means that the specified configuration hasn't been applied to the running machine yet.
- `AwaitingRestartToApplyConfiguration` with the `True` status means that some of the changes apply only after a restart, and you have to perform it manually.
- `SizingPolicyMatched` with the `False` status means that the machine resources don't match the sizing policy of its class. Until you bring the parameters in line with the policy, you can't save configuration changes.
- `Migratable` shows whether the machine can be moved by live migration. The condition is computed only for a running VM, and a powered-off one doesn't have it. The `False` status with the `VirtualMachineNoMigrationTarget` reason means that the machine itself is suitable for migration, but there's no suitable node in the cluster. The `True` status with the `VirtualMachineWaitingForMigrationTarget` reason means that suitable nodes exist, but none of them can accept the machine right now, and this state resolves on its own.

#### Eviction from a node

The `EvictionRequired` condition appears when the node with your VM is put into maintenance mode. If the node was only made unschedulable with the `d8 k cordon` command but maintenance hasn't started, the condition doesn't appear.

The condition message tells you what will happen to the machine, namely a live migration without stopping the guest OS, a restart by DP with the cluster administrator's permission, or waiting until the machine is restarted. A machine that can be moved by live migration isn't restarted just to free the node. Until the eviction starts, the condition is only a warning, because maintenance can be canceled.

After a restart, the machine starts on another suitable node. If there's no such node, it stays in the `Pending` phase, and the `Running` condition shows the reason from the scheduler. A node in maintenance mode doesn't accept new machines, so a VM pinned to it by placement rules or using a device passed through from it starts only after the node returns to service.

#### Viewing the state in the web interface

The web interface shows the phase of a machine, its resources, and current problems on the machine page.

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.

The page header shows the current VM phase, its IP address, class, resource configuration, the number of attached disks and images, the node it's placed on, whether the guest OS agent is running, and the time since startup. The page itself is split into the **Configuration**, **Monitoring**, **Operations**, **Events**, **VNC**, **TTY**, **Network policies**, **Snapshots**, **Diagnostics**, **Meta**, and **YAML** tabs.

On the **Configuration** tab of a running VM, usage charts appear next to the **CPU cores** and **Memory size** fields. In the **Disks** block, each device shows its boot order number, name, size, status, attachment method, storage class, and current disk load. In the **Networks** block, the network name, its status, and the IP and MAC addresses are shown, and the main cluster network is labeled **Main**.

### Configuring CPU and coreFraction

Two parameters set the CPU resources of a machine. The [`.spec.cpu.cores`](cr.html#virtualmachine-v1alpha2-spec-cpu-cores) parameter sets the number of virtual cores, and [`.spec.cpu.coreFraction`](cr.html#virtualmachine-v1alpha2-spec-cpu-corefraction) sets the guaranteed share of the power of each of them.

```yaml
spec:
  cpu:
    cores: 2
    coreFraction: 20%
```

In this example, the VM has a guaranteed share of 20% of each of two cores, or 0.4 cores in total. If the node has enough spare CPU time, the VM can use both cores in full.

If you omit `coreFraction`, DP checks the VM class settings for the selected number of cores.

- If the class specifies a default (`defaultCoreFraction`), DP uses it. The default can be a percentage or `Auto`.
- Otherwise, DP uses 100% if the class allows it. If the class excludes 100%, you must specify an allowed value to create the VM.

DP accounts for each VM's guaranteed CPU share when it selects a node. If a VM uses only part of its share, other VMs on the node can temporarily use the spare CPU time.

![VM 1 with a guaranteed share of 20% runs alone and then shares the node with VM 2, which has a guaranteed share of 80%](./images/vm-corefraction.png)

In the top chart, VM 1 runs alone. Depending on the load, it can use less than its guaranteed 20% or use the entire core.

In the bottom chart, VM 2 runs on the same node. While VM 2 uses 40% of the core, VM 1 can use the remaining 60%. When both VMs run computations continuously, they get their guaranteed shares of 20% and 80%. The diagram excludes system overhead.

#### Automatic coreFraction (Auto)

When the workload varies, DP can adjust the CPU share based on VM usage. You do not have to change the reserve manually each time demand rises or falls. The number of virtual cores and the amount of memory stay the same.

##### How to choose a mode

| Your goal | What to choose | What to consider |
|---|---|---|
| Avoid adjusting the CPU share manually as demand changes | `Auto` | Start here. Keep this mode if the application handles peaks without slowing down other VMs. |
| Reduce latency when VMs compete for CPU | `AutoPerformance` | DP can increase the request sooner than in `Auto` mode. When DP recalculates the share, it adds 50% to estimated demand. Other VMs on the node may slow down. |
| Free up resources for other VMs when a task can take longer | `AutoEconomy` | DP can increase the request later than in `Auto` mode. When DP recalculates the share, it requests half the estimated demand. Under heavy load, the task may miss its deadline. |
| Have a known reserve at startup or at the start of a short spike | A fixed percentage | Automatic selection may not respond in time for a short spike. A fixed reserve remains in place even when the VM is idle. |

![As load increases, AutoPerformance requests 150% of estimated demand, Auto requests 100%, and AutoEconomy requests 50%](./images/vm-corefraction-profiles.png)

The diagram uses the same estimated CPU demand (`D`) for all modes. It shows requests before rounding and VM class limits apply.

There is no fixed delay after load increases. With each new estimate, DP checks whether the current request is below the threshold for the selected mode. This threshold depends on CPU usage history. Several modes can increase the request at the same time. A short spike may end without a change in the reserve.

The mode does not change VM priority or guarantee response times. The VM may retain its reserve after demand drops. To evaluate the result, compare response times or task duration before and after the change under the same load. Check how latency changes for other VMs on the node.

##### How to enable automatic selection

{{< alert level="info" >}}
The feature is available in commercial DP editions and is in the Alpha stage. DP requires the [`vertical-pod-autoscaler`](/modules/vertical-pod-autoscaler/) module to estimate CPU usage. All automatic modes require the administrator to enable `HotplugCPUAndMemoryWithInPlaceResize`. The feature works with Kubernetes 1.33 or later, both on the control plane and on every node running VMs.
{{< /alert >}}

Set the mode in `spec.cpu.coreFraction`. The VM class can set `Auto` as the default. To use `AutoPerformance` or `AutoEconomy`, specify the mode explicitly.

##### Initial CPU share

- **A new VM** starts at 10%. If this share is outside the class range, DP uses the nearest boundary.
- **A running VM** keeps its current share until the first load estimate is available. If the share is outside the class range, DP uses the nearest boundary. If you also change the core count or switch from 100%, the rule for new VMs applies.
- **When you switch automatic modes**, DP keeps the usage history. If an estimate is available, the request can change immediately. The reserve depends on estimated demand, so switching to `AutoEconomy` does not necessarily halve the current request.

##### How the VM class limits your choices

The VM class can specify a `coreFractions` list for the current core count. For manual selection, choose a value from the list. Automatic modes use all whole percentages between the minimum and maximum, inclusive, up to 99%. Without a list, automatic modes use 1% to 99%. DP rounds the calculated share up to a whole percentage and limits it to this range.

If the range contains fewer than two values, you cannot enable automatic selection. After a module upgrade, these rules also apply to VMs that already use `Auto`.

##### How to check whether the share changed

Compare two fields in the VM status.

- [`.status.recommendedResources.cpu.coreFraction`](cr.html#virtualmachine-v1alpha2-status-recommendedresources-cpu-corefraction) shows the recommended CPU share. DP emits a `CoreFractionScaling` event when CPU usage prompts a change in the recommendation. A change due to new VM class limits does not trigger this event.
- [`.status.resources.cpu.coreFraction`](cr.html#virtualmachine-v1alpha2-status-resources-cpu-corefraction) shows the share that the VM has received. If the change is pending, check the reason in the `ConfigurationApplied` condition with status `False`.

##### What happens when the node lacks CPU capacity

If the node defers an automatic CPU share increase, DP checks whether VM usage exceeds the current guaranteed share. This check applies only when both the vCPU count and the memory size stay the same. The node can apply the change as soon as CPU becomes available.

If the VM can migrate, DP waits for measurements to confirm the need for more CPU. The minimum time between the first reading above the guaranteed share and the confirming reading is 90 seconds for `AutoPerformance`, 2 minutes for `Auto`, and 5 minutes for `AutoEconomy`. These intervals apply only to the migration decision. They do not determine when DP recalculates the share.

If a reading is at or below the guaranteed share, the observation period restarts at the next reading above it. A brief drop between readings can go undetected. Without recent CPU metrics (`metrics.k8s.io`), DP waits for a new reading. If migration is unavailable, the VM waits for CPU on its node.

If the readings confirm excess usage and migration is allowed, DP starts a live migration. After a failure, DP checks usage again. The minimum retry intervals are 5, 10, and 15 minutes. If all attempts fail, the VM keeps its previous share. The `ConfigurationApplied` condition shows the reason.

Application response times can increase during migration. Check how the application and its clients handle delays and timeouts.

DP applies an automatically selected share without restarting the VM, even with `restartApprovalMode: Automatic`.

##### How to check whether automatic selection is active

A `CoreFractionAutoscaling` status of `True` means that automatic selection is active. The reason `WaitingForRecommendation` means that DP is still collecting usage data. When an estimate is available, the reason changes to `CoreFractionAutoscalingEnabled`.

If the selection becomes unavailable, the condition switches to `False`, and the reason explains why:

- `CoreFractionAutoscalingDisabled`: Automatic CPU share selection is disabled.
- `InPlaceResizeDisabled`: In-place resource changes are disabled.
- `SizingPolicyHasNoSteps`: Fewer than two values are available in the class range.

The machine keeps running with its current fraction, but stops following the load.

Before you downgrade to a version without the new modes, select `Auto` or an allowed percentage and wait for the change to take effect.

To disable automatic selection, set a percentage manually. Switching between `100%` and any automatic mode requires a VM restart because the QoS class changes. If the VM cannot migrate and you set a percentage that differs from the current share, you must also restart the VM. Check the `ConfigurationApplied` condition and the list of changes in `.status.restartAwaitingChanges`.

### Sizing policy

An administrator can restrict the resource combinations available to machines of a certain class by setting a sizing policy in the [`.spec.sizingPolicies`](cr.html#virtualmachineclass-v1alpha3-spec-sizingpolicies) parameter of the [VirtualMachineClass](cr.html#virtualmachineclass) resource. If there's no policy, resources are set freely.

The policy splits the number of cores into ranges and sets the allowed amount of memory and the allowed `coreFraction` values for each of them:

```yaml
spec:
  sizingPolicies:
    - cores:
        min: 1
        max: 4
      memory:
        min: 1Gi
        max: 8Gi
      coreFractions: [5, 10, 20, 50, 100]
    - cores:
        min: 5
        max: 8
      memory:
        min: 5Gi
        max: 16Gi
      coreFractions: [20, 50, 100]
```

With such a policy, a machine with two cores falls into the first range, gets from 1 to 8 GiB of memory and one of the values 5%, 10%, 20%, 50%, or 100%. A machine with six cores falls into the second range, where 5 to 16 GiB of memory is available and the core fraction is 20%, 50%, or 100%.

The policy also limits oversubscription. For example, the minimum value `coreFraction: 20%` guarantees each machine one fifth of a core, which means oversubscription doesn't exceed 5 to 1.

If the machine configuration doesn't match the policy, the `SizingPolicyMatched` condition with the `False` status appears in the status. Such a machine keeps running, but you can't save changes to its configuration until the resources are brought in line with the policy. The same happens when an administrator changes the policy of a class whose machines are already running.

Besides the bounds, a range can set a grid step in the `cores.step` and `memory.step` parameters, and memory bounds per single core in the `memory.perCore` block.

A request that violates the policy is rejected with a message that names the parameter and the allowed values. Every message ends with the hint `check the sizing policy of the VirtualMachineClass or contact the administrator for more information`, which is omitted below.

For the `supercpu` class with the policy above, the messages look like this:

- the number of cores is outside all ranges, `cores: 10`: `does not match any sizing policy of VirtualMachineClass "supercpu": its 10 CPU core(s) fall outside the allowed ranges (1-4, 5-8); set the number of cores (spec.cpu.cores) accordingly`;
- an unsupported core fraction, `cores: 2` and `coreFraction: 30%`: `the CPU core fraction "30%" is not allowed; set the core fraction (spec.cpu.coreFraction) to one of: 5%, 10%, 20%, 50%, 100%`;
- memory outside the range, `cores: 2` and `size: 16Gi`: `the memory size (16Gi) is out of the range allowed by the sizing policy; set the memory size (spec.memory.size) between 1Gi and 8Gi`.

If a range defines a step or per-core memory bounds, four more messages become possible:

- cores off the step grid: `the number of CPU cores (7) does not match the sizing policy step; set the number of cores (spec.cpu.cores) to 6 or 8`;
- memory off the step grid: `the memory size (1536Mi) does not match the sizing policy step; set the memory size (spec.memory.size) to 1Gi or 2Gi`;
- memory per core outside the range: `the memory size (18Gi) is not allowed for 6 CPU core(s); set the memory size (spec.memory.size) between 6Gi and 12Gi, or change the number of cores (spec.cpu.cores) (the sizing policy allows between 1Gi and 2Gi of memory per core)`;
- memory per core off the step grid: `the memory size (2560Mi) does not match the per-core sizing policy step for 2 CPU core(s); set the memory size (spec.memory.size) to 2Gi or 4Gi, or change the number of cores (spec.cpu.cores)`.

When there are several violations, all the reasons are listed in one message under the `does not match the sizing policy of VirtualMachineClass "supercpu" for several reasons:` heading.

### CPU topologies

The topology determines how the CPU cores of a machine are distributed across sockets, and compatibility with applications sensitive to the CPU configuration depends on it. You set only the total number of cores in the [`.spec.cpu.cores`](cr.html#virtualmachine-v1alpha2-spec-cpu-cores) parameter, and DP calculates the number of sockets itself:

```yaml
spec:
  cpu:
    cores: 20
```

The more cores there are, the more sockets they're split across, and the larger the step with which you can change their number. The total number of cores has to be a multiple of the number of sockets, otherwise the request is rejected.

| Number of cores    | Sockets | Multiple of | Cores per socket |
| ------------------ | ------- | ----------- | ---------------- |
| `1 ≤ cores ≤ 16`   | 1       | 1           | 1 to 16          |
| `16 < cores ≤ 32`  | 2       | 2           | 9 to 16          |
| `32 < cores ≤ 64`  | 4       | 4           | 9 to 16          |
| `64 < cores ≤ 248` | 8       | 8           | 9 to 31          |

For example, 20 cores give two sockets of 10 cores, and 80 cores give eight sockets of 10. The maximum for one machine is 248 cores.

DP publishes the calculated topology in the status:

```yaml
status:
  resources:
    cpu:
      topology:
        coresPerSocket: 10
        sockets: 2
```

The memory overhead depends on the actually active cores and amounts to 8 MiB per logical core, that is, per the product of the number of sockets, cores per socket, and threads per core.

### Configuring the OS type and bootloader

The `osType` parameter defines the operating system type and applies the optimal set of virtual devices and parameters for a virtual machine (VM) to work correctly.

Supported values:

- `Generic` (default): For Linux and other operating systems. The standard virtual device configuration is used.
- `Windows`: For Microsoft Windows operating systems. Automatically enables Hyper-V features, a TPM device, and other settings optimized for Windows.
- `Legacy`: For operating systems without built-in AHCI and virtio drivers: Windows XP, Windows 2000, Windows Server 2003, DOS-era systems, and Linux with a kernel older than 2.6.19. Such a VM gets the i440fx chipset, and with `enableParavirtualization: false` it also gets the IDE bus for disks and CD-ROM and the RTL8139 network adapter, whose drivers these operating systems have.

{{< alert level="warning" >}}
A virtual machine gets an emulated TPM whose state is kept in memory and isn't persisted. When the VM restarts or migrates, the TPM state is reset. Keep this limitation in mind when using Windows security features that depend on TPM.
{{< /alert >}}

The set of virtual devices the guest OS sees:

| Device                         | `Generic`                                                   | `Windows`                                                   | `Legacy`                     |
| ------------------------------ | ----------------------------------------------------------- | ----------------------------------------------------------- | ---------------------------- |
| Chipset                        | q35                                                         | q35                                                         | i440fx                       |
| Bootloader                     | `BIOS`, `EFI`, `EFIWithSecureBoot`                          | `BIOS`, `EFI`, `EFIWithSecureBoot`                          | `BIOS` only                  |
| Disk bus                       | virtio-scsi, SATA with `enableParavirtualization: false`    | virtio-scsi, SATA with `enableParavirtualization: false`    | virtio-blk, IDE with `enableParavirtualization: false` |
| CD-ROM bus                     | virtio-scsi, SATA with `enableParavirtualization: false`    | virtio-scsi, SATA with `enableParavirtualization: false`    | IDE |
| Block devices in [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) | up to 16                                          | up to 16                                                    | up to 16, up to 4 with `enableParavirtualization: false` |
| Network adapter                | virtio-net, e1000 with `enableParavirtualization: false`    | virtio-net, e1000 with `enableParavirtualization: false`    | virtio-net, RTL8139 with `enableParavirtualization: false` |
| USB controller                 | xHCI (USB 3.0)                                              | xHCI (USB 3.0)                                              | UHCI (USB 1.1)               |
| TPM                            | no                                                          | TPM 2.0                                                     | no                           |
| Random number generator        | virtio-rng                                                  | no                                                          | no                           |
| Hyper-V features               | no                                                          | yes                                                         | no                           |
| Attaching disks on the fly     | yes                                                         | yes                                                         | only with `enableParavirtualization: true` and only if the guest OS has the virtio-scsi driver |
| Changing CPU and memory on the fly | yes                                                     | yes                                                         | no                           |

USB device passthrough works for `Legacy`, but the UHCI controller is limited to the USB 1.1 speed of 12 Mbps, so fast storage in such a VM hits the bus limit.

Choose `Legacy` when the guest operating system can't work with an AHCI controller, not just because it's old. For Linux with kernel 2.6.19 and newer, `osType: Generic` with `enableParavirtualization: false` is a fit, because there's no four-device limit there and attaching disks on the fly through [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) remains available.

For `Legacy`, the following isn't available:

- Changing the number of CPU cores and the amount of memory on a running VM, because these guest operating systems don't bring them into service. The change is accepted, the VM shows it in [`.status.restartAwaitingChanges`](cr.html#virtualmachine-v1alpha2-status-restartawaitingchanges) along with the `AwaitingRestartToApplyConfiguration` condition, and it applies after a restart.
- Changing the contents of [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) on a running VM, because these disks stay static in both paravirtualization modes, so add a block device before the VM starts.
- The `EFI` and `EFIWithSecureBoot` bootloaders, as well as initialization (`cloud-init` and Sysprep), because these guest operating systems don't support them.
- Guest OS information in the VM status and file system information.

You can install the QEMU guest agent in such an OS from an archived virtio-win release, and the VM does show `AgentReady`, but its version is too old for DP. The VM gets the `AgentVersionNotSupported` condition, guest OS information isn't collected, and there's nothing to update the agent to.

A snapshot with `requiredConsistency: true` also doesn't complete successfully, but for a different reason. DP requests a file system freeze, and the agent replies that the command is disabled in its build with the `guest-fsfreeze-status has been disabled for this instance` message. On Windows, the freeze goes through the VSS provider, which isn't in this build. The snapshot waits in the `Pending` phase for about five minutes and moves to `Failed` with the `FilesystemFreezeFailed` reason, so set `requiredConsistency: false` for such VMs.

With `enableParavirtualization: false`, one more limitation applies. There can be no more than four block devices in total, because the IDE bus provides two channels with two devices each.

Example configuration for a Windows XP virtual machine:

```yaml
spec:
  osType: Legacy
  bootloader: BIOS
  enableParavirtualization: false
  # other parameters...
```

The `bootloader` parameter defines the bootloader type of the virtual machine:

- `BIOS` (default): Uses the legacy BIOS.
- `EFI`: Uses the Unified Extensible Firmware Interface (UEFI/EFI).
  - `EFIWithSecureBoot`: Uses UEFI/EFI with Secure Boot support.

Example configuration for a Windows virtual machine:

```yaml
spec:
  osType: Windows
  bootloader: EFI
  # other parameters...
```

Example configuration for a Linux virtual machine (you can omit the default values):

```yaml
spec:
  osType: Generic
  bootloader: BIOS
  # other parameters...
```

{{< alert level="info" >}}
To boot Windows or Linux in UEFI mode, select `EFI` or `EFIWithSecureBoot`. For `EFIWithSecureBoot`, use an x86-64 image that supports UEFI Secure Boot. Check the image documentation for Secure Boot support. If you build your own image, keep the signed boot files from the distribution.
{{< /alert >}}

{{< alert level="warning" >}}
`EFIWithSecureBoot` needs a persistent volume for the Secure Boot state, and creating it needs a default StorageClass in the cluster. If there's none, the virtual machine doesn't start and stays in the `Pending` state, and its status says that the default StorageClass isn't found. As soon as a default StorageClass appears, the machine starts automatically.
{{< /alert >}}

With `EFIWithSecureBoot`, the firmware checks the bootloader signature from the first boot after the module creates the UEFI variable store. This applies to new VMs and to existing VMs if the module recreates the store. The firmware rejects unsigned bootloaders and bootloaders with revoked or untrusted signatures.

Module updates preserve the keys and signature databases in an existing UEFI variable store. If the databases were empty, they remain empty and signature verification stays disabled.

On the first start of a VM with `EFIWithSecureBoot` and more than 16 vCPUs, the firmware may restart the VM once before the OS boots. This lets the firmware adjust the amount of memory it reserves for virtual CPU data.

{{< alert level="warning" >}}
With Secure Boot enabled, Linux can start without a third-party driver. If the kernel requires a trusted signature, it rejects unsigned modules and modules signed with an unknown key.

If you use DKMS, follow the instructions for your distribution to check the module signature. If DKMS signs the module with a Machine Owner Key (MOK), the kernel must trust that key. On systems with `shim` and MokManager, enroll the public certificate in the VM as follows:

1. In the guest OS, run `sudo mokutil --import <path-to-certificate.der>` and set a one-time password. Record the certificate fingerprint from `sudo mokutil --list-new`.
1. Open the **VNC** tab on the VM page and reboot the guest OS. When MokManager prompts you, press any key and select `Enroll MOK`.
1. Check the certificate fingerprint. If it matches, enter the one-time password to enroll the key and select `Reboot`.
1. After startup, run `sudo mokutil --test-key <path-to-certificate.der>`. Run `sudo modprobe <module-name>` to check that the driver loads.

If the menu does not appear, check that the EFI system partition contains MokManager (`mmx64.efi` on x86-64) alongside `shim`.
{{< /alert >}}

The `enableParavirtualization` parameter controls the use of the `virtio` bus for attaching the virtual devices of the VM. A change to this parameter takes effect only after the VM restarts.

- `true` (default): The `virtio` bus is used for disks, network interfaces, and other devices, which gives better performance. You can change the contents of [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) on a running VM without a restart, adding and removing devices, if the disk is available on the node where the VM runs.
- `false`: Standard device emulation is used (SATA for disks, e1000 for network interfaces; IDE and RTL8139 for the `Legacy` OS type), which may be required for compatibility with older operating systems that lack `VirtIO` drivers. Changes to [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) on a running VM (adding and removing disks and images, including ISO) take effect after the VM restarts. To attach and detach disks without a restart, use the [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) (`vmbda`) resource, without changing the list in the VM specification.

{{< alert level="info" >}}
To use the paravirtualization mode (`virtio`), some operating systems require the matching drivers to be installed. If the drivers aren't installed, the VM may fail to boot or the devices may work incorrectly.
{{< /alert >}}

For the `Legacy` OS type, the default value `true` isn't a fit, because these operating systems have no built-in virtio drivers, so for a VM you're going to install from the original media, set `enableParavirtualization: false`, otherwise the installer reports that it found no hard drives. A warning is issued when creating and modifying such a VM.

Keep `enableParavirtualization: true` for a VM with the `Legacy` OS type only when the virtio drivers are already installed in the guest OS. Then the VM keeps the i440fx chipset and the `BIOS` bootloader, but gets disks on virtio-blk, the virtio-net adapter, and loses the four-device limit. The CD-ROM stays on the IDE bus, because virtio-blk has no drive.

To switch a system that's already installed:

1. Install the virtio drivers in the guest OS. For Windows XP, 2000, and Server 2003, take an archived virtio-win release, because the current releases no longer contain drivers for these systems, and install `viostor`, the virtio-blk driver. The package has no virtio-scsi driver for these operating systems.
1. Power off the VM.
1. Set `enableParavirtualization: true`.
1. Start the VM.

The order of the steps matters. The disk controller driver has to appear in the guest OS before the switch, not after, because the VM boots from that very controller. If the VM doesn't boot after the switch, set `enableParavirtualization: false` back and restart it. The disks return to the IDE bus and the guest OS boots as before.

Example configuration with paravirtualization disabled:

```yaml
spec:
  enableParavirtualization: false
  # other parameters...
```

### VM initialization scripts

Initialization scripts are designed for the initial configuration of a virtual machine when it starts.

The following initialization scripts are supported:

- [Cloud-Init](https://cloudinit.readthedocs.io).
- [Sysprep](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/sysprep--system-preparation--overview).

#### Cloud-Init

Cloud-Init is a tool for automatically configuring virtual machines at first boot. It performs a wide range of configuration tasks without manual intervention.

{{< alert level="info" >}}
The Cloud-Init configuration is written in YAML and has to start with the `#cloud-config` header at the beginning of the configuration block. For other possible headers and their purpose, see the [official cloud-init documentation](https://cloudinit.readthedocs.io/en/latest/explanation/format.html#headers-and-content-types).
{{< /alert >}}

Key Cloud-Init capabilities:

- creating users, setting passwords, adding SSH keys for access;
- automatically installing the required software at first boot;
- running arbitrary commands and scripts to configure the system;
- automatically starting and enabling system services (for example, [`qemu-guest-agent`](#guest-os-agent)).

Here are the typical scenarios.

1. Adding an SSH key for a [preinstalled user](admin_guide.html#image-resources-table) that may already be present in a cloud image (for example, the `ubuntu` user in official Ubuntu images). The name of such a user depends on the image. Check it in the documentation for your distribution.

   ```yaml
   #cloud-config
   ssh_authorized_keys:
     - ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQD... your-public-key ...
   ```

1. Creating a user with a password and an SSH key:

   ```yaml
   #cloud-config
   users:
     - name: cloud
       passwd: <PASSWORD_HASH>
       lock_passwd: false
       sudo: ALL=(ALL) NOPASSWD:ALL
       shell: /bin/bash
       ssh-authorized-keys:
         - ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQD... your-public-key ...
   ssh_pwauth: True
   ```

   Where `<PASSWORD_HASH>` is the password hash in quotes, generated with the `mkpasswd --method=SHA-512 --rounds=4096` command.

1. Installing packages and services:

   ```yaml
   #cloud-config
   package_update: true
   packages:
     - nginx
     - qemu-guest-agent
   runcmd:
     - systemctl daemon-reload
     - systemctl enable --now nginx.service
     - systemctl enable --now qemu-guest-agent.service
   ```

The following example shows how to pass the script to a virtual machine:

{{< tabs name="cloud-init-usage" >}}

{{% tab name="Using the CLI" %}}

You can embed a Cloud-Init script directly into the virtual machine specification, but such a script is limited to 2048 bytes:

```yaml
spec:
  provisioning:
    type: UserData
    userData: |
      #cloud-config
      package_update: true
      ...
```

For longer scripts or scripts with private data, create the virtual machine initialization script in a Secret resource. Here is an example of a Secret resource with a Cloud-Init script:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: cloud-init-example
data:
  userData: <base64 data>
type: provisioning.virtualization.deckhouse.io/cloud-init
```

A fragment of the virtual machine configuration that uses a Cloud-Init initialization script stored in a Secret resource:

```yaml
spec:
  provisioning:
    type: UserDataRef
    userDataRef:
      kind: Secret
      name: cloud-init-example
```

> The value of the `.data.userData` field has to be Base64-encoded. To encode it, use the `base64 -w 0` or `echo -n "content" | base64` command.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Create a virtual machine or select an existing one and click its name.
1. On the **Configuration** tab, scroll down to the **Cloud-init** toggle and enable it.
1. Select the input mode:
   - **Basic setup**: Fill in the **Username**, **Password**, and **Public SSH key** fields, and enable the **Unrestricted sudo access** toggle if required. DP builds the cloud-init configuration itself.
   - **Editing**: Enter the cloud-init configuration manually in the **Parameters** field. The used volume is shown below the field (no more than 2048 bytes). In the **Linked secret** field, you can select an existing initialization script, and its contents load into the field. If no secret is linked, the configuration is stored in the VM specification.
1. Click the **Save** button that appears (or **Create** when creating the VM).

You can store a script as a separate resource and reuse it for several VMs. To create such a resource:

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Initialization scripts**.
1. Click **Create**.
1. In the **Name** field, enter the script name, and in the **Type** field, select `cloud-init` or `sysprep`.
1. In the **Files** block, set the key in the **File name** field (`userData` by default), and enter the contents manually, drag a file to the field, or click it to upload a file.
1. Click **Create**.

The **Initialization scripts** section shows secrets of the `provisioning.virtualization.deckhouse.io/*` type, each with its name, type (`cloud-init` or `sysprep`), the list of keys, and the resource age. To make a virtual machine use such a script, reference it in the [`.spec.provisioning.userDataRef`](cr.html#virtualmachine-v1alpha2-spec-provisioning-userdataref) parameter.

{{% /tab %}}

{{< /tabs >}}

#### Sysprep

To configure virtual machines running Windows with Sysprep, only the Secret resource option is supported.

Here is an example of a Secret resource with a Sysprep script:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: sysprep-example
data:
  unattend.xml: <base64 data>
type: provisioning.virtualization.deckhouse.io/sysprep
```

{{< alert level="info" >}}
The value of the `.data.unattend.xml` field has to be Base64-encoded. To encode it, use the `base64 -w 0` or `echo -n "content" | base64` command.
{{< /alert >}}

A fragment of the virtual machine configuration that uses a Sysprep initialization script in a Secret resource:

```yaml
spec:
  provisioning:
    type: SysprepRef
    sysprepRef:
      kind: Secret
      name: sysprep-example
```

### Guest OS agent

Install QEMU Guest Agent in the guest system so that DP can interact with the operating system inside the VM. The agent is needed for three things:

- it makes consistent disk and VM snapshots possible;
- it reports information about the running system, and that information lands in the [`.status.guestOSInfo`](cr.html#virtualmachine-v1alpha2-status-guestosinfo) block;
- it shows that the operating system has actually booted, rather than just the virtual machine having started.

DP works with `qemu-guest-agent` version 5.2.0 and later. To check the installed version, run the following command:

```bash
qemu-guest-agent --version
```

Guest system information looks like this:

```yaml
status:
  guestOSInfo:
    id: fedora
    kernelRelease: 6.11.4-301.fc41.x86_64
    kernelVersion: "#1 SMP PREEMPT_DYNAMIC Sun Oct 20 15:02:33 UTC 2024"
    machine: x86_64
    name: Fedora Linux
    prettyName: Fedora Linux 41 (Cloud Edition)
    version: 41 (Cloud Edition)
    versionId: "41"
```

The `AGENT` column shows whether the agent is running:

```bash
d8 k get vm -o wide
```

Example output:

```console {.nowrap-default}
NAME     PHASE     UPTIME   CORES   COREFRACTION   MEMORY   NEED RESTART   AGENT   MIGRATABLE   NODE           IPADDRESS    AGE
fedora   Running   5d21h    6       5%             8000Mi   False          True    True         virtlab-pt-1   10.66.10.1   5d21h
```

Install the agent with the command for your distribution and start the service:

```bash
# Debian and derivatives.
sudo apt install qemu-guest-agent

# CentOS and derivatives.
sudo yum install qemu-guest-agent

sudo systemctl enable --now qemu-guest-agent
```

For Linux, it's convenient to automate the installation with an initialization script:

```yaml
#cloud-config
package_update: true
packages:
  - qemu-guest-agent
runcmd:
  - systemctl enable --now qemu-guest-agent.service
```

The agent doesn't need any configuration after installation. If your snapshots need application data consistency, put the preparation scripts in the `/etc/qemu-ga/hooks.d/` directory on Debian and Ubuntu, or `/etc/qemu/fsfreeze-hook.d/` on RHEL, CentOS, and Fedora. The scripts have to be executable, and the agent runs them before the file system freeze and after the thaw, so you don't have to stop the application services.

### Connecting to a virtual machine

You can connect to a virtual machine (VM) in four ways. The first is a remote management protocol such as SSH, which you configure in the guest OS yourself. The second is the serial console. The third is VNC. The fourth is SPICE, if it is enabled for the machine.

{{< tabs name="vm-connect" >}}

{{% tab name="Using the CLI" %}}

Serial console:

```bash
d8 v console linux-vm
```

Example output:

```console {.nowrap-default}
Successfully connected to linux-vm console. The escape sequence is ^]
linux-vm login: cloud
Password: cloud
```

To exit the console, press `Ctrl+]`.

Connecting over VNC:

```bash
d8 v vnc linux-vm
```

Connecting over SPICE:

```bash
d8 v spice linux-vm
```

Connecting over SSH:

```bash
d8 v ssh cloud@linux-vm
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. Go to the **TTY** tab to work with the serial console, or to the **VNC** tab to connect over VNC.

{{% /tab %}}

{{< /tabs >}}

The serial console and VNC are exclusive, only one user works in them, and a new connection disconnects whoever is already working with the machine.

Before connecting, `d8 v console` and `d8 v vnc` report who took the stream and since when, and offer a choice:

```console {.nowrap-default}
The serial console of linux-vm is in use:
  user       serviceaccount default/alice
  connected  12 minutes ago (14:32), from the d8 v command line

Connect and disconnect them? [y] yes  [N] no  [w] wait until free:
```

The `w` answer means waiting until the other user disconnects and connecting automatically. Pressing Enter cancels the connection, because the safe option is selected by default. The `--force` flag connects without asking, and it's also what you need for a non-interactive run in a script.

{{< alert level="info" >}}
The serial console doesn't resize the terminal automatically. If the command output wraps incorrectly, set the size manually with the `stty rows <ROWS> cols <COLUMNS>` command, for example `stty rows 50 cols 200`. When the `xterm` package is installed in the system, the `resize` command does the same job.
{{< /alert >}}

#### SPICE

SPICE is a second remote display protocol that, unlike VNC, brings the sound of the guest system, redirects USB devices from your computer into it, and shares a clipboard with it. It works alongside VNC, so open VNC sessions and the web interface keep working.

SPICE is disabled by default. To turn it on, set the [`.spec.spice.enabled`](cr.html#virtualmachine-v1alpha2-spec-spice-enabled) parameter and restart the machine:

```yaml
spec:
  spice:
    enabled: true
```

Together with SPICE, the machine gets a virtio-gpu video adapter. If the guest system has no driver for it, as in Windows 7 and Windows XP, set another adapter model with the `virtualization.deckhouse.io/video` annotation, using the `vga`, `bochs`, or `ramfb` value.

A shared clipboard, a resize to the client window, and a local cursor are added by the SPICE guest agent. Install it in the guest system, on Linux it's the `spice-vdagent` package, on Windows it's `spice-guest-tools`.

Connecting requires the `remote-viewer` client from the `virt-viewer` package, and the `d8 v spice` command opens it for you. If you don't have such a client, run the proxy alone and connect with your own client to the port the command prints:

```bash
d8 v spice linux-vm --proxy-only
```

{{< alert level="warning" >}}
The SPICE display is exclusive the same way the serial console and VNC are, and `d8 v spice` warns you before disconnecting whoever is already connected.

SPICE reserves memory whether a client is connected or not. This memory is part of the machine overhead, so on the node the machine takes more memory than its specification asks for.
{{< /alert >}}

### Startup policy and VM state management

The startup policy determines how DP maintains the machine state. It's set by the [`.spec.runPolicy`](cr.html#virtualmachine-v1alpha2-spec-runpolicy) parameter:

- `AlwaysOnUnlessStoppedManually`: The default option. The machine always runs, and you can stop it only manually.
- `AlwaysOn`: The machine always runs, and even after a shutdown from the guest OS DP starts it again.
- `Manual`: You manage the machine state yourself.
- `AlwaysOff`: The machine is always off, and you can't start it.

You can manage the machine state in two ways, by creating a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource or by using the `d8` utility. The resource describes the action declaratively, and the utility creates the same resource for you.

| `d8` command   | Operation type | Action                       |
| -------------- | -------------- | ---------------------------- |
| `d8 v stop`    | `Stop`         | Stop the VM                  |
| `d8 v start`   | `Start`        | Start the VM                 |
| `d8 v restart` | `Restart`      | Restart the VM               |
| `d8 v evict`   | `Evict`        | Evict the VM to another node |
| `d8 v migrate` | `Migrate`      | Migrate the VM to another node |

The following example shows how to perform an operation on a virtual machine:

{{< tabs name="vm-operations" >}}

{{% tab name="Using the CLI" %}}

The easiest way to restart a machine is with the `d8` utility:

```bash
d8 v restart linux-vm
```

The same operation with a resource:

```bash
d8 k create -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineOperation
metadata:
  generateName: restart-linux-vm-
spec:
  virtualMachineName: linux-vm
  # Type of the operation to perform.
  type: Restart
EOF
```

The list of operations shows the result:

```bash
d8 k get virtualmachineoperation

# Short form of the command.
d8 k get vmop
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

The startup policy is set on the machine page:

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. On the **Configuration** tab, scroll down to the **Life cycle** section.
1. Select the policy you need from the **Startup policy** list.

Operations are available from the machine list:

1. Go to **Virtualization** → **Virtual machines**.
1. Select the virtual machine you need from the list and click the ellipsis button.
1. In the menu that opens, select the operation.

{{% /tab %}}

{{< /tabs >}}

Only one operation runs at a time for a single machine. A new operation either supersedes the active one or fails, and which of the two happens depends on the pair of types:

| Active operation                        | What can supersede it                     |
| --------------------------------------- | ----------------------------------------- |
| `Start`                                 | `Stop`                                    |
| `Stop` or `Restart` without `force`     | `Stop` or `Restart` with `force: true`    |
| `Migrate`, `Evict`                      | `Stop`, `Restart`                         |
| `Stop` or `Restart` with `force: true`  | nothing                                   |

A superseded operation moves to the `Superseded` phase. An operation that can't supersede the active one moves to the `Failed` phase, so you have to create it again after the active one finishes. Restore and clone operations don't supersede other operations.

### Changing the VM configuration

You can change the configuration of a virtual machine (VM) at any time after creation. On a powered-off machine, the changes apply right away, and on a running one it depends on what exactly you changed.

| Configuration block                                                                                             | How it applies on a running VM                                                                                                                                                                                                                                                |
|-----------------------------------------------------------------------------------------------------------------|-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `.metadata.labels`                                                                                              | Right away, and it propagates to the VM pod                                                                                                                                                                                                                                   |
| `.metadata.annotations`                                                                                         | Right away, and it propagates to the VM pod                                                                                                                                                                                                                                   |
| [`.spec.liveMigrationPolicy`](cr.html#virtualmachine-v1alpha2-spec-livemigrationpolicy)                         | Right away                                                                                                                                                                                                                                                                    |
| [`.spec.runPolicy`](cr.html#virtualmachine-v1alpha2-spec-runpolicy)                                             | Right away                                                                                                                                                                                                                                                                    |
| [`.spec.disruptions.restartApprovalMode`](cr.html#virtualmachine-v1alpha2-spec-disruptions-restartapprovalmode) | Right away                                                                                                                                                                                                                                                                    |
| [`.spec.affinity`](cr.html#virtualmachine-v1alpha2-spec-affinity)                                               | Right away in commercial Deckhouse Platform editions, a restart is required in Deckhouse Platform Open                                                                                                                                                                        |
| [`.spec.nodeSelector`](cr.html#virtualmachine-v1alpha2-spec-nodeselector)                                       | Right away in commercial Deckhouse Platform editions, a restart is required in Deckhouse Platform Open                                                                                                                                                                        |
| [`.spec.tolerations`](cr.html#virtualmachine-v1alpha2-spec-tolerations)                                         | Without a restart in commercial Deckhouse Platform editions. The new rules take effect the next time the VM is placed on a node. A restart is required in Deckhouse Platform Open                                                                                             |
| [`.spec.cpu.cores`](cr.html#virtualmachine-v1alpha2-spec-cpu-cores)                                             | Without a restart if [changing the number of cores without a restart](#changing-the-number-of-cores-without-a-restart) is enabled in commercial Deckhouse Platform editions, otherwise a restart is required                                                                  |
| [`.spec.cpu.coreFraction`](cr.html#virtualmachine-v1alpha2-spec-cpu-corefraction)                               | As `.spec.cpu.cores`, except that a change to or from 100% always requires a restart                                                                                                                                                                                          |
| [`.spec.memory.size`](cr.html#virtualmachine-v1alpha2-spec-memory-size)                                         | An increase applies without a restart if [changing the amount of memory without a restart](#changing-the-amount-of-memory-without-a-restart) is enabled in commercial Deckhouse Platform editions. A decrease requires a restart                                              |
| [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs)                                 | Adding and removing disks and images applies without a restart if paravirtualization is enabled (`.spec.enableParavirtualization: true`, the default), otherwise a restart is required. On a VM with `osType: Legacy`, a disk attached at startup is detached after a restart |
| [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks)                                               | Adding and removing additional networks (`Network`, `ClusterNetwork`) applies on a running VM if the guest OS supports attaching interfaces on the fly. A change to the main network (`Main`) or to an `UnderlayNetwork` network, including its `vlanID`, requires a restart  |
| [`.spec.usbDevices`](cr.html#virtualmachine-v1alpha2-spec-usbdevices)                                           | [Attaching and detaching USB devices](#attaching-a-usb-device-to-a-vm) applies right away                                                                                                                                                                                     |
| [`.spec.provisioning`](cr.html#virtualmachine-v1alpha2-spec-provisioning)                                       | Removing a Cloud-Init script applies without a restart, any other change requires a restart                                                                                                                                                                                   |
| Other `.spec` fields                                                                                            | A restart is required                                                                                                                                                                                                                                                         |

The following example shows how to change the configuration of a virtual machine:

{{< tabs name="vm-config" >}}

{{% tab name="Using the CLI" %}}

The following example changes the number of cores.

1. Check how many cores the guest OS sees now:

   ```bash
   d8 v ssh cloud@linux-vm --command "nproc"
   ```

   Example output:

   ```console
   1
   ```

1. Set the new number of cores:

   ```bash
   d8 k patch vm linux-vm --type merge -p '{"spec":{"cpu":{"cores":2}}}'

   # You can achieve the same result by editing the resource.
   d8 k edit vm linux-vm
   ```

1. Verify that the change is accepted but not applied yet. The guest OS still sees one core, and the list of pending changes isn't empty:

   ```bash
   d8 k get vm linux-vm -o jsonpath="{.status.restartAwaitingChanges}" | jq .
   ```

   Example output:

   ```json
   [
     {
       "currentValue": 1,
       "desiredValue": 2,
       "operation": "replace",
       "path": "cpu.cores"
     }
   ]
   ```

   The `NEED RESTART` column shows the same:

   ```bash
   d8 k get vm linux-vm -o wide
   ```

   Example output:

   ```console {.nowrap-default}
   NAME       PHASE     UPTIME   CORES   COREFRACTION   MEMORY   NEED RESTART   AGENT   MIGRATABLE   NODE           IPADDRESS     AGE
   linux-vm   Running   5m16s    2       100%           1Gi      True           True    True         virtlab-pt-1   10.66.10.13   5m16s
   ```

1. Restart the machine:

   ```bash
   d8 v restart linux-vm
   ```

1. Check the result. After the restart, the [`.status.restartAwaitingChanges`](cr.html#virtualmachine-v1alpha2-status-restartawaitingchanges) block is empty and the guest OS sees two cores:

   ```bash
   d8 v ssh cloud@linux-vm --command "nproc"
   ```

   Example output:

   ```console
   2
   ```

By default, you confirm the restart. To make DP apply the changes itself, set the [`.spec.disruptions.restartApprovalMode`](cr.html#virtualmachine-v1alpha2-spec-disruptions-restartapprovalmode) parameter to `Automatic`:

```yaml
spec:
  disruptions:
    restartApprovalMode: Automatic
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. Make the changes on the **Configuration** tab. If the machine has to be restarted, DP shows a warning and the list of pending changes.
1. To make the changes apply without your confirmation, scroll down to the **Life cycle** section, enable the **Auto-apply changes** toggle, and click **Save**.

{{% /tab %}}

{{< /tabs >}}

#### Changing the number of cores without a restart

You can change the number of cores of a running machine without rebooting it, if the change is applicable through live migration. Within the current CPU topology, you can both add and remove cores.

The feature is disabled by default. To enable it, an administrator adds `HotplugCPUWithLiveMigration` to the [`.spec.settings.featureGates`](admin_guide.html#module-parameters) parameter:

```yaml
kind: ModuleConfig
metadata:
  name: virtualization
spec:
  settings:
    featureGates:
      - HotplugCPUWithLiveMigration
```

In the web interface, the same toggle is called **Change CPU without reboot** and is located in the **Experimental features** block on the **System** tab, in **Deckhouse** → **Modules** → `virtualization` → **Configuration**. Only a DP administrator has the rights for this.

When the feature is enabled and the new [`.spec.cpu.cores`](cr.html#virtualmachine-v1alpha2-spec-cpu-cores) value stays within the current topology, DP applies the change by live migration. If the change requires a different topology, the machine has to be rebooted. The topology calculation rules are described in [CPU topologies](#cpu-topologies).

{{< tabs name="vm-cpu-change" >}}

{{% tab name="Using the CLI" %}}

Set the new number of cores:

```bash
d8 k patch vm linux-vm --type merge -p '{"spec":{"cpu":{"cores":4}}}'
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. On the **Configuration** tab, in the **Resources** section, set the new value in the **CPU cores** field.
1. Click the **Save** button that appears.

{{% /tab %}}

{{< /tabs >}}

The guest OS doesn't always bring new cores into service on its own, especially after a live migration. In Linux, a core is brought online through sysfs:

```bash
echo 1 > /sys/devices/system/cpu/cpu1/online
```

To make this happen automatically, add a `udev` rule:

```bash {.nowrap-default}
cat <<'EOF' > /etc/udev/rules.d/99-hotplug-cpu.rules
SUBSYSTEM=="cpu",ACTION=="add",RUN+="/bin/sh -c '[ ! -e /sys$devpath/online ] || echo 1 > /sys$devpath/online'"
EOF
```

The cores brought into service appear in the output of `nproc`, `cat /proc/cpuinfo`, and `top`.

When you reduce the number of cores within the current topology, the distribution of cores across sockets is preserved.

#### Changing the amount of memory without a restart

You can increase the amount of memory of a running VM without a restart. A decrease requires a restart.

The feature is disabled by default. To enable it, an administrator adds `HotplugMemoryWithLiveMigration` to the [`.spec.settings.featureGates`](admin_guide.html#module-parameters) parameter:

```yaml
kind: ModuleConfig
metadata:
  name: virtualization
spec:
  settings:
    featureGates:
      - HotplugMemoryWithLiveMigration
```

In the web interface, the toggle is called **Change memory without reboot** and is located in the same place, in the **Experimental features** block of the module settings.

When the feature is enabled, Deckhouse Platform applies the new [`.spec.memory.size`](cr.html#virtualmachine-v1alpha2-spec-memory-size) value by live migration under three conditions:

- The new value is greater than the current one.
- The initial amount of memory is 1 GiB or more.
- The VM permits live migration.

If one of these conditions is not true, the platform applies the change after a restart of the VM.

Live migration increases memory up to 256 GiB. The platform writes this ceiling into the VM configuration at the first start.

{{< alert level="info" >}}
The feature does not apply to the VMs that already run. Such a VM accepts the first memory increase only after a restart. The platform applies later increases by live migration.
{{< /alert >}}

{{< tabs name="vm-memory-change" >}}

{{% tab name="Using the CLI" %}}

Set the new memory size:

```bash
d8 k patch vm linux-vm --type merge -p '{"spec":{"memory":{"size":"4Gi"}}}'
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. On the **Configuration** tab, in the **Resources** section, set the new value in the **Memory size** field.
1. Click the **Save** button that appears.

{{% /tab %}}

{{< /tabs >}}

As with cores, the guest OS may not bring new memory blocks into service on its own. In Linux, a block is brought online through sysfs, and the device name is visible in the `lsmem` output or in the `/sys/bus/memory/devices/` directory:

```bash
echo 1 > /sys/bus/memory/devices/memoryXXX/online
```

To make this happen automatically, add a `udev` rule:

```bash {.nowrap-default}
cat <<'EOF' > /etc/udev/rules.d/99-hotplug-memory.rules
SUBSYSTEM=="memory",ACTION=="add",DEVPATH=="/devices/system/memory/memory[0-9]*", TEST=="state", ATTR{state}!="online", ATTR{state}="online"
EOF
```

#### When a change without a restart doesn't apply

If the node can't apply a new number of cores, CPU core fraction, or amount of memory in place, Deckhouse Platform moves the machine to another node by live migration. Until the change applies, the `ConfigurationApplied` condition has the `False` status and explains what happens to it.

- If the live migration fails, Deckhouse Platform retries it after 5, 10, and 15 minutes. After four failed attempts, the machine keeps running with the previous resources, and a restart is required.
- If the machine has moved but the change hasn't applied within a minute, Deckhouse Platform moves it once more. If the change still hasn't applied after the second move, a restart is required.
- A new CPU change made while the previous one is pending waits until the previous one applies. The other changes of the machine apply as usual.

A share selected automatically never requires a restart, see [Automatic coreFraction (Auto)](#automatic-corefraction-auto).

### Placing VMs on nodes

Four mechanisms control where exactly a virtual machine (VM) starts:

- [`.spec.nodeSelector`](cr.html#virtualmachine-v1alpha2-spec-nodeselector): The simplest way, it selects nodes with the required labels.
- [`.spec.affinity.nodeAffinity`](cr.html#virtualmachine-v1alpha2-spec-affinity-nodeaffinity): Sets the preferred nodes for placement.
- [`.spec.affinity.virtualMachineAndPodAffinity`](cr.html#virtualmachine-v1alpha2-spec-affinity-virtualmachineandpodaffinity): Places the machine next to other machines and workloads.
- [`.spec.affinity.virtualMachineAndPodAntiAffinity`](cr.html#virtualmachine-v1alpha2-spec-affinity-virtualmachineandpodantiaffinity): On the contrary, spreads them across different nodes.

Conditions can be hard or soft. A hard `requiredDuringSchedulingIgnoredDuringExecution` condition is mandatory, and the machine doesn't start if there's no suitable node. A soft `preferredDuringSchedulingIgnoredDuringExecution` condition is taken into account by the scheduler where possible.

All rules, including [`.spec.nodeSelector`](cr.html#virtualmachine-v1alpha2-spec-nodeselector) from the VM class, apply together. If at least one hard condition can't be met, the machine stays in the `Pending` phase. So set consistent rules, prefer combinations of labels over single hard restrictions, and keep spare nodes for critical workloads. Also consider the startup order: if one machine has to end up next to another, the second one has to start first. If the nodes you need have `taints`, add the matching `tolerations` to the machine.

{{< alert level="info" >}}
When you change the placement rules of a running machine and its current node no longer meets the new requirements, in commercial editions DP moves the machine by live migration, and in DP Open the changes apply only after a reboot. A machine that already meets the new requirements stays where it is.
{{< /alert >}}

To set the placement rules in the web interface:

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. On the **Configuration** tab, scroll down to the **VM placement** toggle.
1. Select the input mode. In the **Basic setup** mode, the rules are set with the **Co-location** and **Separate placement** toggles, and in the **Editing** mode, the placement block is set manually as YAML.
1. Enable the toggle you need and fill in the fields. The **Select rule mode** field offers **Required** (`requiredDuringSchedulingIgnoredDuringExecution`) and **Preferred** (`preferredDuringSchedulingIgnoredDuringExecution`), and the **Placement rule** field offers placement relative to other VMs or relative to node labels.
1. Click the **Save** button that appears.

#### Tolerance to node restrictions

`Tolerations` let a VM start on nodes with restrictions (`taints`) that otherwise block scheduling. This is useful when you need to run VMs on special nodes (for example, test nodes) or nodes with certain characteristics.

Here is an example of using `tolerations` to allow a start on nodes with the `node.deckhouse.io/group=:NoSchedule` taint:

```yaml
spec:
  tolerations:
    - key: "node.deckhouse.io/group"
      operator: "Exists"
      effect: "NoSchedule"
```

Each element of the `tolerations` list has to match a `taint` on the node for the VM to be placed on that node.

{{< alert level="info" >}}
To view information about cluster nodes (including `taints`), you need a user role with access to cluster-level resources.
{{< /alert >}}

To view the `taints` on cluster nodes, run the following command:

```bash
d8 k get nodes -o custom-columns=NAME:.metadata.name,TAINTS:.spec.taints
```

To view detailed information about a node, run the following command:

```bash
d8 k describe node <NODE_NAME>
```

#### Simple label binding (nodeSelector)

`nodeSelector` is the simplest way to control the placement of virtual machines using a set of labels. It lets you specify which nodes virtual machines can start on by selecting nodes with the required labels.

```yaml
spec:
  nodeSelector:
    disktype: ssd
```

![Diagram of node selection with nodeSelector](images/placement-nodeselector.png)

In this example, the cluster has three nodes, two of them with fast disks (`disktype=ssd`) and one with slow ones (`disktype=hdd`). The virtual machine is placed only on nodes that have the `disktype` label with the `ssd` value.

To perform the operation in the web interface in the [placement section](#placing-vms-on-nodes):

1. Enable the **Co-location** toggle.
1. In the **Select rule mode** field, select **Required**.
1. In the **Placement rule** field, select **On selected nodes**.
1. In the **How to identify the node group** field, select **By labels** and specify the node labels (for example, `disktype: ssd`); the **By name** option lets you select specific nodes.
1. Click the **Save** button that appears.

#### Preferred binding (Affinity)

`Affinity` provides more flexible and powerful tools compared to `nodeSelector`. It lets you set "preferences" and "requirements" for the placement of virtual machines. `Affinity` supports two kinds: `nodeAffinity` and `virtualMachineAndPodAffinity`.

`nodeAffinity` defines the nodes to run a VM on using label selector expressions.

Here is an example of using `nodeAffinity` with a hard rule:

```yaml
spec:
  affinity:
    nodeAffinity:
      requiredDuringSchedulingIgnoredDuringExecution:
        nodeSelectorTerms:
          - matchExpressions:
              - key: disktype
                operator: In
                values:
                  - ssd
```

![Diagram of node selection with nodeAffinity](images/placement-node-affinity.png)

In this example, the cluster has three nodes, two of them with fast disks (`disktype=ssd`) and one with slow ones (`disktype=hdd`). The virtual machine is placed only on nodes that have the `disktype` label with the `ssd` value.

If you use a soft requirement (`preferredDuringSchedulingIgnoredDuringExecution`), then when there are no resources to run the VM on nodes with `disktype=ssd` disks, it's scheduled on a node with `disktype=hdd` disks.

`virtualMachineAndPodAffinity` controls the placement of virtual machines relative to other virtual machines. It lets you set a preference for placing virtual machines on the same nodes where certain virtual machines are already running.

Here is an example of a soft rule:

```yaml
spec:
  affinity:
    virtualMachineAndPodAffinity:
      preferredDuringSchedulingIgnoredDuringExecution:
        - weight: 1
          podAffinityTerm:
            labelSelector:
              matchLabels:
                server: database
            topologyKey: "kubernetes.io/hostname"
```

![Diagram of placing a machine next to a machine selected by labels](images/placement-vm-affinity.png)

In this example, the virtual machine is placed only on nodes that already run a virtual machine with the `server: database` label. The rule is soft (`preferred`), so if there are no such nodes, the machine starts on any suitable one.

To place VMs across availability zones (instead of pinning them to specific nodes), set `topologyKey: topology.kubernetes.io/zone` ([Placing VMs across availability zones](#placing-vms-across-availability-zones)).

To set "preferences" and "requirements" for the placement of virtual machines in the web interface, in the [placement section](#placing-vms-on-nodes):

1. Enable the **Co-location** toggle, which corresponds to the `spec.affinity.virtualMachineAndPodAffinity` settings.
1. In the **Select rule mode** field, select **Required** or **Preferred**.
1. In the **Placement rule** field, select **On nodes with selected VMs**.
1. In the **Select labels** field, select the labels of the VMs you need from the list or enter your own in the `key: value` format.
1. Click the **Save** button that appears.

#### Avoiding co-location (AntiAffinity)

`AntiAffinity` is used to prevent VMs from being placed together on nodes. It's useful for fault tolerance or load balancing.

{{< alert level="warning" >}}
Be careful with hard requirements in small clusters that have few nodes to run virtual machines on. If the `virtualMachineAndPodAntiAffinity` parameter with the `requiredDuringSchedulingIgnoredDuringExecution` type is used for virtual machines, it means that each VM copy has to be placed on a separate node. With a limited number of nodes in the cluster, this can lead to a situation where some VMs can't start because of a lack of available nodes.
{{< /alert >}}

The terms `Affinity` and `AntiAffinity` describe the relationships between virtual machines. There's no such antonym for nodes, but you can achieve the same result through `nodeAffinity` with the `NotIn` operator, excluding the nodes you need.

Here is an example of using `virtualMachineAndPodAntiAffinity`:

```yaml
spec:
  affinity:
    virtualMachineAndPodAntiAffinity:
      requiredDuringSchedulingIgnoredDuringExecution:
        - labelSelector:
            matchLabels:
              server: database
          topologyKey: "kubernetes.io/hostname"
```

![Diagram of placing a machine away from a machine selected by labels](images/placement-vm-antiaffinity.png)

In this example, the virtual machine being created isn't placed on the same node as a virtual machine with the `server: database` label.

To place VMs across availability zones (instead of pinning them to specific nodes), set `topologyKey: topology.kubernetes.io/zone` ([Placing VMs across availability zones](#placing-vms-across-availability-zones)).

To configure the prevention of co-locating VMs on nodes in the web interface, in the [placement section](#placing-vms-on-nodes):

1. Enable the **Separate placement** toggle, which corresponds to the `spec.affinity.virtualMachineAndPodAntiAffinity` settings.
1. In the **Select rule mode** field, select **Required** or **Preferred**.
1. In the **Placement rule** field, select **On nodes with selected VMs**.
1. In the **Select labels** field, select the labels of the VMs you don't want the machine placed next to, or enter your own label in the `key: value` format.
1. Click the **Save** button that appears.

#### Placing VMs across availability zones

Placement rules work not only at the node level, but also at the availability zone level.

{{< alert level="info" >}}
Availability zones have to be configured on the cluster nodes in advance. To do this, the nodes have to have the `topology.kubernetes.io/zone` label with the availability zone specified.
{{< /alert >}}

The examples above use `topologyKey: "kubernetes.io/hostname"`, which places VMs on the same node. To place VMs across availability zones instead of nodes, use `topologyKey: "topology.kubernetes.io/zone"`.

With `Affinity` and `topologyKey: "topology.kubernetes.io/zone"`, VMs are placed in the same availability zone where a virtual machine with the specified labels is present.

With `AntiAffinity` and `topologyKey: "topology.kubernetes.io/zone"`, VMs aren't placed in the same availability zone as a virtual machine with the specified labels. This is useful for fault tolerance when distributing VMs across different availability zones.

To view the availability zones on cluster nodes (if those zones are set), run the following command:

```bash
d8 k get nodes -o custom-columns=NAME:.metadata.name,ZONE:.metadata.labels.topology\.kubernetes\.io/zone
```

### VM priority classes

A priority class determines which workloads the scheduler preempts first when the nodes don't have enough resources to start a new workload. Deckhouse Platform creates a set of priority classes (PriorityClass) in the cluster. A virtual machine (VM) selects a class with the [`.spec.priorityClassName`](cr.html#virtualmachine-v1alpha2-spec-priorityclassname) parameter. A VM with a higher priority can preempt VMs and other workloads with a lower priority from a node. Only a workload with an even higher priority can preempt the VM itself.

If the parameter isn't set, the VM gets the default `develop` class, the lowest of the classes intended for applications. The list of classes, their values, and purpose is given in the [Priority classes](/products/kubernetes-platform/documentation/v1/admin/configuration/app-scaling/pod-eviction/priority-classes.html) section of the platform documentation. Choose a class based on the environment and the criticality of the VM, and don't use the classes reserved for cluster components.

Example of setting the `production-high` priority class for a VM:

```yaml
spec:
  priorityClassName: production-high
```

A class with the specified name has to exist in the cluster, otherwise the VM doesn't start. A change of the priority class of a running VM applies after its restart. If the VM doesn't start and stays in the `Pending` phase, the `Running` condition in the VM status shows the scheduler's reason.

No live migration happens on preemption. A preempted VM receives a shutdown signal, and the guest OS stops within the time from the [`.spec.terminationGracePeriodSeconds`](cr.html#virtualmachine-v1alpha2-spec-terminationgraceperiodseconds) parameter, 60 seconds by default. If the VM doesn't stop within this time, the platform terminates it forcibly. Increase this value if the applications in the VM need more time to stop correctly. Then the platform starts the VM again on a suitable node if the [`.spec.runPolicy`](cr.html#virtualmachine-v1alpha2-spec-runpolicy) startup policy is `AlwaysOn` or `AlwaysOnUnlessStoppedManually`. With `Manual`, the VM stays off until you start it manually. So assign critical VMs a higher class than the other workloads on the same nodes.

The priority class also applies to live migration. The VM keeps its class on the target node. So migrating a VM with a high priority can preempt workloads with a lower priority from that node.

### Attaching block devices (disks and images)

You can attach disks and images to a virtual machine (VM). They're described as block devices (BlockDevices).

Block device types and access modes:

| Block device type                                                          | Comment                                                           |
|----------------------------------------------------------------------------|-------------------------------------------------------------------|
| [VirtualImage](cr.html#virtualimage)               | Attached in read-only mode, or as a CD-ROM for ISO images.        |
| [ClusterVirtualImage](cr.html#clustervirtualimage) | Attached in read-only mode, or as a CD-ROM for ISO images.        |
| [VirtualDisk](cr.html#virtualdisk)                 | Attached in read-write mode.                                      |

There are two ways to attach devices:

- Through the VM specification ([`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs)): The disks are listed in the [VirtualMachine](cr.html#virtualmachine) configuration, and the boot order is set for them (by position in the list or through the `bootOrder` field). Recommended when configuring a VM manually, and when you need control over the boot order (for example, an ISO for OS installation).
- Through [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) (`vmbda`): The disk is attached as a separate resource and doesn't take part in the boot order. Disks are attached through the `virtio-scsi` bus, regardless of the `enableParavirtualization` value. Recommended for automation and when you don't have the rights to edit the VM.

With `enableParavirtualization: true`, both ways let you attach and detach disks on a running VM without a reboot, if the disk is available on the node where it runs. With `enableParavirtualization: false`, the contents of [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) on a running VM change only after a reboot; to attach and detach disks without a reboot, use [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) (`vmbda`).

{{< alert level="warning" >}}
When paravirtualization is disabled (`enableParavirtualization: false`), the devices from [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) work on the SATA bus, and on the IDE bus for the `Legacy` OS type. On a running VM, changes to this list, including attaching and detaching an ISO image, take effect only after a reboot.

Disks attached through [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) use the `virtio-scsi` bus and are attached without a reboot, if the guest OS has the driver for this bus. For the `Legacy` OS type with paravirtualization disabled, such an attachment is rejected, because the IDE bus doesn't support attaching on the fly: add the device to [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) and restart the VM.
{{< /alert >}}

You can attach a disk to a running VM only when the storage is available on the cluster node where the virtual machine runs. When creating and updating a VM, and when creating a [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment), the placement rules (`nodeSelector`, `affinity`, `tolerations`) of the volume, the virtual machine, and the VM class are taken into account, and they have to share at least one valid placement. If the VM is already running on a specific node, the new disk has to be available on that node.

While a live migration of the machine is preparing the target node, a disk can be neither attached nor detached. A new [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) resource stays in the `Pending` phase with the `BlockedByMigration` reason in the `Attached` condition, and a deleted one stays in the `Terminating` phase, and both finish once the migration completes. While the migration is still queued and the target node isn't being prepared yet, attaching and detaching work as usual.

#### Attaching through the VM specification

The devices listed in the machine specification are attached at startup and stay in place for the whole run. Their list is set in the [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) field of the [VirtualMachine](cr.html#virtualmachine) resource.

By default, the boot order matches the order of the devices in the list, and the optional `bootOrder` field lets you set it explicitly (a lower value means a higher priority). If `bootOrder` is specified for at least one device, only the devices with a set `bootOrder` get into the boot chain. Integers from 1 and up are allowed, unique within the list. When a device is removed from the list, the boot order is recalculated for the remaining devices.

A change to the order of devices in the list or to the `bootOrder` values takes effect after the VM reboots. For example, you can attach an ISO image for OS installation with the boot priority you need, and remove it from the list after the installation. If the VM has paravirtualization disabled (`enableParavirtualization: false`), edits to [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) on a running VM, including ones with an ISO image, apply after the VM reboots.

{{< tabs name="bd-spec" >}}

{{% tab name="Using the CLI" %}}

A fragment of the virtual machine configuration with block devices and an explicit boot order:

```yaml
spec:
  blockDeviceRefs:
    - kind: VirtualDisk
      name: <VD_NAME>
      bootOrder: 1
    - kind: VirtualImage
      name: <VI_NAME>
      bootOrder: 2
```

To attach a disk to a running virtual machine, add it to the [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) list:

```yaml
spec:
  blockDeviceRefs:
    - kind: VirtualDisk
      name: <VD_NAME>
    - kind: VirtualImage
      name: <VI_NAME>
    - kind: VirtualDisk
      name: <ADDITIONAL_DISK_NAME>
```

To detach a disk, remove it from the list. With `enableParavirtualization: false`, a change to the list on a running VM takes effect after the VM reboots.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. On the **Configuration** tab, scroll down to the **Disks** section.
1. The following actions are available in the disk list:
   - **Add**: Attach a new disk or image to the VM.
   - **Eject**: Detach the device from the VM (the image or disk stays in the project, and you can attach it again to this or another VM).
   - **Delete**: Delete the image or disk resource itself from the cluster (after deletion, you can't reuse it).
   - Change the disk size, with the pencil icon next to the current size.
   - Change the boot order, by changing the position of the disk in the list.

{{% /tab %}}

{{< /tabs >}}

#### Attaching through VirtualMachineBlockDeviceAttachment

The [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) resource attaches and detaches a block device on a VM without touching its specification. It suits automation and the cases where the user doesn't have the rights to edit the machine.

The device is attached when the resource moves to the `Attached` phase. The other phases are described in the [`.status.phase`](cr.html#virtualmachineblockdeviceattachment-v1alpha2-status-phase) field, and the [`.status.conditions`](cr.html#virtualmachineblockdeviceattachment-v1alpha2-status-conditions) block shows the reason for a delay.

{{< tabs name="bd-vmbda" >}}

{{% tab name="Using the CLI" %}}

Create a resource that attaches the empty `blank-disk` disk to the `linux-vm` virtual machine:

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineBlockDeviceAttachment
metadata:
  name: attach-blank-disk
spec:
  blockDeviceRef:
    kind: VirtualDisk
    name: blank-disk
  virtualMachineName: linux-vm
EOF
```

Check the state of your resource:

```bash
d8 k get vmbda attach-blank-disk
```

Example output:

```console {.nowrap-default}
NAME                PHASE      VIRTUALMACHINE   AGE
attach-blank-disk   Attached   linux-vm         3m7s
```

Connect to the virtual machine and make sure the disk is attached:

```bash
d8 v ssh cloud@linux-vm --command "lsblk"
```

Example output:

```console {.nowrap-default}
NAME    MAJ:MIN RM  SIZE RO TYPE MOUNTPOINTS
sda       8:0    0   10G  0 disk <--- statically attached linux-vm-root disk
|-sda1    8:1    0  9.9G  0 part /
|-sda14   8:14   0    4M  0 part
`-sda15   8:15   0  106M  0 part /boot/efi
sdb       8:16   0    1M  0 disk <--- cloudinit
sdc       8:32   0 95.9M  0 disk <--- dynamically attached blank-disk disk
```

To detach the disk from the virtual machine, delete the resource you created earlier:

```bash
d8 k delete vmbda attach-blank-disk
```

Images are attached the same way, only the `kind` field takes the [VirtualImage](cr.html#virtualimage) or [ClusterVirtualImage](cr.html#clustervirtualimage) value.

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineBlockDeviceAttachment
metadata:
  name: attach-ubuntu-iso
spec:
  blockDeviceRef:
    kind: VirtualImage # or ClusterVirtualImage
    name: ubuntu-iso
  virtualMachineName: linux-vm
EOF
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. On the **Configuration** tab, scroll down to the **Disks** section.
1. The following actions are available in the disk list:
   - **Add**: Attach a new disk or image to the VM; to attach the device as an additional one (through [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment), without rebooting the VM), select the **Additional** checkbox in the **Disks / Images** window.
   - **Eject**: Detach the device from the VM (the image or disk stays in the project, and you can attach it again to this or another VM).
   - **Delete**: Delete the image or disk resource itself from the cluster (after deletion, you can't reuse it).
   - Change the disk size, with the pencil icon next to the current size.

{{% /tab %}}

{{< /tabs >}}

#### Disk naming in the guest OS

Disk names in the guest system aren't stable, so relying on them in configuration is risky.

{{< alert level="warning">}}
Block device names (`/dev/sda`, `/dev/sdb`, `/dev/sdc`, and so on) are assigned by the Linux kernel in the order the devices are discovered at boot. This order can change between reboots, so device names can change even when the SCSI addresses stay the same.

If you use `/dev/sdX` in configuration files (for example, `/etc/fstab`) or in scripts, after a VM reboot you can mount the wrong disk or end up with a malfunctioning system.
{{< /alert >}}

**Example:**

After the first VM boot:

```console {.nowrap-default}
$ lsscsi
[0:0:0:1]  disk    QEMU     QEMU HARDDISK   /dev/sda
[0:0:0:2]  disk    QEMU     QEMU HARDDISK   /dev/sdb
```

After a VM reboot:

```console {.nowrap-default}
$ lsscsi
[0:0:0:1]  disk    QEMU     QEMU HARDDISK   /dev/sdb
[0:0:0:2]  disk    QEMU     QEMU HARDDISK   /dev/sda
```

The SCSI addresses (`0:0:0:1`, `0:0:0:2`) stay the same, but the device names (`/dev/sda`, `/dev/sdb`) swap places.

Use stable identifiers instead of `/dev/sdX`:

- `/dev/disk/by-uuid/`: By partition UUID (preferable for `/etc/fstab`).
- `/dev/disk/by-path/`: By the SCSI connection path.
- `/dev/disk/by-id/`: By the SCSI device ID.

In configuration files and scripts, use partition UUIDs or symbolic links from `/dev/disk/by-*` instead of `/dev/sdX` names.

#### Network interface naming in the guest OS

In systems without predictable network interface naming, network interface names (`eth0`, `eth1`, `eth2`, and so on) are assigned by the Linux kernel in the order the devices are discovered at boot. When you add new network interfaces or change the order of networks in [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks), the interface order can change, and IP addresses can end up assigned to the wrong interfaces.

Using `ethX` in configuration files (for example, `/etc/network/interfaces`, `netplan`, `systemd-networkd`) or in scripts when adding new interfaces or changing the order of networks can lead to network failures or a connection to the wrong network.

Modern distributions with systemd (Ubuntu 16.04+, Debian 9+, CentOS 7+, RHEL 7+) use predictable interface names by default (`enpXsY`, `ensX`, `enoX`), which are based on the physical characteristics of the device (PCI coordinates) and stay stable between reboots and when new interfaces are added.

But even with predictable names, bind the network configuration to the MAC addresses of the interfaces, especially if the order of networks in [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) changes or new interfaces are added.

An example for systems without predictable naming:

Initially, the VM has two interfaces:

```console {.nowrap-default}
$ ip link show
1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536
2: eth0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500
3: eth1: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500
```

After adding a new interface at the beginning of the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) list and rebooting the VM:

```console {.nowrap-default}
$ ip link show
1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536
2: eth0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500  # New interface
3: eth1: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500  # Former eth0
4: eth2: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500  # Former eth1
```

The MAC addresses stay the same, but the interface names (`eth0`, `eth1`) shift, which can lead to IP addresses being assigned to the wrong interfaces.

Use stable identifiers instead of `ethX`:

- `enpXsY`: Predictable names based on the physical location (systemd networkd naming scheme, enabled by default in modern systems).
- Binding by MAC address: In the `netplan`, `systemd-networkd`, or `/etc/network/interfaces` configuration (preferable for guaranteed stability).

In configuration files and scripts, use stable interface names (`enpXsY`) or binding by MAC address instead of `ethX` names.

{{< alert level="info" >}}
The predictable interface order holds only in guest operating systems with systemd (for example, Ubuntu, Debian). In Alpine and other distributions without systemd, the order may differ.
{{< /alert >}}

To open a machine application to other machines or to users outside the cluster, configure a service or Ingress as described in [Accessing applications on a virtual machine](#accessing-applications-on-a-virtual-machine).

### Live VM migration

Live migration of virtual machines (VMs) is the process of moving a running VM from one physical node to another without shutting it down. This feature plays a key role in managing virtualized infrastructure, keeping applications running during maintenance, load balancing, or updates.

#### How live migration works

The live migration process consists of several stages:

1. A new VM is created on the target node in a paused state. Its configuration (CPU, disks, network) is copied from the source node.

1. All the RAM of the VM is copied to the target node over the network. This is called the initial transfer.

1. While the memory is being transferred, the VM keeps running on the source node and can modify some memory pages. Such pages are called dirty pages, and the hypervisor marks them.

1. After the initial transfer, only the modified pages are sent again. This process repeats in several cycles:

   - The higher the load on the VM, the more dirty pages appear, and the longer the migration takes.
   - With good network bandwidth, the amount of unsynchronized data gradually decreases.

1. When the number of dirty pages becomes minimal, the VM on the source node is paused (usually for 100 milliseconds):

   - The remaining memory changes are transferred to the target node.
   - The state of the CPU, devices, and open connections is synchronized.
   - The VM starts on the new node, and the original copy is deleted.

Until the VM switches to the new node (step 5), the VM on the source node keeps running as usual and serving users.

![Migration](./images/migration.png)

#### Requirements and limitations

A live migration doesn't always succeed. The following is what has to match on the source and target nodes.

**Disk availability.** All disks attached to the VM have to be available on the target node. With network storage such as NFS or Ceph, this requirement is met on its own, because the disks are visible from all cluster nodes. Local storage needs to be able to create a new local volume on the target node, and if such storage exists only on the source node, the migration doesn't run.

**Attaching and detaching disks.** While a migration is preparing the target node, disks can be neither attached to the machine with a [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) resource nor detached by deleting one. An attachment stays in the `Pending` phase with the `BlockedByMigration` reason in the `Attached` condition, and a deleted one stays in the `Terminating` phase, until the migration completes. While the migration is still queued and the target node isn't being prepared yet, for example when it waits for the project quota to free up, attaching and detaching work as usual. The reverse is also true, a migration waits for an attach or detach request that has already been sent, and all that time the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource stays in the `Pending` phase with the `WaitingForBlockDeviceAttachment` reason. If the request doesn't complete within 5 minutes, the operation fails. The count resets when the disk is provisioned in the storage and when it starts attaching on the node. While the disk is being provisioned, the operation waits for it without this limit (15 minutes at most). If the disk can't be attached on the node where the VM runs, the `Completed` condition of the operation reports it. To let the operation continue, free resources on the node or detach the disk by deleting its [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) resource. If the operation is already in the `Failed` phase, start it again.

**Snapshots.** A migration waits for a snapshot of the VM or of its disk that was started before the migration, because moving the VM to another node during a snapshot would fail the snapshot. All that time the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource stays in the `Pending` phase with the `WaitingForSnapshot` reason, and the message of the `Completed` condition names the snapshot. The wait ends when the snapshot completes or fails and the VM file system is unfrozen, and lasts no longer than about 23 minutes even if the snapshot hangs. The migration doesn't wait for a snapshot taken after it was started, and such a snapshot fails if the migration starts before the snapshot completes. Migrations started for node drain and moves of the VM to another cluster wait the same way.

**Network bandwidth.** The slower the network, the more memory synchronization iterations the migration goes through and the longer the VM downtime at the final stage, and in the worst case the migration doesn't fit into the timeout. The [migration policy](#configuring-the-migration-policy) controls how the migration runs, and the [AutoConverge](#migrations-with-insufficient-network-bandwidth) mechanism helps with a slow network.

**Kernel versions.** All cluster nodes have to run the same Linux kernel version. Differences in versions lead to incompatible interfaces, system calls, and resource handling, which breaks the migration.

**CPU compatibility.** The CPU type in the virtual machine class sets the CPU requirements. The `Host` type allows migration only between nodes with similar CPUs, so it works neither between Intel and AMD nor between different CPU generations with different instruction sets. The `HostPassthrough` type requires exactly the same CPU on the target node as on the source one. To let a machine migrate between nodes with different CPUs, set the `Discovery`, `Model`, or `Features` type in the class.

**Duration.** A migration has a completion timeout of 800 seconds per gibibyte of VM memory, plus 800 seconds per gibibyte of disk when the disks move along with it. For example, a machine with 4 GiB of memory and a 20 GiB disk gets `800 × (4 + 20) = 19200` seconds, or about 5.3 hours. A migration that doesn't fit into this time is considered failed and is canceled, which happens with a slow network or a high load on the VM.

#### Checking whether a VM is ready for migration

The `type: Migratable` condition in the VM status shows whether the VM can be moved by live migration. It takes into account both the VM itself (disks, passed-through devices, CPU type) and the state of the cluster (whether there's a node to move it to). The `True` value answers the question of whether the move is possible, not whether the VM will move at this very moment, so look at the reason along with the value.

The overall picture for all VMs:

```bash
d8 k get vm -o wide
```

The value in the `MIGRATABLE` column shows the result, and the condition describes the reason:

```bash
d8 k get vm <VM_NAME> -o json | jq '.status.conditions[] | select(.type=="Migratable")'
```

The most common reasons:

| Reason | What it means | What to do |
| --- | --- | --- |
| `VirtualMachineMigratable` | The VM can be moved by live migration | — |
| `VirtualMachineNoMigrationTarget` | The VM is capable of migrating, but no other cluster node can host it | Check the `spec.nodeSelector`, `spec.affinity`, and `spec.tolerations` of the VM and the same parameters of its [VirtualMachineClass](cr.html#virtualmachineclass) |
| `VirtualMachineWaitingForMigrationTarget` | The VM is capable of migrating and suitable nodes exist in the cluster, but none of them can accept it right now, because the nodes are unschedulable, not ready, or don't run virtualization | If maintenance is in progress, migration becomes possible as soon as such a node returns. In other cases, check why the nodes are unschedulable and whether virtualization runs on them |
| `VirtualMachineDisksNotMigratable` | The VM disks are in storage available from only one node | Move the disks to storage with the `ReadWriteMany` access mode |
| `VirtualMachineHostDevicesNotMigratable` | The VM has a device attached that can't be moved to another node | Detach the device and restart the VM |
| `VirtualMachineNonMigratable` | The VM can't be moved by live migration, and the reason is in the `message` field of the condition. | Read the `message` of the condition. If it's about the CPU, use the `Discovery`, `Model`, or `Features` types in the VM class |
| `VirtualMachineDisksShouldBeMigrating` | The VM can be moved, and its local disks are moved along with it | — |

Moving disks along with a VM is available in commercial DP editions, so the `VirtualMachineDisksShouldBeMigrating` reason appears only there. In DP Open, a VM with disks in storage available from one node gets the `VirtualMachineDisksNotMigratable` reason.

#### Specifics of the Migratable condition

A few specifics of the condition that matter when planning maintenance and reading the status:

- The `Migratable` condition describes not only the VM but the cluster itself. If you remove the required label from the only suitable node without changing the VM parameters, the condition still becomes `False`. When a suitable node appears, the condition returns to `True`.

- When a node is made unschedulable, the VM stays capable of migrating. Cordoning, rebooting, and node maintenance happen on their own, so the condition stays `True` and only the reason changes to `VirtualMachineWaitingForMigrationTarget`. Otherwise, planned maintenance of a neighboring node would turn a CPU or memory change into a VM restart. In DP Open, such changes require a reboot in any case.

- The `True` value means that the VM is capable of migrating, not that it's ready to migrate right now. Before a migration, look at the reason. The `VirtualMachineMigratable` reason means there's a node to migrate to, and `VirtualMachineWaitingForMigrationTarget` means there's no suitable node at this moment. The `d8_virtualization_virtualmachine_migratable` metric carries the same answer in the `reason` label, so a dashboard that filters VMs only by value counts waiting VMs together with those ready to migrate.

- A migration started with the `VirtualMachineWaitingForMigrationTarget` reason doesn't wait for a node indefinitely. If the target pod can't be scheduled within five minutes, the operation fails, and the `Completed` condition of the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource gets the `TargetUnschedulable` reason. If maintenance drags on, restart the migration.

- A stopped VM has no such condition, because the capability to migrate is computed only for a running VM. During the downtime, the disks could have moved to different storage and a device could have been detached.

- In DP Open, placement changes are taken into account after the VM restarts. While the VM runs, it uses the parameters it was started with, and the condition describes exactly those. New `nodeSelector`, `affinity`, or VM class values get into the calculation only after a restart. In commercial DP editions, such changes apply without a restart and get into the condition calculation right away.

- Local disks don't prevent migration, but a node is still needed. In commercial DP editions, a VM with local disks moves along with them, so the condition stays `True` with the `VirtualMachineDisksShouldBeMigrating` reason. But if no cluster node matches its placement rules, the condition is `False`, because there's nowhere to move the disks along with the VM.

#### Starting a live migration

A migration is started by the `Migrate` operation of the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource, which you create manually or with a `d8` command. You can interrupt the migration while it's in the `Pending` or `InProgress` phase by deleting that resource.

{{< alert level="info" >}}
Targeted migration to a specific node is available in commercial Deckhouse Platform editions.
{{< /alert >}}

{{< alert level="warning" >}}
To keep the virtual machine schedulable, the node selector must not conflict with other placement rules, such as the virtual machine affinity, node selectors, and the node selector rules of the virtual machine class.
{{< /alert >}}

{{< tabs name="vm-live-migrate" >}}

{{% tab name="Using the CLI" %}}

Before starting the migration, check the current status of the virtual machine:

```bash
d8 k get vm
```

Example output:

```console {.nowrap-default}
NAME       PHASE     UPTIME   NODE           IPADDRESS     AGE
linux-vm   Running   79m      virtlab-pt-1   10.66.10.14   79m
```

At this moment it runs on the `virtlab-pt-1` node.

To migrate a virtual machine from one node to another, taking its placement requirements into account, use the following command:

```bash
d8 v migrate -n <NAMESPACE> <VM_NAME> [--force] [--target-node-name string]
```

Running this command creates a VirtualMachineOperations resource.

The `--force` flag activates the [AutoConverge](#migrations-with-insufficient-network-bandwidth) mechanism when migrating a virtual machine. This mechanism automatically reduces the load on the virtual machine CPU (throttles it) if the migration has to be sped up to complete successfully, even when the VM memory transfer is too slow. Use this flag if a standard migration can't complete because of high VM activity.

To place the virtual machine on a specific target node, specify the name of that node in the `--target-node-name` option. For example, if the virtual machine has to be placed on the `production-1` node:

```bash
d8 v migrate -n project-1 linux-vm --target-node-name production-1
```

Under the hood, a virtual machine operation is created with the specific node selector `kubernetes.io/hostname: production-1`, where `production-1` is the node name.

You can also start a migration by manually creating a [VirtualMachineOperation](cr.html#virtualmachineoperation) (`vmop`) resource of the `Migrate` type:

```bash
d8 k create -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineOperation
metadata:
  generateName: migrate-linux-vm-
  namespace: project-1
spec:
  # Virtual machine name.
  virtualMachineName: linux-vm
  # Operation for migration.
  type: Migrate
  # Defines the virtual machine migration operation.
  migrate:
    nodeSelector:
      # You can also set any suitable node selector.
      kubernetes.io/hostname: production-1
  # Allow CPU throttling by the AutoConverge mechanism to guarantee that the migration completes.
  force: true
EOF
```

If you don't need to specify target node parameters, you can omit the `migrate` field or evict the virtual machine to another suitable node using the `d8 v evict` command or by creating a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource of the `Evict` type.

To track the virtual machine migration right after the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource is created, run the following command:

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

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the virtual machine you need from the list and click the ellipsis button.
1. In the menu that opens, select **Migrate**.
1. In the **Virtual machine migration** window that opens, select the mode:
   - **Migrate to an arbitrary node**: The scheduler picks the target node.
   - **Migrate to a selected node**: You pick the node manually in the **Nodes available for migration** field (the list contains only nodes that match the placement parameters of the VM and its class).
1. Enable additional options if required:
   - **Migrate disks**: Move the disks along with the VM (used when changing storage).
   - **Force (throttle guest CPU)**: Apply AutoConverge so that the migration completes even when network bandwidth is insufficient.
1. The window shows the current migration policy of the VM, for example "VM migration policy: PreferSafe".
1. Click **Migrate** or cancel the operation with **Cancel**.

{{% /tab %}}

{{< /tabs >}}

#### Configuring the migration policy

The migration policy determines when to use the AutoConverge mechanism (CPU throttling) to guarantee that a migration completes.

The AutoConverge mechanism helps a migration complete even with low network bandwidth, which makes a successful operation highly likely. However, it throttles the virtual machine CPU, which can affect the performance of applications running on the virtual machine.

The AutoConverge mechanism works in two stages:

1. **Throttling the virtual machine CPU**

   The hypervisor gradually lowers the CPU frequency of the source virtual machine. This reduces the rate at which new dirty pages appear. The higher the load on the virtual machine, the stronger the throttling.

1. **Automatic migration completion**

   As soon as the data transfer rate exceeds the memory change rate, the final synchronization starts and the virtual machine switches to the new node.

To configure the migration policy, use the [`.spec.liveMigrationPolicy` parameter](cr.html#virtualmachine-v1alpha2-spec-livemigrationpolicy) in the virtual machine configuration. Allowed values:

- `AlwaysSafe`: The migration always runs without CPU throttling (AutoConverge isn't used). Suitable when maximum virtual machine performance matters, but it requires high network bandwidth.
- `PreferSafe` (used as the default policy): The migration runs without CPU throttling (AutoConverge isn't used). However, you can start a migration with CPU throttling using a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource with the `type=Migrate` and `force=true` parameters.
- `AlwaysForced`: The migration always uses AutoConverge, that is, the CPU is throttled when required. This guarantees that the migration completes even on a poor network, but it can reduce virtual machine performance.
- `PreferForced`: The migration uses AutoConverge, that is, the CPU is throttled when required. However, you can start a migration without CPU throttling using a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource with the `type=Migrate` and `force=false` parameters.

#### Migrations with insufficient network bandwidth

During a live migration of a virtual machine, the network bandwidth may not be enough to transfer data faster than it changes in the virtual machine memory. In that case, the number of dirty pages keeps growing and the migration may not complete within the timeout.

The AutoConverge mechanism, configured through the [migration policy](#configuring-the-migration-policy), solves this problem.

To tell that the network bandwidth isn't enough for a live migration of a virtual machine, check the charts in **Namespace / Virtual Machine** → **VM Status details** → **Live migration memory metrics**:

- **Processed memory rate** is lower than **Dirty memory rate**;
- **Remaining memory rate** doesn't decrease for a long time.

This means the network has become the bottleneck for the migration.

Here is an example of a situation where the migration can't complete because of insufficient network bandwidth. Inside the virtual machine, memory changes continuously with stress-ng.

![Memory metrics chart of a migration that cannot complete](./images/livemigration-example.png)

Here is an example of migrating the same virtual machine with the `--force` flag of the `d8 v migrate` command (which enables the AutoConverge mechanism). You can clearly see that the CPU frequency is lowered in stages to reduce the rate of memory content changes.

![Memory metrics chart of a migration with the AutoConverge mechanism](./images/livemigration-example-autoconverge.png)

If the network limits the migration speed, you can do the following:

1. Wait until the operation fails because of a timeout.

1. Cancel the current migration operation by deleting the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource, where `<VMOP_NAME>` is the name of that resource:

   ```bash
   d8 k delete vmop <VMOP_NAME>
   ```

1. Restart the migration with the `--force` flag to enable the AutoConverge mechanism. Using the `--force` flag has to match the current [virtual machine migration policy](#configuring-the-migration-policy).

#### Migrations started by the system

DP starts some migrations itself, by creating a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource of the `Evict` type. The prefix of the resource name shows what caused such a migration:

| What caused the migration                                        | Resource name prefix    |
|------------------------------------------------------------------|-------------------------|
| A virtual machine firmware update                                | `firmware-update-`      |
| Load redistribution in the cluster                               | `evacuation-`           |
| Putting a node into maintenance mode (node drain)                | `evacuation-`           |
| A change in the [VM placement parameters](#placing-vms-on-nodes) | `nodeplacement-update-` |
| A change of the core count or memory size without a restart      | `hotplug-resources-`    |
| Moving disks to another storage                                  | `volume-migration-`     |

The migration has completed successfully when the resource moves to the `Completed` phase. The other phases are described in the [`.status.phase`](cr.html#virtualmachineoperation-v1alpha2-status-phase) field, and to cancel a migration you delete the resource.

The following example shows how to view the list of such operations:

{{< tabs name="vmop-list" >}}

{{% tab name="Using the CLI" %}}

To view the active operations, run the following command:

```bash
d8 k get vmop
```

Example output:

```console {.nowrap-default}
NAME                    PHASE       PROGRESS   TYPE    VIRTUALMACHINE   AGE
firmware-update-fnbk2   Completed   100%       Evict   linux-vm         1m
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. Go to the **Operations** tab.

{{% /tab %}}

{{< /tabs >}}

#### Live VM migration on a placement parameter change

When the placement rules of a running machine change, DP moves it to a suitable node with a live migration.

{{< alert level="info" >}}
The feature is available in commercial DP editions.
{{< /alert >}}

The following example shows the migration mechanism in a cluster with two node groups, `green` and `blue`. Suppose a virtual machine initially runs on a node of the `green` group, and its configuration has no placement restrictions.

First, add a requirement to be placed in the `green` group to the VM specification:

```yaml
spec:
  nodeSelector:
    node.deckhouse.io/group: green
```

After you save the changes, the VM keeps running on the current node, because the `nodeSelector` condition is already met.

Now change the requirement to the `blue` group:

```yaml
spec:
  nodeSelector:
    node.deckhouse.io/group: blue
```

The current node from the `green` group no longer meets the new conditions. DP creates a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource of the `Evict` type and starts a live migration of the VM to an available node of the `blue` group.

Example output:

```console {.nowrap-default}
NAME                         PHASE       PROGRESS   TYPE    VIRTUALMACHINE   AGE
nodeplacement-update-dabk4   Completed   100%       Evict   linux-vm         1m
```

### Moving a VM to another site

Deckhouse Platform moves a running virtual machine (VM) to another site with live migration. A site is a Deckhouse Platform cluster that the current cluster is connected to with a peering. The VM moves to the project with the same name together with its disks and keeps its IP address, and the guest OS continues to run without a reboot. When the destination site confirms that the VM runs there, the platform deletes the VM and its disks on the source site.

{{< alert level="info" >}}
Moving VMs to another site is available in commercial Deckhouse Platform editions. In Deckhouse Platform Open, a VirtualMachineOperation resource with the `projectPeerName` field is rejected at creation. The move works if the administrator prepared both sites and gave you the name of the destination site.
{{< /alert >}}

#### Move requirements

You can move a VM if it meets the following conditions:

- The VM is in the `Running` phase.
- All block devices of the VM are [VirtualDisk](cr.html#virtualdisk) disks. The VM has no images.
- The VM has its disks in the [`.spec.blockDeviceRefs`](cr.html#virtualmachine-v1alpha2-spec-blockdevicerefs) block, not in a [VirtualMachineBlockDeviceAttachment](cr.html#virtualmachineblockdeviceattachment) resource.
- The VM has no USB and PCI devices.
- The VM is not a part of a [VirtualMachinePool](cr.html#virtualmachinepool) pool.
- No other operation is in progress for the VM, including a move from another site.

The platform creates only the VM, its disks, and its IP address on the destination site. Thus, prepare the project on the destination site before the move:

- Make sure that the project has no VMs and disks with the same names.
- Create the objects that the VM specification refers to, with the same names. For example, create the secret with the initialization script and the additional networks.
- Make sure that the project quotas have enough space for the VM and its disks.

The VM moves with the configuration that it runs with now. Changes to the specification that wait for a VM restart do not go to the destination site, so restart the VM before the move. The labels and annotations of the VM and its disks move with them, except the system ones with `deckhouse.io/` in the key, which the destination site sets anew. The disks keep the serial numbers of their devices, so the guest OS sees the same links in `/dev/disk/by-id`.

#### Starting a move

Below is how to move a VM to another site.

{{< tabs name="vm-move-site" >}}

{{% tab name="Using the CLI" %}}

1. Move the VM:

   ```bash
   d8 v migrate -n <NAMESPACE> <VM_NAME> --project-peer <SITE_NAME>
   ```

   Here, `<NAMESPACE>` is the project namespace, `<VM_NAME>` is the VM name, and `<SITE_NAME>` is the name of the destination site that the administrator gave you. The scheduler of the destination site selects the node for the VM, so you cannot use the `--target-node-name` flag together with `--project-peer`.

   The command creates a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource of the `Migrate` type. You can also create this resource manually and specify the name of the destination site in the [`.spec.migrate.projectPeerName`](cr.html#virtualmachineoperation-v1alpha2-spec-migrate-projectpeername) field:

   ```bash
   d8 k create -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualMachineOperation
   metadata:
     generateName: move-linux-vm-
     namespace: project-1
   spec:
     # Name of the virtual machine.
     virtualMachineName: linux-vm
     type: Migrate
     migrate:
       # Name of the destination site.
       projectPeerName: site-b
   EOF
   ```

   The `projectPeerName` field is valid only for `Migrate` operations, and the API rejects it for other operation types. The value is the name of the ProjectPeer resource of the project and of the ClusterPeer resource of the site.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the virtual machine from the list and click the ellipsis button.
1. In the menu that opens, select **Migrate**.
1. In the **Migrate virtual machine** window, select **Move to another site**.
1. In the **Destination site** field, select the site. The list shows the sites paired with the project.
1. Click **Migrate**, or cancel the operation with **Cancel**.

{{% /tab %}}

{{< /tabs >}}

#### Move progress

To monitor the move, run the following command:

```bash
d8 k get vmop -n <NAMESPACE> -w
```

Here, `<NAMESPACE>` is the project namespace. While the move is in progress, the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource is in the `InProgress` phase. The `Completed` condition in its [`.status.conditions`](cr.html#virtualmachineoperation-v1alpha2-status-conditions) block shows the current stage. The stages are the preparation of the VM on the destination site, the wait for the connection between the sites, the data transfer, and the wait for the confirmation. The platform gives 5 minutes to the preparation, 5 minutes to the start of the transfer, and 10 minutes to the confirmation.

At this time, the VM on the source site gets the `MovedToPeer` [condition](cr.html#virtualmachine-v1alpha2-status-conditions), and the name of the destination site appears in its `.status.migrationState.target.projectPeerName` field. Until the move ends, the platform does not start or restart this VM. It also rejects new operations on the VM, changes to its specification, resizing of its disks, and snapshots of the VM and its disks. On the destination site, the VM appears in the `Migrating` phase with the `ReceivingFromPeer` condition, and the name of the source site is in its `.status.migrationState.source.projectPeerName` field. This VM cannot be changed either. If you delete the VM that is being received on the destination site, the move fails, and the VM continues to run on the source site.

When the data transfer ends, the VM switches over to the destination site. After the switchover, the guest OS runs on the destination site, and the VM on the source site stays stopped until the destination site confirms the move.

After the switchover, the guest may keep the network settings it received by DHCP on the source site, such as the default gateway, DNS server, search domain, and MTU. The guest switches to the settings of the destination site after a reboot or an explicit DHCP renewal. Until then, do not use ping to the default gateway as a health check, and check an external address or a service on the destination site instead.

When the destination site confirms the move, the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource goes to the `Completed` phase, and the platform deletes the VM and its disks on the source site. The platform also deletes the IP address that the VM got automatically. A [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource that you created and the disk snapshots stay on the source site, and the platform writes the names of the kept snapshots to an event of the VirtualMachineOperation resource. On the destination site, the VM runs as a usual VM of the project.

#### Canceling a move

To cancel a move, delete the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource before the VM switches over to the destination site. The platform stops the migration and deletes all that the destination site created for the VM, and the VM continues to run on the source site. The cancel ends when the destination site has deleted what it created for the VM, and the VM stays locked until then. If the destination site is unreachable, the platform releases the VM itself after 10 minutes, and the destination site deletes what is left there later. After the switchover, you cannot cancel the move. While the move is in progress, you cannot delete the VM on the source site, so cancel the move first.

#### Returning a VM to the source site

To return a VM, wait until the original move reaches the `Completed` phase. Then start a move in the opposite direction from the destination site. At this time, the source site must not have VMs and disks with the same names, and the IP address of the VM must be free there.

After the move, the source site releases the IP address that the VM got automatically, and another VM can get this address. To keep the address for the VM, set it in advance with a [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource. This resource stays on the source site after the move and keeps the address, and the platform uses it again when the VM returns.

#### Move errors

A wrong site name, a project without a pair on that site, or a site without the `virtualization` capability prevents the creation of the VirtualMachineOperation resource. The platform rejects it at once with the message `the cluster "<name>" is not paired with this project or does not support virtual machine migration`. Check the name of the destination site. If the name is correct, contact the administrator.

If the move fails before the switchover, the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource goes to the `Failed` phase, and the platform deletes what it created on the destination site. The `Completed` condition contains the error reason, and its `message` field contains the details, including the cause that the destination site reported. The table below shows the typical reasons.

| Reason                        | Meaning                                                                                                                                                                                            | Action                                                                                                                        |
| ----------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `PeerNotSupported`            | The destination site stopped being available for the move after the start because its ClusterPeer resource is deleted, left the `Active` phase, or no longer gives the `virtualization` capability | Contact the administrator                                                                                                     |
| `PeerRejected`                | The destination site refused to receive the VM or stopped receiving it. The `message` field contains the cause                                                                                     | Make the necessary changes on the destination site and start the move again                                                   |
| `MigrationNetworkUnreachable` | The data transfer did not start in 5 minutes. The nodes of the sites probably cannot reach each other                                                                                              | Contact the administrator to check the network connectivity between the sites                                                 |
| `OperationFailed`             | The migration failed                                                                                                                                                                               | Read the `message` field and start the move again                                                                             |
| `PeerNotConfirmed`            | After the switchover, the destination site did not confirm in 10 minutes that the VM runs there                                                                                                    | Check the VM on the destination site. If it runs there, delete the VM on the source site. If not, start it on the source site |

After a failure, the VM usually continues to run on the source site, and the `message` field says so. Sometimes the guest OS on the source site is not running at the time of the failure, and the outcome of the move is unknown. Then the platform leaves the VM stopped with the `Manual` run policy. This way, the VM does not run on two sites at the same time. The `message` field then asks to check the VM on the destination site before starting it. The platform does the same for the `PeerNotConfirmed` reason.

### Collecting debug information

If a machine doesn't behave as expected, collect its state and the state of the related resources into a single archive.

{{< alert level="info" >}}
The `collect-debug-info` command requires `d8` v0.27.0 or later.
{{< /alert >}}

The archive contains the following information:

- the virtual machine configuration;
- operations on the virtual machine;
- migration information;
- block devices;
- related PVCs and PVs;
- pods related to the VM, including their logs (the last 10000 lines);
- events for all related resources;
- the XML configuration of the VM domain.

The collected data is stored in the archive in YAML format (for resources) and in text files (for logs). You can send such an archive to technical support to analyze a problem.

The following example shows how to collect such an archive:

{{< tabs name="vm-debug" >}}

{{% tab name="Using the CLI" %}}

The `collect-debug-info` command collects diagnostic data about a virtual machine and all related resources into a compressed archive (tar.gz) that goes to stdout, so the output has to be redirected to a file.

Usage example:

```bash
# Collect debug information for the 'linux-vm' virtual machine
d8 v collect-debug-info linux-vm > debug-info.tar.gz

# Collect debug information for a VM with the namespace specified
d8 v collect-debug-info linux-vm -n mynamespace > debug-info.tar.gz

# Collect debug information for a VM with the full name specified (name.namespace)
d8 v collect-debug-info linux-vm.mynamespace > debug-info.tar.gz
```

Without the output redirected to a file, the command fails, and on success you get the `debug-info.tar.gz` archive.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. Go to the **Diagnostics** tab.
1. The **VM pods** block shows the pods of the virtual machine, their phase, and the node they're placed on.
1. In the **VM pod logs** block, you can view the pod logs, filter the lines with a regular expression, and set the number of last lines.
1. To download the archive with diagnostic data, click **Download diagnostic data**.

Current and completed operations on the VM are shown on the **Operations** tab: for each operation, the date, the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource name, the type (**Start**, **Stop**, and others), the status, the progress, and the message are shown; you can limit the list to the **Day**, **Week**, or **Month** period. Events are shown on the **Events** tab, and resource consumption charts on the **Monitoring** tab.

{{% /tab %}}

{{< /tabs >}}

## Virtual machine networking

Every virtual machine (VM) gets an address in the main cluster network and, if needed, connects to additional networks. This section describes how to manage the addresses of a machine, open access to its applications, and attach additional interfaces.

### IP addresses of VMs

Two resources describe the address of a machine in the main cluster network, the cluster-wide address lease and the address reserved for the project.

The [`.spec.settings.virtualMachineCIDRs`](admin_guide.html#network-settings) block in the module settings defines the subnets that machines get IP addresses from. All addresses of a subnet are available except the first and the last one.

If an address pool is configured for the main cluster network in the [`sdn`](/modules/sdn/) module, the address of a machine in that network is managed by that module, that is, by the same IPAddress resource as for additional networks. The address is requested automatically, and existing machines move over without changing their addresses and without a restart.

{{< alert level="warning" >}}
Where the `sdn` module serves the main network, the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) and [VirtualMachineIPAddressLease](cr.html#virtualmachineipaddresslease) resources, as well as the [`.spec.virtualMachineIPAddressName`](cr.html#virtualmachine-v1alpha2-spec-virtualmachineipaddressname) parameter, are deprecated. They keep working and are described in the sections below, but the main network address of new machines is managed by the `sdn` module, covered in [IPAM for the main network](#ipam-for-the-main-network).
{{< /alert >}}

The cluster-wide [VirtualMachineIPAddressLease](cr.html#virtualmachineipaddresslease) (`vmipl`) resource manages leases of IP addresses from the shared pool specified in `virtualMachineCIDRs`, while the project [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) (`vmip`) resource reserves leased addresses and binds them to machines. An address is assigned to a machine when the resource moves to the `Attached` phase. The other phases are described in the [`.status.phase`](cr.html#virtualmachineipaddress-v1alpha2-status-phase) field.

By default, DP assigns an address to the machine itself and keeps it assigned until the machine is deleted. This works as follows:

- You create a virtual machine named `<VM_NAME>`.
- DP creates a [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource named `<VM_NAME>-<HASH>` to request an IP address and bind it to the virtual machine.
- For this [VirtualMachineIPAddress](cr.html#virtualmachineipaddress), a [VirtualMachineIPAddressLease](cr.html#virtualmachineipaddresslease) lease resource is created, which picks a random IP address from the shared pool.
- As soon as the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource is created, the virtual machine gets the assigned IP address.

After the machine is deleted, the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource is deleted too, but the address itself stays assigned to the project for a while, and you can request it again.

{{< tabs name="vmip-list" >}}

{{% tab name="Using the CLI" %}}

To view the list of IP address leases (`vmipl`), run the following command:

```bash
d8 k get vmipl
```

Example output:

```console {.nowrap-default}
NAME             VIRTUALMACHINEIPADDRESS                             STATUS   AGE
ip-10-66-10-14   {"name":"linux-vm-7prpx","namespace":"default"}     Bound    12h
```

To view the address assigned to a machine, run the following command:

```bash
d8 k get vmip
```

Example output:

```console {.nowrap-default}
NAME             ADDRESS       STATUS     VM         AGE
linux-vm-7prpx   10.66.10.14   Attached   linux-vm   12h
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **IP addresses**.
1. The list shows the resource name, status, address, type (`Auto` or `Static`), the virtual machine that uses the address, and the resource age.

{{% /tab %}}

{{< /tabs >}}

#### Assigning a specific IP address

Instead of a random address from the pool, you can give a machine an address you choose in advance.

{{< tabs name="vmip-static" >}}

{{% tab name="Using the CLI" %}}

1. Create a [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualMachineIPAddress
   metadata:
     name: linux-vm-custom-ip
   spec:
     staticIP: 10.66.20.77
     type: Static
   EOF
   ```

1. Create a new virtual machine or modify an existing one, and specify the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource you need explicitly in the specification:

   ```yaml
   spec:
     virtualMachineIPAddressName: linux-vm-custom-ip
   ```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **IP addresses**.
1. Click **Create**.
1. In the **Create resource** window that opens, enter the resource name in the **Name** field.
1. On the **Configuration** tab, select `Static` in the **Type** field, and specify the address you need in the **Static IP address** field.
1. Click **Apply**.
1. Specify the name of the created resource in the [`.spec.virtualMachineIPAddressName`](cr.html#virtualmachine-v1alpha2-spec-virtualmachineipaddressname) parameter of the virtual machine.

{{% /tab %}}

{{< /tabs >}}

#### Keeping an IP address in the project

To keep the automatically allocated IP address of a virtual machine from being deleted along with the virtual machine itself, do the following.

Get the name of the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource for the given virtual machine:

```bash
d8 k get vm linux-vm -o jsonpath="{.status.virtualMachineIPAddressName}"
```

Example output:

```console
linux-vm-7prpx
```

Remove the `.metadata.ownerReferences` block from the resource you found:

```bash
d8 k patch vmip linux-vm-7prpx --type=merge --patch '{"metadata":{"ownerReferences":null}}'

# Or make the same changes by editing the resource.

d8 k edit vmip linux-vm-7prpx
```

After the virtual machine is deleted, the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource is preserved and you can reuse it in a newly created virtual machine:

```yaml
spec:
  virtualMachineIPAddressName: linux-vm-7prpx
```

Even if the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource is deleted, the IP address stays leased to the current project or namespace for another 10 minutes. So you can claim it again on request:

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineIPAddress
metadata:
  name: linux-vm-custom-ip
spec:
  staticIP: 10.66.20.77
  type: Static
EOF
```

### IPAM for the main network

{{< alert level="info" >}}
To use IPAM for the main network, the main network has to be served by the [`sdn`](/modules/sdn/) module. Otherwise, VM addresses are managed by the deprecated [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resources described above.
{{< /alert >}}

The address of a machine in the main network is held by the [IPAddress](/modules/sdn/cr.html#ipaddress) resource of the `sdn` module, the same one that addresses additional networks. There are two ways to get an address:

- **Automatic**: If the [`ipAddressName` field](cr.html#virtualmachine-v1alpha2-spec-networks-ipaddressname) isn't set for the `Main` network, the controller creates an IPAddress resource bound to the machine and waits for the address before starting it. A machine that failed to get an address stays in the `Pending` phase, and the reason is shown by the `VirtualMachineIPAddressReady` condition.

- **Static**: Create an IPAddress resource of the main network yourself and specify it in the [`.spec.networks[]`](cr.html#virtualmachine-v1alpha2-spec-networks) parameter. Such a resource belongs to you, so it isn't deleted along with the machine and can be reassigned to another one.

An example of a static IPAddress resource for the main network:

```bash
d8 k apply -f - <<EOF
apiVersion: network.deckhouse.io/v1alpha1
kind: IPAddress
metadata:
  name: linux-vm-main-ip
spec:
  networkRef:
    kind: ClusterNetwork
    name: main
  type: Static
  static:
    ip: 10.66.20.77
EOF
```

An example of a reference to this resource in the machine specification:

```yaml
spec:
  networks:
    - type: Main
      ipAddressName: linux-vm-main-ip
```

Changing the `ipAddressName` field of the main network changes the address of the primary interface, so it requires a restart of the machine.

The current address and the name of the IPAddress resource it is assigned to are shown in the machine status:

```bash
d8 k get vm linux-vm -o jsonpath='{.status.networks[?(@.type=="Main")]}'
```

Example output:

```console {.nowrap-default}
{"id":1,"ipAddress":"10.66.10.14","ipAddressName":"linux-vm-4bkqr","type":"Main"}
```

#### Switching a VM to the IPAddress resource

DP moves the VMs that are already running to the [IPAddress](/modules/sdn/cr.html#ipaddress) resource automatically. The address doesn't change, the VM isn't restarted, and the name of the new resource appears in its status.

A VM with the [`.spec.virtualMachineIPAddressName`](cr.html#virtualmachine-v1alpha2-spec-virtualmachineipaddressname) parameter set moves over too, but the source of its address stays the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource named in that parameter. For that resource, DP maintains an IPAddress resource with the same name and the same address.

To change the address source and keep the address itself, replace one parameter with the other:

```yaml
spec:
  # Remove the virtualMachineIPAddressName parameter.
  networks:
    - type: Main
      # An IPAddress resource with the same name and address.
      ipAddressName: linux-vm-custom-ip
```

Restart the machine to apply the change. The address stays the same, and the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource can be deleted after that.

If you remove the [`.spec.virtualMachineIPAddressName`](cr.html#virtualmachine-v1alpha2-spec-virtualmachineipaddressname) parameter without naming an IPAddress resource, the address stays the same too: the machine takes it from the IPAddress resource that DP maintains for the [VirtualMachineIPAddress](cr.html#virtualmachineipaddress) resource.

### Accessing applications on a virtual machine

You can reach a virtual machine (VM) directly by its IP address, but this approach has limitations. You have to know the address in advance, it can change when the machine is recreated, and you can't reach a group of machines at once. Kubernetes services solve all of these tasks.

A service gives a machine or a group of machines a permanent name that hides their addresses, and distributes requests evenly among them. The name is formed as `<SERVICE_NAME>.<NAMESPACE>.svc.<CLUSTER_NAME>`, and within the same namespace the short form `<SERVICE_NAME>` is enough.

Which service type to choose depends on the task:

- `Headless`: Direct access to specific machines inside the cluster without a single entry point.
- `ClusterIP`: A single internal address with balancing between machines.
- `NodePort`: External access through a port on the cluster nodes.
- `LoadBalancer`: External access through an external load balancer.

{{< alert level="info" >}}
If a connection to the VM from a cluster node doesn't go through, check the `NetworkPolicy` in the project. The policy may deny traffic to the machine.
{{< /alert >}}

A machine gets into a service by labels. Assign the machine the label that the service looks for:

{{< tabs name="vm-labels" >}}

{{% tab name="Using the CLI" %}}

Assign the label with the `d8 k label` command:

```bash
d8 k label vm linux-vm app=nginx
```

Example output:

```console
virtualmachine.virtualization.deckhouse.io/linux-vm labeled
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. Go to the **Meta** tab.
1. Click **Add** in the **Labels** or **Annotations** section.
1. In the window that opens, set the key and the value, then press **Enter**.
1. Click the **Save** button that appears.

{{% /tab %}}

{{< /tabs >}}

#### Headless service

A headless service doesn't allocate an IP address of its own, but returns the addresses of the machines themselves. This way you reach a specific machine by its DNS name without setting up a separate entry point for it. Even for a single machine, this is more convenient than a fixed address, because the name doesn't change when the machine is recreated.

{{< tabs name="svc-headless" >}}

{{% tab name="Using the CLI" %}}

Create a service with `clusterIP: None`:

```bash
d8 k apply -f - <<EOF
apiVersion: v1
kind: Service
metadata:
  name: http
  namespace: default
spec:
  clusterIP: None
  selector:
    # The label the service uses to select virtual machines.
    app: nginx
EOF
```

After creation, you can reach the machine by the `http.default.svc` name.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Network** → **Services**.
1. Click **Create**.
1. In the form that opens, enter the service name in the **Name** field.
1. In the **Type** field, select `Headless`.
1. In the **Workload selector** block, mark the virtual machines you need, and their labels go into the service selector.
1. In the **Ports** block, set the **Port** and **Target port** values.
1. Click **Create**.

{{% /tab %}}

{{< /tabs >}}

#### Service of the ClusterIP type

A service of this type gives the machine application a stable address inside the cluster.

`ClusterIP` is the standard service type that provides an internal IP address for accessing the service inside the cluster. This IP address is used to route traffic between different system components and lets virtual machines interact with each other through a predictable and stable address.

{{< tabs name="svc-clusterip" >}}

{{% tab name="Using the CLI" %}}

Here is an example of a `ClusterIP` configuration:

```bash
d8 k apply -f - <<EOF
apiVersion: v1
kind: Service
metadata:
  name: http
spec:
  selector:
    # The label the service uses to decide which virtual machine to route traffic to.
    app: nginx
EOF
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Network** → **Services**.
1. In the window that opens, configure the service.
1. Click **Create**.

{{% /tab %}}

{{< /tabs >}}

#### Service of the NodePort type

A service of this type opens the machine application on a port of every cluster node.

`NodePort` is an extension of the `ClusterIP` service that provides access to the service through a specified port on all cluster nodes. This makes the service reachable from outside the cluster through the combination of a node IP address and a port, and it suits the cases where an external load balancer isn't needed.

{{< tabs name="svc-nodeport" >}}

{{% tab name="Using the CLI" %}}

Create the following service:

```bash
d8 k apply -f - <<EOF
apiVersion: v1
kind: Service
metadata:
  name: linux-vm-nginx-nodeport
spec:
  type: NodePort
  selector:
    # The label the service uses to decide which virtual machine to route traffic to.
    app: nginx
  ports:
    - protocol: TCP
      port: 80
      targetPort: 80
      nodePort: 31880
EOF
```

![Diagram of accessing a machine application through a NodePort service](images/lb-nodeport.png)

In this example, a service of the `NodePort` type is created, which opens external port 31880 on all nodes of your cluster. This port routes incoming traffic to internal port 80 of the virtual machine where the Nginx application runs.

If you don't specify the `nodePort` value explicitly, an arbitrary port is assigned to the service, and you can see it in the service status right after creation.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Network** → **Services**.
1. Click **Create**.
1. In the form that opens, enter the service name in the **Name** field.
1. In the **Type** field, select `NodePort`.
1. In the **Workload selector** block, mark the virtual machines you need.
1. In the **Ports** block, set the **Port**, **Target port**, and, if required, **Node port** values.
1. Click **Create**.

{{% /tab %}}

{{< /tabs >}}

#### Service of the LoadBalancer type

A service of this type gives the application an external address through a load balancer.

`LoadBalancer` is a service type that automatically creates an external load balancer with a permanent IP address. This balancer distributes incoming traffic among virtual machines, making the service available from the internet.

{{< tabs name="svc-lb" >}}

{{% tab name="Using the CLI" %}}

```bash
d8 k apply -f - <<EOF
apiVersion: v1
kind: Service
metadata:
  name: linux-vm-nginx-lb
spec:
  type: LoadBalancer
  selector:
    # The label the service uses to decide which virtual machine to route traffic to
    app: nginx
  ports:
    - protocol: TCP
      port: 80
      targetPort: 80
EOF
```

![Diagram of accessing a machine application through a LoadBalancer service](images/lb-loadbalancer.png)

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Network** → **Services**.
1. Click **Create**.
1. In the form that opens, enter the service name in the **Name** field.
1. In the **Type** field, select `LoadBalancer`.
1. In the **Workload selector** block, mark the virtual machines you need.
1. In the **Ports** block, set the **Port** and **Target port** values.
1. Click **Create**.
1. The external address of the service is shown in the service list, in the **External IP** column.

{{% /tab %}}

{{< /tabs >}}

#### Publishing VM services with Ingress

Ingress opens the machine application by a domain name and handles TLS termination.

`Ingress` lets you manage incoming HTTP/HTTPS requests and route them to different servers within your cluster. This is the most suitable method if you want to use domain names and SSL termination to access your virtual machines.

{{< tabs name="svc-ingress" >}}

{{% tab name="Using the CLI" %}}

To publish a virtual machine service through `Ingress`, create the following resources:

An internal service to bind with `Ingress`. Example:

```bash
d8 k apply -f - <<EOF
apiVersion: v1
kind: Service
metadata:
  name: linux-vm-nginx
spec:
  selector:
    # the label the service uses to decide which virtual machine to route traffic to
    app: nginx
  ports:
    - protocol: TCP
      port: 80
      targetPort: 80
EOF
```

And an `Ingress` resource for publishing. Example:

```bash
d8 k apply -f - <<EOF
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: linux-vm
spec:
  rules:
    - host: linux-vm.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: linux-vm-nginx
                port:
                  number: 80
EOF
```

![Diagram of accessing a machine application through an Ingress](images/lb-ingress.png)

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Network** → **Ingresses**.
1. Click **Create**.
1. In the **Create Ingress** form that opens, enter the resource name in the **Name** field, and select the controller class (`spec.ingressClassName`) in the **Ingress Class** field.
1. In the **Rules** block, click **Add rule (host)** and describe the host and the routing paths to the service you need.
1. If HTTPS is required, click **Add certificate** in the **TLS certificates** block and specify the secret with the certificate; set the **Default backend** if required.
1. Click **Create**.

{{% /tab %}}

{{< /tabs >}}

### Additional network interfaces

Besides the main cluster network, a machine can connect to additional networks, both project ones (Network) and cluster ones (ClusterNetwork). You list the networks you need in the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) block, and if that block isn't set, the machine works only in the main cluster network.

{{< alert level="info" >}}
To work with additional networks, the `sdn` module has to be enabled.
{{< /alert >}}

{{< alert level="warning" >}}
You don't have to specify the main cluster network (`type: Main`), and a machine can work only in additional networks. But if the main network is specified, it has to be first in the list.
{{< /alert >}}

Specifics of additional network interfaces:

- the order of networks in [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) determines the order in which interfaces are attached inside the virtual machine;
- each network has an `id` that is passed to the guest as the ACPI index of the interface and defines its name in the guest OS (`eno1` for id 1, `eno2` for id 2, and so on). If `id` is omitted, the next free one is assigned in list order starting from 1; no `id` is reserved for the `Main` network, so a `Main` network that ends up with an id other than 1 is not `eno1` in the guest, and an id freed by removing a network goes to the next network added without one. The default network configuration of cloud images usually brings up DHCP on the first interface only, so a guest whose `Main` network is not `eno1` needs its network configured explicitly. The `id` can be changed only on a stopped VM;
- adding or removing an additional network (`Network` or `ClusterNetwork`) on a running VM applies without a reboot. The ACPI indexes of existing interfaces are preserved when adding or removing, so interface names in the guest OS stay stable;
- adding or removing the main network (`type: Main`) still requires a VM reboot, because it's bound to the main network interface of the pod and can't be changed on a running pod;
- to preserve the order of network interfaces inside the guest operating system, add new networks to the end of the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) list and don't change the order of existing ones;
- network security policies (NetworkPolicy) don't apply to additional network interfaces;
- the network parameters (IP addresses, gateways, DNS, and so on) for additional networks are configured manually from inside the guest OS (for example, with Cloud-Init), unless IPAM is configured for the network, as covered in [IPAM for additional network interfaces](#ipam-for-additional-network-interfaces).

For each additional network interface, a unique MAC address is created and reserved automatically, which prevents MAC address collisions. The [VirtualMachineMACAddress](cr.html#virtualmachinemacaddress) (`vmmac`) and [VirtualMachineMACAddressLease](cr.html#virtualmachinemacaddresslease) (`vmmacl`) resources are used for this.

A MAC address is generated at random from a pool of allowed ranges.

- Ranges: `x2-xx-xx-xx-xx-xx`, `x6-xx-xx-xx-xx-xx`, `xA-xx-xx-xx-xx-xx`, `xE-xx-xx-xx-xx-xx`.
- The first three octets (OUI) are formed from the cluster UUID, and the last three (NIC) are picked at random from 16 million possible combinations.

The cluster-wide [VirtualMachineMACAddressLease](cr.html#virtualmachinemacaddresslease) (`vmmacl`) resource manages leases of addresses from the shared pool, while the project [VirtualMachineMACAddress](cr.html#virtualmachinemacaddress) (`vmmac`) resource reserves leased addresses and binds them to machines. An address stays assigned to the machine until it's deleted.

When a network is removed from the VM configuration:

- The MAC address of the interface is released.
- The related [VirtualMachineMACAddress](cr.html#virtualmachinemacaddress) and [VirtualMachineMACAddressLease](cr.html#virtualmachinemacaddresslease) resources are deleted automatically.
- The allocated `IPAddress` resource is deleted automatically (if IPAM was used).

The following example shows how to connect a virtual machine to an additional network:

{{< tabs name="vm-networks" >}}

{{% tab name="Using the CLI" %}}

List the networks you need in the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) block of the machine specification.

Here is an example of connecting a VM to the main cluster network and the `user-net` project network:

```yaml
spec:
  networks:
    - type: Main # If specified, it has to be first
    - type: Network # Network type (Network \ ClusterNetwork)
      name: user-net # Network name
```

Here is an example of connecting to several networks, including the `corp-net` cluster network:

```yaml
spec:
  networks:
    - type: Main # If specified, it has to be first
    - type: Network
      name: user-net
    - type: ClusterNetwork
      name: corp-net # Network name
```

Here is an example of connecting a VM only to additional networks (without the main cluster network):

```yaml
spec:
  networks:
    - type: Network
      name: isolated-net
    - type: ClusterNetwork
      name: corp-net
```

You can see the information about the connected networks and their MAC addresses in the VM status:

```yaml
status:
  networks:
    - type: Main
    - type: Network
      name: user-net
      macAddress: aa:bb:cc:dd:ee:01
    - type: ClusterNetwork
      name: corp-net
      macAddress: aa:bb:cc:dd:ee:02
```

To view the list of MAC address leases (`vmmacl`), run the following command:

```bash
d8 k get vmmacl
```

Example output:

```console {.nowrap-default}
NAME                    VIRTUALMACHINEMACADDRESS                      STATUS   AGE
mac-5e-e6-19-22-0f-d8   {"name":"vm-01-fz9cr","namespace":"pr-sdn"}   Bound    45s
mac-5e-e6-19-29-89-cf   {"name":"vm-01-99qj6","namespace":"pr-sdn"}   Bound    45s
mac-5e-e6-19-54-f9-be   {"name":"vm-01-5jqxg","namespace":"pr-sdn"}   Bound    45s
```

To check the assigned MAC addresses, run the following command:

```bash
d8 k get vmmac
```

Example output:

```console {.nowrap-default}
NAME          ADDRESS             STATUS     VM      AGE
vm-01-5jqxg   5e:e6:19:54:f9:be   Attached   vm-01   5m42s
vm-01-99qj6   5e:e6:19:29:89:cf   Attached   vm-01   5m42s
vm-01-fz9cr   5e:e6:19:22:0f:d8   Attached   vm-01   5m42s
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. On the **Configuration** tab, scroll down to the **Networks** section and click **Add**.
1. In the **Add network** window that opens, specify the network you need in the **Select network** field.
1. Click **Add**, then click the **Save** button that appears.

To create a project network:

1. Go to the **Projects** tab and select the project you need.
1. Go to **Network** → **SDN** → **Networks**.
1. Click **Create**.
1. In the **Create resource** window that opens, enter the network name in the **Name** field.
1. On the **Configuration** tab, select the Network class in the **Network class** field, the network type in the **Type** field, and the VLAN ID in the **VLAN** field. Set **Mtu** and the parameters of the **IPAM** block if required.
1. Click **Apply**.
1. The created networks are shown in the list with the **Status**, **Type**, **VLAN**, and **Network class** columns.

{{% /tab %}}

{{< /tabs >}}

#### Interface naming and ARP flux in the guest OS

When configuring network interfaces in the guest OS, use stable identifiers (predictable `enpXsY` names or binding by MAC address) instead of `ethX` names, as described in [Network interface naming in the guest OS](#network-interface-naming-in-the-guest-os).

On a Linux guest system with several interfaces in the same subnet, the ARP flux problem can occur, where the kernel answers ARP requests through an arbitrary interface rather than the one the request arrived on, which leads to an unstable connection and packet loss because of an incorrect MAC address in the router caches.

To fix this, set the parameters that make the system answer requests strictly through the interface with the target IP and use the correct source address:

```bash
sysctl -w net.ipv4.conf.all.arp_ignore=1
sysctl -w net.ipv4.conf.all.arp_announce=2
```

Example for cloud-init:

```yaml
write_files:
- path: /etc/sysctl.d/90-arp-strict.conf
content: |
net.ipv4.conf.all.arp_ignore=1
net.ipv4.conf.all.arp_announce=2
```

The parameter values are described in the [IP sysctl documentation](https://docs.kernel.org/networking/ip-sysctl.html).

### IPAM for additional network interfaces

DP can hand out addresses in an additional network itself, if an administrator has configured an address pool for that network.

If IPAM is configured for an additional network [in the `sdn` module](/modules/sdn/) (an IP address pool bound to the network through [`spec.ipam.ipAddressPoolRef`](/modules/sdn/cr.html#clusternetwork-v1alpha1-spec-ipam-ipaddresspoolref)), the `virtualization` module can automatically allocate IP addresses for the additional VM interfaces and deliver them to the guest OS over DHCP.

Two modes are supported:

- **Automatic (DHCP)**: If the [`ipAddressName` field](cr.html#virtualmachine-v1alpha2-spec-networks-ipaddressname) isn't specified in [`.spec.networks[]`](cr.html#virtualmachine-v1alpha2-spec-networks), the controller automatically creates an IPAddress resource (of the `Auto` type) bound to the VM through `ownerReferences`, and passes it to the `sdn` module. The `sdn` module allocates an address from the pool and delivers it to the guest OS over DHCP. The address is preserved across VM reboots and migrations, because it's bound to the VM rather than to the pod. For this mode to work, the DHCP client has to be enabled on the corresponding interface in the guest OS.

- **Static**: If the [`ipAddressName` field](cr.html#virtualmachine-v1alpha2-spec-networks-ipaddressname) is specified in [`.spec.networks[]`](cr.html#virtualmachine-v1alpha2-spec-networks), the controller uses the IPAddress resource provided by the user (of the `Static` type, `network.deckhouse.io/v1alpha1`). The address is defined by the user and doesn't change automatically.

If an additional network has no IPAM pool configured, the IPAM feature isn't enabled. The interface works in L2-only mode, and IP addressing has to be configured manually in the guest OS.

{{< alert level="warning" >}}
If an IPAM pool is configured for an additional network, don't configure a static IP address on the additional interface in the guest OS manually (through Cloud-Init). Use the automatic (DHCP) or static (`ipAddressName`) mode to avoid address conflicts.
{{< /alert >}}

{{< alert level="info" >}}
If an additional network has an IPAM pool but the IPAddress resource isn't allocated yet or is in the `Pending` state (for example, because the address pool is exhausted), the interface is temporarily skipped. The VM starts without it, and the `NetworkReady` condition reports the error. Once an IP address becomes available, the interface is attached automatically.
{{< /alert >}}

{{< tabs name="net-ipam" >}}

{{% tab name="Using the CLI" %}}

Here is an example VM configuration with automatic IP address allocation for an additional network:

```yaml
spec:
  networks:
    - type: Main
    - type: ClusterNetwork
      name: corp-net
      # ipAddressName isn't specified → automatic mode (DHCP) is used
```

Here is an example VM configuration with a static IP address for an additional network:

```yaml
spec:
  networks:
    - type: Main
    - type: ClusterNetwork
      name: corp-net
      ipAddressName: my-static-ip # Name of the IPAddress resource (SDN)
```

Here is an example of a static IPAddress resource configuration:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: IPAddress
metadata:
  name: my-static-ip
  namespace: my-namespace
spec:
  networkRef:
    kind: ClusterNetwork
    name: corp-net
  type: Static
  static:
    ip: 192.168.200.42
```

The allocated IP address is shown in the VM status:

```yaml
status:
  ipAddress: 10.66.10.2                     # IP address of the main network.
  virtualMachineIPAddressName: vm-01-main-ip # IPAddress name of the main network.
  networks:
    - type: Main
    - type: ClusterNetwork
      name: corp-net
      macAddress: 32:a6:a1:0a:92:48
      virtualMachineMACAddressName: vm-01-rxzd6
      ipAddress: 192.168.200.4               # IP address of the additional network (from IPAM).
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Network** → **SDN** → **IP pools**.
1. Click **Create**.
1. In the **Create resource** window that opens, enter the pool name in the **Name** field.
1. On the **Configuration** tab, set the lease lifetime in the **Lease TTL** field, and in the **Pools** block, set the network (**Network**), the address ranges (**Ranges**), and the routes (**Routes**).
1. Click **Apply**.

{{% /tab %}}

{{< /tabs >}}

#### Configuring the guest OS for interfaces added on the fly

When an additional network interface is attached to an already running VM, the guest OS has to be configured to bring new network interfaces up automatically and request a DHCP lease. By default, Linux doesn't start a DHCP client on interfaces added on the fly.

To make such interfaces configure themselves, use one of the following approaches in the guest OS:

- **NetworkManager** (Ubuntu, RHEL, CentOS): Configures new interfaces with DHCP automatically, if the `network-manager` service is running.
- **A udev rule** (Alpine and other systems without `network-manager`): Add a udev rule to bring new interfaces up:

  ```yaml
  write_files:
    - path: /etc/udev/rules.d/90-hotplug-network.rules
      content: |
        SUBSYSTEM=="net", ACTION=="add", RUN+="/sbin/ifup %k"
  ```

Interfaces present at VM boot (included in the initial network configuration) don't need any extra setup, because the guest OS configures them at startup through Cloud-Init.

### Connecting to a physical network through SR-IOV

{{< alert level="info" >}}
Connecting to a physical network through SR-IOV is an experimental feature available in commercial Deckhouse Platform editions.
{{< /alert >}}

You can connect a VM directly to a physical network through a virtual function (VF) of a node network card that supports SR-IOV. The VF goes to the VM as a PCI device, and the guest OS works with it under the vendor driver. This gives the VM the full bandwidth of the link and lets it use DPDK.

The administrator prepares the physical network (the [UnderlayNetwork](/modules/sdn/cr.html#underlaynetwork) resource of the `sdn` module) and the project namespace, so ask them for the network name.

To connect a VM to a physical network, add an entry with the `UnderlayNetwork` type and the network name to the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) block. The optional [`vlanID`](cr.html#virtualmachine-v1alpha2-spec-networks-vlanid) parameter sets the VLAN tag of the VM traffic in this network and accepts values from 1 to 4094.

Example of connecting a VM to the main cluster network and the `fast-net` physical network:

```yaml
spec:
  networks:
    - type: Main
    - type: UnderlayNetwork
      name: fast-net # UnderlayNetwork name.
      vlanID: 300 # Optional VLAN tag.
```

After the VM starts, the VF appears in the guest OS as a network card, for example, in the `lspci` output. The platform allocates the MAC address of the interface from the pool of [VirtualMachineMACAddress](cr.html#virtualmachinemacaddress) resources and shows it in the VM status:

```yaml
status:
  networks:
    - type: Main
    - type: UnderlayNetwork
      name: fast-net
      macAddress: 5e:e6:19:54:f9:be
      virtualMachineMACAddressName: linux-vm-5jqxg
```

The guest OS must have the VF driver for the node network card model installed. The platform doesn't assign an IP address on this interface, so configure addressing in the guest OS, for example, with Cloud-Init. The guest OS also assigns the interface name, and the `id` parameter doesn't affect it.

#### SR-IOV connection specifics

When you connect a VM to a physical network, consider the following specifics:

- A VM starts only on a node with a free VF of this network. If there are no free VFs, the VM stays in the `Pending` phase until one of them becomes free.
- If the UnderlayNetwork isn't ready yet, the VM starts without this interface, and the `NetworkReady` condition gets the `False` status and the `NetworkNotReady` reason.
- Adding, removing, and changing entries with the `UnderlayNetwork` type apply only after the VM restarts.
- A VM connected to a physical network can't be moved by live migration, so you have to stop it before the node is put into maintenance. The `Migratable` condition of such a VM gets the `VirtualMachineHostDevicesNotMigratable` reason.
- You can't set the [`ipAddressName`](cr.html#virtualmachine-v1alpha2-spec-networks-ipaddressname) parameter for this network type, a specification with it is rejected.
- Network security policies (NetworkPolicy) don't apply to this interface.

## Snapshots, recovery, and cloning

A snapshot captures the state of a virtual machine (VM) or its disk at a point in time. For example, before you update the guest OS, you can take a VM snapshot, and if the update fails, return the VM to the state from the snapshot. You can also create a new VM or a new disk from a snapshot, that is, clone them.

Deckhouse Platform has three kinds of snapshots:

- A [disk snapshot](#creating-disk-snapshots) saves the data of one disk. It helps to recover the disk or create a new one from it.
- A [VM snapshot](#creating-vm-snapshots) saves the VM parameters and the data of all its disks. It helps to return the VM to a previous state or clone it.
- A [project snapshot](#project-snapshots) saves all VMs of the project at once together with their disks and the other project resources. It helps to export VMs from the cluster and restore them in another project or cluster.

Snapshots are stored in the same cluster and the same storage as the VMs. They help after an error inside a VM, but not after the storage or the cluster is lost. For this case, keep a [VM copy outside the cluster](#exporting-and-importing-vms).

{{< alert level="info" >}}
Snapshots require the [`storage-foundation`](/modules/storage-foundation/) and [`state-snapshotter`](/modules/state-snapshotter/) modules. Snapshots taken before the `state-snapshotter` module was enabled can also be used for recovery and cloning.
{{< /alert >}}

### Consistent snapshots

Snapshots can be consistent or inconsistent. The `requiredConsistency` parameter is responsible for this, and its default value is `true`, which means that a consistent snapshot is required.

A consistent snapshot captures a coherent and integral state of the disk data. You can create such a snapshot when one of the following conditions is met:

- the disk isn't attached to any virtual machine, and then the snapshot is always consistent;
- the virtual machine is powered off;
- [`qemu-guest-agent`](#guest-os-agent) is installed and running in the guest OS. When the snapshot is created, it temporarily pauses ("freezes") the file system to keep the data coherent.

An inconsistent snapshot may not reflect a coherent state of the virtual machine disks and its components. Such a snapshot is created if the snapshot manifest specifies `requiredConsistency: false` and the VM is running. The file system isn't frozen then, even if `qemu-guest-agent` is running.

QEMU Guest Agent supports hook scripts that prepare applications for a snapshot without stopping services, keeping the state coherent at the application level. Configuring hook scripts is described in [Guest OS agent](#guest-os-agent).

{{< alert level="warning" >}}
When recovering from such a snapshot, file system integrity problems are possible, because the data state may be incoherent.
{{< /alert >}}

### Creating disk snapshots

A disk snapshot saves the disk data at the moment of creation and serves as a source for new disks.

Disk snapshots are described by the [VirtualDiskSnapshot](cr.html#virtualdisksnapshot) resource. They can serve as a data source when creating new disks, for example to clone or recover information.

Data integrity is guaranteed when a snapshot is created in one of the following cases:

- The disk isn't attached to any virtual machine.
- The VM is powered off.
- The VM is running, qemu-guest-agent is installed in the guest OS, and the file system was successfully frozen (the fsfreeze operation).

If data consistency isn't required (for example, for test scenarios), set the [`.spec.requiredConsistency`](cr.html#virtualdisksnapshot-v1alpha2-spec-requiredconsistency) parameter of the snapshot to `false`. The snapshot is then created on a running VM without freezing the file system, including when the disk is attached to it.

A snapshot of a disk attached to a running VM freezes only the file systems on that disk when the disk has mounted file systems and none of them also uses other disks. The other file systems of the guest OS stay writable while the snapshot is taken. In all other cases, all file systems of the VM are frozen:

- the disk has no mounted file systems, for example a raw disk or a block device of a nested cluster;
- a file system of the disk also uses other disks, for example a software RAID or LVM volume spread over several disks;
- the guest agent doesn't report which disks the file systems use.

Once the snapshot is `Ready`, an event with the `FilesystemFreezeScope` reason and the `.status.captureState.domainSpecificController.message` field of the snapshot tell whether only the file systems of the disk or all file systems of the VM were frozen, and why. The following command shows this message:

```bash
d8 k -n <NAMESPACE> get vdsnapshot <VD_SNAPSHOT_NAME> -o jsonpath='{.status.captureState.domainSpecificController.message}'
```

For a snapshot taken before the `state-snapshotter` module was enabled, the message is in the `Ready` condition of the snapshot.

The freeze of only the file systems of a disk is supported and tested on Linux guests.

A snapshot taken as part of a VM snapshot always freezes all file systems of the VM.

A disk snapshot goes through the following phases:

- `Pending`: Waiting for all dependent resources required to create the snapshot to become ready.
- `InProgress`: The virtual disk snapshot is being created.
- `Ready`: The snapshot was created successfully and the virtual disk snapshot is available for use.
- `Failed`: An error occurred while creating the virtual disk snapshot.
- `Terminating`: The resource is being deleted.

The [`.status.conditions`](cr.html#virtualdisksnapshot-v1alpha2-status-conditions) block shows the reason for a problem with the resource.

{{< tabs name="snap-disk-create" >}}

{{% tab name="Using the CLI" %}}

Here is an example manifest for creating a disk snapshot:

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualDiskSnapshot
metadata:
  name: linux-vm-root-snapshot
spec:
  requiredConsistency: true
  virtualDiskName: linux-vm-root
EOF
```

To view the list of disk snapshots, run the following command:

```bash
d8 k get vdsnapshot
```

Example output:

```console {.nowrap-default}
NAME                   PHASE     CONSISTENT   AGE
linux-vm-root-snapshot Ready     true         3m2s
```

The `true` value in the `CONSISTENT` column means that the snapshot is consistent. It's determined automatically from the snapshot creation conditions and isn't changed manually.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Disk snapshots**.
1. Click **Create**.
1. In the **Create resource** window that opens, enter the snapshot name in the **Name** field.
1. On the **Configuration** tab, select the disk to take the snapshot from in the **Virtual disk name** field.
1. Enable the **Required consistency** toggle.
1. Click **Apply**.
1. The snapshot status is shown in the **Status** column.

{{% /tab %}}

{{< /tabs >}}

### Recovering disks from snapshots

A new disk is created from a snapshot, and the original disk stays untouched.

{{< tabs name="snap-disk-restore" >}}

{{% tab name="Using the CLI" %}}

To recover a disk from a previously created disk snapshot, specify the corresponding object as the `dataSource`:

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualDisk
metadata:
  name: linux-vm-root
spec:
  # Disk storage parameters.
  persistentVolumeClaim:
    # Specify a size larger than the value.
    size: 10Gi
    # Specify the name of your StorageClass.
    storageClassName: rv-thin-r2
  # The source the disk is created from.
  dataSource:
    type: ObjectRef
    objectRef:
      kind: VirtualDiskSnapshot
      name: linux-vm-root-snapshot
EOF
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Disks**.
1. Click **Create**.
1. In the form that opens, enter the disk name in the **Disk name** field.
1. In the **Source** field, select the disk snapshot you want to recover from in the drop-down list.
1. In the **Size** field, set a size equal to or larger than the size of the original disk.
1. In the **Storage class** field, select the StorageClass of the original disk.
1. Click **Create**.
1. The disk status is shown on its page.

{{% /tab %}}

{{< /tabs >}}

### Creating VM snapshots

A virtual machine snapshot is the saved state of a virtual machine at a certain point in time. To create virtual machine snapshots, use the [VirtualMachineSnapshot](cr.html#virtualmachinesnapshot) resource.

{{< alert level="warning" >}}
Detach all images ([VirtualImage](cr.html#virtualimage)/ClusterVirtualImage) from a virtual machine before taking its snapshot. Disk images aren't saved along with the VM snapshot, and their absence in the cluster during recovery can leave the virtual machine unable to start, in the Pending state, waiting for the image to become available.
{{< /alert >}}

Creating a virtual machine snapshot fails if at least one of the following conditions is met:

- not all dependent devices of the virtual machine are ready;
- one of the dependent devices is a disk that is being resized.

{{< alert level="warning" >}}
If the virtual machine has changes pending a restart at the moment the snapshot is taken, the updated configuration goes into the snapshot.
{{< /alert >}}

When a snapshot is created, the dynamic IP address of the VM is automatically converted to a static one and saved for recovery. If you don't need the conversion and the reuse of the old address, set the [`.spec.keepIPAddress`](cr.html#virtualmachinesnapshot-v1alpha2-spec-keepipaddress) parameter to `Never`, and the address type stays as it is (`Auto` or `Static`).

A VM snapshot includes the data of all VM disks. To keep a disk out of the snapshot, for example a disk with temporary data, add the `state-snapshotter.deckhouse.io/exclude` label to the disk before you take the snapshot. The label value is ignored, and the disk is excluded with any value.

The following example shows how to create a virtual machine snapshot:

{{< tabs name="snap-vm-create" >}}

{{% tab name="Using the CLI" %}}

Here is an example manifest for creating a virtual machine snapshot:

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineSnapshot
metadata:
  name: linux-vm-snapshot
spec:
  virtualMachineName: linux-vm
  requiredConsistency: true
  keepIPAddress: Never
EOF
```

After the snapshot is created successfully, its status reflects the list of saved resources.

Example output:

```yaml
status:
  ...
  resources:
  - apiVersion: virtualization.deckhouse.io/v1alpha2
    kind: VirtualMachine
    name: linux-vm
  - apiVersion: v1
    kind: Secret
    name: cloud-init
  - apiVersion: virtualization.deckhouse.io/v1alpha2
    kind: VirtualDisk
    name: linux-vm-root
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. Go to the **Snapshots** tab.
1. Click **Add**.
1. In the form that opens, enter `linux-vm-snapshot` in the **Snapshot name** field.
1. Enable the **Integrity guarantee** toggle.
1. Click **Create**.
1. The snapshot status is shown on its page.
1. The created snapshots are listed on the **Snapshots** tab of the virtual machine, with the **Name**, **Status**, **Creation date**, and **Consistent** columns.

{{% /tab %}}

{{< /tabs >}}

### Recovering a VM

Recovery returns a machine and its disks to the state saved in a snapshot. It's started by a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource of the `Restore` type, which has three modes:

- `DryRun`: A dry run of the recovery operation, needed to check for possible conflicts, which are shown in the resource status (`status.resources`).
- `Strict`: The strict recovery mode, when the VM has to be recovered exactly as in the snapshot; missing external dependencies can leave the VM in `Pending` after recovery.
- `BestEffort`: Missing external dependencies ([ClusterVirtualImage](cr.html#clustervirtualimage), [VirtualImage](cr.html#virtualimage)) are ignored and removed from the VM configuration.

Recovering a virtual machine from a snapshot is possible only when all of the following conditions are met:

- The VM being recovered is present in the cluster (the [VirtualMachine](cr.html#virtualmachine) resource exists and its `.metadata.uid` matches the identifier used when the snapshot was created).
- The disks being recovered (identified by name) either aren't attached to other VMs or are absent from the cluster.
- The IP address being recovered either isn't taken by another VM or is absent from the cluster.
- The MAC addresses being recovered either aren't used by other VMs or are absent from the cluster.

The disks of the machine are recovered along with it, so the disk specification contains the `dataSource` parameter with a reference to the disk snapshot needed.

{{< alert level="warning" >}}
If some resources the VM depends on (for example, [VirtualMachineClass](cr.html#virtualmachineclass), [VirtualImage](cr.html#virtualimage), [ClusterVirtualImage](cr.html#clustervirtualimage)) are absent from the cluster but existed at the moment the snapshot was created, the VM stays in the `Pending` state after recovery. In that case, edit the VM configuration manually and update or remove the missing dependencies.
{{< /alert >}}

{{< alert level="warning" >}}
Don't cancel a recovery operation from a snapshot, that is, don't delete the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource in the `InProgress` phase, because this can leave the virtual machine being recovered in an inconsistent state.
{{< /alert >}}

{{< tabs name="snap-vm-restore" >}}

{{% tab name="Using the CLI" %}}

Recovery is started by a [VirtualMachineOperation](cr.html#virtualmachineoperation) resource of the `Restore` type:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineOperation
metadata:
  name: <VMOP_NAME>
spec:
  type: Restore
  virtualMachineName: <VM_NAME>
  restore:
    mode: DryRun | Strict | BestEffort
    virtualMachineSnapshotName: <VM_SNAPSHOT_NAME>
```

To view information about conflicts when recovering a VM from a snapshot, check the resource status:

```bash
d8 k get vmop <VMOP_NAME> -o json | jq '.status.resources'
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the virtual machine you need from the list and click the ellipsis button.
1. In the menu that opens, select **Restore**.
1. In the **Machine recovery** window that opens, select the snapshot in the **Virtual machine snapshot name** field.
1. In the **Recovery mode** field, select `Strict` or `BestEffort`.
1. Click **Restore**.

{{% /tab %}}

{{< /tabs >}}

### Cloning a VM

A virtual machine (VM) clone is created either from an existing VM or from a previously created snapshot of that machine.

{{< alert level="warning" >}}
The cloned VM gets a new IP address for the cluster network and new MAC addresses for the additional network interfaces (if there are any), so after cloning you have to reconfigure the network parameters of the guest OS.
{{< /alert >}}

{{< alert level="info" >}}
Labels aren't copied from the source VM to the clone. This prevents Service traffic (Services select VMs by labels) from being routed to the clone. If the clone has to be part of a Service, add the labels you need after cloning. For example:

```bash
d8 k label vm <VM_NAME> label-name=label-value
```

{{< /alert >}}

Cloning creates a copy of a VM, so the resources of the new VM have to have unique names. The `nameReplacements` and `customization` parameters are used for this:

- `nameReplacements`: Lets you replace the names of existing resources with new ones to avoid conflicts.
- `customization`: Sets a prefix or a suffix for the names of all cloned VM resources (disks, IP addresses, and so on).

Here is an example of renaming specific resources:

```yaml
nameReplacements:
  - from:
      kind: VirtualMachine
      name: <OLD_VM_NAME>
    to:
      name: <NEW_VM_NAME>
  - from:
      kind: VirtualDisk
      name: <OLD_DISK_NAME>
    to:
      name: <NEW_DISK_NAME>
  ...
```

As a result, a VM named `<NEW_VM_NAME>` is created, and the specified resources are renamed according to the replacement rules.

Here is an example of adding a prefix or a suffix to all resources:

```yaml
customization:
  namePrefix: <PREFIX>
  nameSuffix: <SUFFIX>
```

As a result, a VM named `<PREFIX><ORIGINAL_VM_NAME><SUFFIX>` is created, and all resources (disks, IP addresses, and so on) get the prefix and the suffix.

You can use one of three modes for the cloning operation:

- `DryRun`: A test run to check for possible conflicts. The results are shown in the `status.resources` field of the corresponding operation resource.
- `Strict`: The strict mode, which requires all resources with new names and their dependencies (for example, images) to be present in the VM being cloned.
- `BestEffort`: The mode in which missing external dependencies (for example, [ClusterVirtualImage](cr.html#clustervirtualimage), [VirtualImage](cr.html#virtualimage)) are automatically removed from the configuration of the VM being cloned.

To view information about the conflicts that arose during cloning, check the status of the operation resource:

```bash
# For cloning from an existing VM.
d8 k get vmop <VMOP_NAME> -o json | jq '.status.resources'

# For cloning from a VM snapshot.
d8 k get vmsop <VMSOP_NAME> -o json | jq '.status.resources'
```

#### Creating a clone of an existing VM

A clone is assembled from temporary snapshots of a machine, so you don't have to stop it.

A VM is cloned using the [VirtualMachineOperation](cr.html#virtualmachineoperation) resource with the `Clone` operation type, both for powered-off and for running virtual machines. When a running VM is cloned, a consistent snapshot is created automatically, and the clone is then built from it.

During cloning, temporary snapshots are created automatically for the virtual machine and all its disks, and the new VM is assembled from them. After cloning finishes, the temporary snapshots are deleted, so you won't see them in the resource list. The specification of the cloned disks still keeps a reference (`dataSource`) to the corresponding snapshot, even though the snapshot itself no longer exists. This is expected behavior and doesn't indicate a problem, because by the time the clone starts, all the necessary data has already been transferred to the new disks.

{{< alert level="warning" >}}
Set the `.spec.runPolicy: AlwaysOff` parameter in the configuration of the VM being cloned to prevent the clone from starting automatically: the clone inherits the behavior of the parent VM.
{{< /alert >}}

Before cloning, prepare the guest OS to avoid conflicts of unique identifiers and network settings.

Linux:

- clear `machine-id` with the `sudo truncate -s 0 /etc/machine-id` command (for systemd) or delete the `/var/lib/dbus/machine-id` file;
- delete the SSH host keys: `sudo rm -f /etc/ssh/ssh_host_*`;
- clear the network interface configurations (if static settings are used);
- clear the Cloud-Init cache (if it's used): `sudo cloud-init clean`.

Windows:

- run generalization with `sysprep` using the `/generalize` parameter, or use tools to clear unique identifiers (SID, hostname, and so on).

{{< tabs name="vm-clone" >}}

{{% tab name="Using the CLI" %}}

To create a VM clone, use the following resource:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineOperation
metadata:
  name: <VMOP_NAME>
spec:
  type: Clone
  virtualMachineName: <name of the VM to be cloned>
  clone:
    mode: DryRun | Strict | BestEffort
    nameReplacements: []
    customization: {}
```

The `nameReplacements` and `customization` parameters are set in the [`.spec.clone`](cr.html#virtualmachineoperation-v1alpha2-spec-clone) block.

The following example shows cloning a VM named `database` and the `database-root` disk attached to it.

An example with renaming specific resources:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineOperation
metadata:
  name: clone-database
spec:
  type: Clone
  virtualMachineName: database
  clone:
    mode: Strict
    nameReplacements:
      - from:
          kind: VirtualMachine
          name: database
        to:
          name: database-clone
      - from:
          kind: VirtualDisk
          name: database-root
        to:
          name: database-clone-root
```

As a result, a VM named `database-clone` and a disk named `database-clone-root` are created.

An example with a prefix for all resources:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineOperation
metadata:
  name: clone-database
spec:
  type: Clone
  virtualMachineName: database
  clone:
    mode: Strict
    customization:
      namePrefix: clone-
      nameSuffix: -prod
```

As a result, a VM named `clone-database-prod` and a disk named `clone-database-root-prod` are created.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the virtual machine you need from the list and click the ellipsis button.
1. In the menu that opens, select **Clone**.
1. In the **Machine cloning** window that opens, select the snapshot to create the clone from in the **Virtual machine snapshot name** field. The clone is created from a snapshot, so prepare the snapshot in advance.
1. In the **Cloning mode** field, select `Strict` or `BestEffort`.
1. If required, set new names for the clone resources in the **Customization** → **Resource renaming** block, specifying the resource type, the original name, and the new name.
1. Click **Clone**.

{{% /tab %}}

{{< /tabs >}}

#### Creating a clone from a VM snapshot

A VM is cloned from a snapshot using the [VirtualMachineSnapshotOperation](cr.html#virtualmachinesnapshotoperation) resource with the `CreateVirtualMachine` operation type.

To create a VM clone from a snapshot, use the following resource:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineSnapshotOperation
metadata:
  name: <VMSOP_NAME>
spec:
  type: CreateVirtualMachine
  virtualMachineSnapshotName: <name of the VM snapshot from which to clone>
  createVirtualMachine:
    mode: DryRun | Strict | BestEffort
    nameReplacements: []
    customization: {}
```

The `nameReplacements` and `customization` parameters are configured in the [`.spec.createVirtualMachine`](cr.html#virtualmachinesnapshotoperation-v1alpha2-spec-createvirtualmachine) block ([general description](#cloning-a-vm) above).

To view the list of resources saved in a snapshot, run the following command:

```bash
d8 k get vmsnapshot <SNAPSHOT_NAME> -o jsonpath='{.status.resources}' | jq
```

{{< alert level="info" >}}
When a VM is cloned from a snapshot, the disks related to it are also created from the corresponding snapshots, so the disk specification contains the `dataSource` parameter with a reference to the disk snapshot needed.
{{< /alert >}}

The following example shows cloning from a VM snapshot named `database-snapshot`, which contains the `database` VM and the `database-root` disk.

An example with renaming specific resources:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineSnapshotOperation
metadata:
  name: clone-database-from-snapshot
spec:
  type: CreateVirtualMachine
  virtualMachineSnapshotName: database-snapshot
  createVirtualMachine:
    mode: Strict
    nameReplacements:
      - from:
          kind: VirtualMachine
          name: database
        to:
          name: database-clone
      - from:
          kind: VirtualDisk
          name: database-root
        to:
          name: database-clone-root
```

As a result, a VM named `database-clone` and a disk named `database-clone-root` are created.

An example with a prefix for all resources:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachineSnapshotOperation
metadata:
  name: clone-database-from-snapshot
spec:
  type: CreateVirtualMachine
  virtualMachineSnapshotName: database-snapshot
  createVirtualMachine:
    mode: Strict
    customization:
      namePrefix: clone-
      nameSuffix: -prod
```

As a result, a VM named `clone-database-prod` and a disk named `clone-database-root-prod` are created.

### Project snapshots

A project snapshot saves all VMs of the project together with their disks and the other project resources in one operation. It is used to export a whole VM from the cluster and later restore it in another namespace or cluster.

For each VM, the project snapshot includes a [VM snapshot](#creating-vm-snapshots) with the VM parameters and disk data. Disks that aren't attached to a VM are saved as disk snapshots, and the other project resources are saved in the snapshot as well. Image data, cluster images, and VM classes aren't part of the project snapshot.

A snapshot of a running VM is taken with a filesystem freeze, which the [guest OS agent](#guest-os-agent) performs. Because of this, a project snapshot is taken only if the agent runs in each running VM of the project.

The freeze applies to all VM disks at once, and the disks of one VM are saved consistently with each other. Different VMs of the project are frozen independently, so ensure data consistency between them, for example between the nodes of a database cluster, with the application itself.

To keep a VM or a disk out of the project snapshot, add the `state-snapshotter.deckhouse.io/exclude` label to this resource before you take the snapshot. The label on a VM doesn't exclude its disks, so add it to each disk of this VM as well.

{{< tabs name="namespace-snapshot-create" >}}

{{% tab name="Using the CLI" %}}

Take a project snapshot and wait until it is ready:

```bash
d8 snapshot create <SNAPSHOT_NAME> -n <NAMESPACE> --wait
```

Here, `<SNAPSHOT_NAME>` is the snapshot name, and `<NAMESPACE>` is the project namespace.

List the project snapshots:

```bash
d8 k -n <NAMESPACE> get snap
```

Example output:

```console {.nowrap-default}
NAME            READY   REASON      CONTENT                        AGE
project-backup  True    Completed   nss-content-1f4b0c9d2a3e5f76   30s
```

The snapshot is ready when the `READY` column shows `True` and the `REASON` column shows `Completed`.

To see which VMs, disks, and resources went into the snapshot, run the command:

```bash
d8 snapshot describe <SNAPSHOT_NAME> -n <NAMESPACE>
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to the **Snapshots** section.
1. Click **Create** and confirm the snapshot creation.
1. Wait until the **Status** column shows that the snapshot is ready. The snapshot contents are shown on its page in the **Snapshot contents** tab.

{{% /tab %}}

{{< /tabs >}}

To delete a project snapshot, run the `d8 snapshot delete <SNAPSHOT_NAME> -n <NAMESPACE> --wait` command. The VM and disk snapshots in it are deleted together with it and are protected from separate deletion. After the snapshot is deleted, the platform keeps its data for 30 more days, and during this time the data takes up space in the storage. This period is set by the [`snapshotTtlAfterDelete`](/modules/state-snapshotter/configuration.html#parameters-snapshotttlafterdelete) parameter of the `state-snapshotter` module.

## Exporting and importing VMs

Export saves a copy of a virtual machine (VM) or its disk outside the Deckhouse Platform cluster, and import loads such a copy back into the same or another cluster. Export is useful in the following cases:

- **Backup.** VM snapshots are stored in the same cluster and storage as the VM and are lost with it if the storage or the cluster fails. A copy exported outside the cluster lets you restore the VM even after such a failure.
- **A VM copy in another cluster.** You can upload an exported VM to another cluster and run it there, for example in a reserve cluster. The source VM stays in place.
- **Disk data outside the cluster.** You can download a disk image to check its contents or hand it over to another team.

{{< alert level="info" >}}
Export and import require the [`storage-foundation`](/modules/storage-foundation/) and [`state-snapshotter`](/modules/state-snapshotter/) modules and, on the command line, the `d8` utility version 0.33.14 or later.
{{< /alert >}}

What to export depends on the task:

- Export a [VM disk](#exporting-a-vm-disk) if you need the data of one disk and can stop the VM. The disk is saved to a file in the RAW format, which you later upload to the cluster as a new disk or image.
- Export a [VM snapshot](#exporting-a-vm-snapshot) if you need the disk data of a running VM. Each disk from the snapshot is saved to a separate file in the RAW format, and the VM parameters aren't saved.
- Export a [whole VM](#exporting-a-whole-vm) if you need to restore the VM later together with its parameters, for example for backup. The VM is exported as part of a project snapshot together with its disks and the other project resources and is restored by an [import](#importing-a-vm-from-an-exported-copy).

### Requirements and limitations

A disk is exported only from a stopped VM, but the disk storage can be any. A VM snapshot and a whole VM can be exported without stopping the VM. For this, the [guest OS agent](#guest-os-agent) must run in a running VM, and the VM disks must be on a storage with snapshot support. The storage needs this support because it takes the disk snapshots itself. Ask the cluster administrator which storage classes support snapshots.

A user with the `manager` or `admin` role in the project can take snapshots. Exporting and importing disk data requires the `admin` role or the data transfer permission, which the cluster administrator grants. If the `d8` command fails with the `not authorized to use this resource` error, request this permission from the cluster administrator.

The `d8` utility detects whether it runs in the cluster network and chooses how to transfer the data. If the detection fails, set the `--publish=false` flag in the cluster network or `--publish=true` outside it. Outside the cluster network, the data is transferred only if the kubeconfig uses token authentication.

Keep in mind the following export limitations:

- You can't export a disk snapshot taken before the `state-snapshotter` module was enabled. Take a new snapshot of such a disk.
- Image data isn't part of the export, so detach images from the VM before you take the snapshot.
- Cluster images ([ClusterVirtualImage](cr.html#clustervirtualimage)) and VM classes ([VirtualMachineClass](cr.html#virtualmachineclass)) aren't part of the project snapshot. They must exist in advance in the cluster where the VM is restored.

### Storing exported copies

An exported copy is saved on the computer you run the export from. The `d8` utility saves a disk to a file and a whole VM to a directory, and the web interface saves a disk to a file and a whole VM to a ZIP archive. After that, you can move the copy to any file storage and import it back when you need it.

The size of a VM copy can reach the total size of its disks. To make the copy smaller, the `d8` utility compresses the disk data with zstd by default, and in the web interface you turn this compression on when you download.

You can import a VM copy exported with the `d8` utility in the web interface, and the other way around. The `d8` utility accepts only a directory, so unpack a ZIP archive from the web interface before you upload it.

{{< alert level="warning" >}}
A VM copy contains the project Secrets as they are, including the Secrets with cloud-init and Sysprep settings, which can hold passwords and keys. Keep the copy in a protected storage and restrict access to it.
{{< /alert >}}

Before you move a VM copy to a storage, check its integrity:

```bash
d8 snapshot local describe ./<DIRECTORY>
```

Here, `<DIRECTORY>` is the directory with the copy. The command verifies the checksums of all data in the copy and works without a cluster connection. For large disks, the check can take a long time.

### Exporting a VM disk

Disk export saves the disk contents to a file in the RAW format. You can export a disk only while the VM it is attached to is stopped. While the export runs, the disk is in the `Exporting` phase, and a VM with this disk won't start. To export disk data without stopping the VM, export a [VM snapshot](#exporting-a-vm-snapshot).

{{< tabs name="data-export" >}}

{{% tab name="Using the CLI" %}}

Export the disk to a file:

```bash
d8 data export download -n <NAMESPACE> vd/<VD_NAME> -o disk.img --cleanup=true
```

Here, `<NAMESPACE>` is the project namespace, and `<VD_NAME>` is the disk name.

The `--cleanup=true` flag ends the export right after the download, and the disk becomes available to the VM again. Without this flag, the utility asks for confirmation, and in non-interactive mode the export ends after two minutes of inactivity.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Stop the virtual machine the disk is attached to. While the disk is in use, the **Download** item isn't available.
1. Go to **Virtualization** → **Disks**.
1. In the row of the disk you need, click the ellipsis button and select **Download**.
1. Wait until the **Preparing...** step in the **Download** window changes to **Complete**. The file downloads automatically as soon as it's created. If that doesn't happen, click **Download** in the window.

{{% /tab %}}

{{< /tabs >}}

### Exporting a VM snapshot

A VM snapshot export saves the data of the VM disks without stopping the VM. Each disk in a [VM snapshot](#creating-vm-snapshots) is stored as a separate disk snapshot, and each such snapshot is exported to its own file in the RAW format. The VM parameters aren't exported, so to save a VM with its parameters, export the [whole VM](#exporting-a-whole-vm).

A snapshot of a single disk ([VirtualDiskSnapshot](cr.html#virtualdisksnapshot)) is exported the same way.

{{< tabs name="data-export-snapshot" >}}

{{% tab name="Using the CLI" %}}

To export the disks from a VM snapshot, follow these steps:

1. Get the names of the disk snapshots that are part of the VM snapshot:

   ```bash
   d8 k -n <NAMESPACE> get vmsnapshot <VM_SNAPSHOT_NAME> -o jsonpath='{.status.childrenSnapshotRefs[*].name}'
   ```

   Here, `<NAMESPACE>` is the project namespace, and `<VM_SNAPSHOT_NAME>` is the VM snapshot name.

1. Export each disk snapshot to a separate file:

   ```bash
   d8 data export download -n <NAMESPACE> vds/<VD_SNAPSHOT_NAME> -o disk.img --cleanup=true
   ```

   Here, `<VD_SNAPSHOT_NAME>` is the disk snapshot name.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Disk snapshots**.
1. In the row of the snapshot you need, click the ellipsis button and select **Download**.
1. Wait until the **Preparing...** step in the **Download** window changes to **Complete**. The file downloads automatically as soon as it's created. If that doesn't happen, click **Download** in the window.

{{% /tab %}}

{{< /tabs >}}

### Exporting a whole VM

A whole VM is exported as part of a [project snapshot](#project-snapshots), so the copy contains its parameters, the data of its disks, and the other project resources. From such a copy, the VM can be restored in another namespace or cluster. To skip extra VMs and disks, exclude them from the project snapshot before you take it.

{{< tabs name="namespace-snapshot-export" >}}

{{% tab name="Using the CLI" %}}

To export a whole VM, follow these steps:

1. Take a project snapshot and wait until it is ready:

   ```bash
   d8 snapshot create <SNAPSHOT_NAME> -n <NAMESPACE> --wait
   ```

   Here, `<SNAPSHOT_NAME>` is the snapshot name, and `<NAMESPACE>` is the project namespace.

1. Download the snapshot to a directory:

   ```bash
   d8 snapshot download <SNAPSHOT_NAME> -n <NAMESPACE> -o ./<DIRECTORY>
   ```

   Here, `<DIRECTORY>` is the directory where the copy is saved.

1. Check the integrity of the copy:

   ```bash
   d8 snapshot local describe ./<DIRECTORY>
   ```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to the **Snapshots** section.
1. Open the snapshot you need and click **Download snapshot**.
1. To reduce the archive size, select `zstd` in the **Volume data compression** field.
1. Wait until the ZIP archive download is complete.

{{% /tab %}}

{{< /tabs >}}

### Importing a disk and a disk snapshot

An exported disk and an exported disk snapshot are stored in the same RAW format and are uploaded to the cluster the same way, as a new disk or image. The steps are described in the [Uploading a disk from the command line](#uploading-a-disk-from-the-command-line) and [Uploading an image from the command line](#uploading-an-image-from-the-command-line) sections.

### Importing a VM from an exported copy

A VM import restores the VM from a copy exported [together with the project](#exporting-a-whole-vm). It is needed to bring a VM back after it is deleted or the cluster fails and to run a VM copy in another cluster. The copy is uploaded to the target namespace, and the VMs, their disks, and the other project resources are restored from it. The target namespace must exist in advance. To upload the copy to another cluster, set the connection context of that cluster with the `--context` flag or the kubeconfig file with the `--kubeconfig` flag.

A restore applies the resources from the copy over existing resources with the same names, so upload the copy to a namespace without such resources.

The VM is restored with the IP and MAC addresses from the snapshot. Its IP address must belong to the VM subnets of the target cluster and must be free. In the same cluster, the address of the source VM stays bound to its project even after the VM is deleted, so the restored VM can't get this address.

{{< tabs name="namespace-snapshot-import" >}}

{{% tab name="Using the CLI" %}}

To import a VM, follow these steps:

1. Upload the directory with the copy to the target namespace:

   ```bash
   d8 snapshot upload -n <TARGET_NAMESPACE> -i ./<DIRECTORY>
   ```

   Here, `<TARGET_NAMESPACE>` is the target namespace, and `<DIRECTORY>` is the directory with the copy.

1. Check that the uploaded snapshot is ready:

   ```bash
   d8 snapshot describe <SNAPSHOT_NAME> -n <TARGET_NAMESPACE>
   ```

   Here, `<SNAPSHOT_NAME>` is the snapshot name, which matches the name of the source snapshot.

1. Check that the resources from the snapshot can be applied without saving the changes:

   ```bash
   d8 snapshot restore <SNAPSHOT_NAME> -n <TARGET_NAMESPACE> --dry-run
   ```

1. Restore the resources:

   ```bash
   d8 snapshot restore <SNAPSHOT_NAME> -n <TARGET_NAMESPACE> --wait
   ```

1. Wait until the disks and the VMs are ready. The restore command doesn't wait for them, so track the resource phases:

   ```bash
   d8 k -n <TARGET_NAMESPACE> get vd,vm
   ```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the target project.
1. Go to the **Snapshots** section and click **Upload snapshot**.
1. Select the ZIP archive downloaded in the web interface or the directory created by the `d8 snapshot download` command.
1. Wait until the uploaded snapshot is ready.
1. Open the uploaded snapshot and, in the **Snapshot contents** tab, select the VMs and the resources to restore.
1. Click **Restore selected**, review the list of resources, and click **Restore**.

{{% /tab %}}

{{< /tabs >}}

### Restoring a previous version of a VM

You can return a VM to a previous version from a snapshot in the cluster or from an exported copy. The way depends on where the version you need is stored:

- If the VM snapshot is in the cluster, return the VM to it with a [restore operation](#recovering-a-vm). The VM is restored in place together with its disks.
- If the snapshot is no longer in the cluster, for example after the project is deleted, [import the VM from an exported copy](#importing-a-vm-from-an-exported-copy).

### Example of backing up and restoring a VM

The following example shows how to create a backup copy of a VM and restore it in a reserve cluster. Suppose the `prod` project runs the `db` VM with the guest OS agent started. The connection contexts of the main and reserve clusters are named `main` and `reserve`, the VM subnets in both clusters match, and an empty `prod` project exists in the reserve cluster.

To create a backup copy of the `db` VM, follow these steps:

1. Take a snapshot of the `prod` project:

   ```bash
   d8 snapshot create db-backup -n prod --context main --wait
   ```

1. Download the snapshot to the `./db-backup` directory:

   ```bash
   d8 snapshot download db-backup -n prod --context main -o ./db-backup
   ```

1. Check the integrity of the copy and move the directory to the backup storage:

   ```bash
   d8 snapshot local describe ./db-backup
   ```

To restore the `db` VM in the reserve cluster, follow these steps:

1. Upload the copy to the `prod` project of the reserve cluster:

   ```bash
   d8 snapshot upload -n prod --context reserve -i ./db-backup
   ```

1. Check that the uploaded snapshot is ready:

   ```bash
   d8 snapshot describe db-backup -n prod --context reserve
   ```

1. Restore the project resources together with the `db` VM and its disks:

   ```bash
   d8 snapshot restore db-backup -n prod --context reserve --wait
   ```

1. Wait until the disks and the VM are ready:

   ```bash
   d8 k -n prod --context reserve get vd,vm
   ```

### Troubleshooting VM export

A project snapshot doesn't become ready if a snapshot of at least one VM in it fails. To find such a VM snapshot, view the project snapshot tree:

```bash
d8 snapshot describe <SNAPSHOT_NAME> -n <NAMESPACE>
```

The following command shows the cause of the VM snapshot error:

```bash
d8 k -n <NAMESPACE> get vmsnapshot <VM_SNAPSHOT_NAME> -o jsonpath='{.status.captureState.domainSpecificController.message}'
```

Here, `<VM_SNAPSHOT_NAME>` is the name of the VM snapshot from the project snapshot tree.

A VM snapshot fails, for example, if the guest OS agent doesn't run in a running VM. Start the agent, stop the VM, or exclude it from the project snapshot. A failed project snapshot doesn't recover on its own, so after you fix the cause, delete it and take a new one.

## Virtual machine pools

{{< alert level="info" >}}
Available in commercial DP editions.
{{< /alert >}}

The [VirtualMachinePool](cr.html#virtualmachinepool) resource maintains a given number of identical virtual machines (VMs) and lets you scale them through the `scale` subresource, HorizontalPodAutoscaler (HPA), or KEDA. The `virtualMachineTemplate.spec` field matches the regular `VirtualMachineSpec`, so a replica is no different from a manually created virtual machine.

{{< alert level="warning" >}}
The `Legacy` OS type isn't supported in a pool, because replicas are differentiated by initialization, which these operating systems don't have, so every replica would be a byte-for-byte copy of one disk, and for Windows guest operating systems that also means the same SID on the network. A pool template with `osType: Legacy` is rejected. Create such virtual machines individually.
{{< /alert >}}

The following example shows how to create a virtual machine pool:

{{< tabs name="pool-create" >}}

{{% tab name="Using the CLI" %}}

Create a pool with the number of replicas you need and a virtual machine template. Pool disks are described in two blocks:

- `virtualDiskTemplates` describes each replica disk once, setting the `reclaim` policy, the size, and the data source.
- The `blockDeviceRefs` of the template references these disks by name with `kind: VirtualDisk` and sets the device order, that is, the boot order, exactly as in a regular [VirtualMachine](cr.html#virtualmachine).

Every `virtualDiskTemplates` entry has to appear in `blockDeviceRefs` exactly once, otherwise DP rejects the pool. Disk template names are unique.

Besides replica disks, `blockDeviceRefs` can list shared [VirtualImage](cr.html#virtualimage) and [ClusterVirtualImage](cr.html#clustervirtualimage) images, for example a single ISO or CD-ROM for all replicas. Such images are attached read-only, there's one of them for the whole pool, and they don't need an entry in `virtualDiskTemplates`.

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachinePool
metadata:
  name: runners
  namespace: ci
spec:
  replicas: 3
  scaleDownPolicy: NewestFirst
  virtualMachineTemplate:
    spec:
      runPolicy: AlwaysOn
      virtualMachineClassName: generic
      cpu:
        cores: 2
      memory:
        size: 4Gi
      # Cloud-init: each replica configures itself at first boot (identically for all).
      provisioning:
        type: UserData
        userData: |
          #cloud-config
          users:
            - name: cloud
              sudo: ALL=(ALL) NOPASSWD:ALL
              ssh_authorized_keys:
                - <SSH_PUBLIC_KEY>
      # Devices and boot order (the first one is bootable). VirtualDisk entries
      # reference virtualDiskTemplates by name (per-replica, resolved by the controller);
      # VirtualImage/ClusterVirtualImage is a shared read-only image for all replicas.
      blockDeviceRefs:
        - kind: VirtualDisk
          name: root          # boot disk
        - kind: VirtualDisk
          name: cache
        - kind: ClusterVirtualImage
          name: tools-iso      # shared CD-ROM, attached to every replica
  # Per-replica disk parameters (reclaim/size/source). Each of them has to be listed above.
  virtualDiskTemplates:
    # Writable root disk: one per replica, cloned from an image, deleted along with the replica.
    - name: root
      reclaim:
        onScaleDown: Delete
      spec:
        persistentVolumeClaim:
          size: 30Gi
        dataSource:
          type: ObjectRef
          objectRef:
            kind: VirtualImage
            name: ubuntu
    # Reusable cache: survives a scale-down and is reattached on a scale-up.
    - name: cache
      reclaim:
        onScaleDown: Retain
        keep: 5
        ttl: 30m
      spec:
        persistentVolumeClaim:
          size: 50Gi
EOF
```

Replicas are named `<POOL>-<RANDOM>`. Disks follow the same scheme, and a per-replica disk (`Delete`) is named `<REPLICA>-<TEMPLATE>` (for example, `runners-1b2e84-root`), while a reusable one (`Retain`) gets the `<POOL>-<TEMPLATE>-<RANDOM>` name. To view the replicas, run `d8 k get vm -l vmpool.virtualization.deckhouse.io/pool=runners`.

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **VM pools**.
1. Click **Create**.
1. In the **Create resource** window that opens, enter the pool name in the **Name** field.
1. On the **Configuration** tab, set the number of replicas in the **Replicas** field and the replica deletion policy in the **Scale Down Policy** field.
1. In the **Virtual Disk Templates** block, describe the replica disks, and in the **Virtual Machine Template** block, describe the virtual machine template.
1. Click **Apply**.

> The pool form is built from the [VirtualMachinePool](cr.html#virtualmachinepool) resource specification, so the field names match the resource parameters. You can paste a ready specification on the **YAML** tab.

{{% /tab %}}

{{< /tabs >}}

### Attaching a shared CD-ROM (or any shared image) to all replicas

Besides per-replica disks, `blockDeviceRefs` can reference read-only images, [ClusterVirtualImage](cr.html#clustervirtualimage) or [VirtualImage](cr.html#virtualimage). Such an image is shared, and all replicas attach the same file, for example an ISO with tools or drivers. Images aren't listed in `virtualDiskTemplates` (they have no per-replica state) and aren't part of the bijection.

Add the image to `blockDeviceRefs` at the position you need in the boot order. For an installation ISO, put it before the disk, and for a CD-ROM with tools, after it:

```yaml
spec:
  virtualMachineTemplate:
    spec:
      blockDeviceRefs:
        - kind: VirtualDisk           # Writable per-replica root disk, boots first.
          name: root
        - kind: ClusterVirtualImage   # Shared read-only CD-ROM, attached to every replica.
          name: tools-iso
  virtualDiskTemplates:
    - name: root
      spec:
        persistentVolumeClaim:
          size: 30Gi
        dataSource:
          type: ObjectRef
          objectRef:
            kind: ClusterVirtualImage
            name: ubuntu
```

An image is attached to existing replicas the same way as any other device, and a change to `blockDeviceRefs` applies to a live replica the next time it's recreated (rotation or scale-up).

### Scaling the pool

The number of replicas in a pool changes either manually or automatically, by an autoscaler.

A pool supports the standard `scale` subresource and publishes `status.selector`, so HPA reads CPU and memory metrics straight from the replicas without extra plumbing.

Besides CPU and memory, the pool works with custom metrics (`Pods`/`External` through `custom.metrics.k8s.io`/`external.metrics.k8s.io`) and with KEDA, for example to scale by the length of an external queue.

The `spec.scaleDownPolicy` field determines which replica is deleted on an unaddressed scale-down:

- `NewestFirst`: The youngest replicas are deleted first.
- `OldestFirst`: The oldest replicas are deleted first.
- `Explicit`: An unaddressed scale-down is forbidden; replicas can be removed only by name. Use it when only the caller knows which replica can be safely removed (for example, an idle one).

With `scaleDownPolicy: Explicit`, an autoscaler can only increase the number of replicas, and an unaddressed scale-down through the `scale` subresource is rejected.

{{< tabs name="pool-scale" >}}

{{% tab name="Using the CLI" %}}

To change the number of replicas manually, run the following command:

```bash
d8 k scale virtualmachinepool/runners -n ci --replicas=8
```

Here is an example of HPA configuration for a pool:

```yaml
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: runners
  namespace: ci
spec:
  scaleTargetRef:
    apiVersion: virtualization.deckhouse.io/v1alpha2
    kind: VirtualMachinePool
    name: runners
  minReplicas: 3
  maxReplicas: 20
  metrics:
    - type: Resource
      resource:
        name: cpu
        target:
          type: Utilization
          averageUtilization: 70
```

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **VM pools**.
1. Select the pool you need from the list and click its name.
1. On the **Configuration** tab, set the new value in the **Replicas** field.
1. Click **Apply**.
1. The scaling progress is shown in the pool list, in the **Status** and **Ready** columns.

{{% /tab %}}

{{< /tabs >}}

### Deleting specific replicas

By default, when a pool scales down, the controller picks which replica to delete itself.

To remove exactly the replicas you specify (and scale the pool down by that number), use the `scaleDownWith` subresource:

```bash
d8 k create --raw \
  /apis/subresources.virtualization.deckhouse.io/v1alpha2/namespaces/ci/virtualmachinepools/runners/scaledownwith \
  -f - <<'EOF'
{"targets": ["runners-1b2e84", "runners-9c0d11"]}
EOF
```

A plain `d8 k delete vm` doesn't scale the pool down, because the controller treats it as a lost replica and creates a replacement.

### Reusable disks (reclaim)

The `reclaim` policy sets what happens to a replica disk when the replica is removed from the pool.

The `reclaim.onScaleDown` parameter of a `virtualDiskTemplates` element defines this behavior. `reclaim` is optional; if it isn't set, the disk is treated as `Delete`.

- `Delete` (default): The disk belongs to the virtual machine and is deleted along with it; nothing is left after the replica.
- `Retain`: The disk belongs to the pool, survives the replica, and is reattached to the next one on a scale-up. It suits state that's expensive to recreate and has to survive VM recreation, so that scaling back up is warm rather than cold.

`keep` and `ttl` configure the pool of free `Retain` disks (they apply only to `Retain`):

- `keep`: How many recently freed disks to always keep warm for an instant scale-up. `ttl` doesn't apply to them.
- `ttl`: How long a free disk lives beyond the warm buffer before garbage collection.

Examples:

```yaml
# Ephemeral disk: deleted along with the replica (Delete by default).
- name: root
  spec:
    persistentVolumeClaim: { size: 30Gi }
    dataSource: { type: ObjectRef, objectRef: { kind: VirtualImage, name: ubuntu } }

# Reusable disk: keep 3 warm for a fast scale-up, collect the rest after 1h of idling.
- name: cache
  reclaim:
    onScaleDown: Retain
    keep: 3
    ttl: 1h
  spec:
    persistentVolumeClaim: { size: 100Gi }

# Reusable disk without a limit: always reused, never deleted automatically (no ttl).
- name: data
  reclaim:
    onScaleDown: Retain
  spec:
    persistentVolumeClaim: { size: 20Gi }
```

Invalid combinations are rejected on creation and modification. The `keep` and `ttl` parameters are allowed only with `Retain`, and `keep > 0` requires `ttl`, because without `ttl` nothing is collected and `keep` has no effect. A `Retain` disk without `ttl` keeps all freed disks indefinitely; limit it with `ttl` if that isn't what you need.

### Pool limitations and specifics

Here are the limitations and non-obvious pool behaviors worth remembering during operation.

- Removing an entry from `virtualDiskTemplates` deletes its disks. For `Retain` disks, this destroys reusable data, so remove a template only when it's no longer needed.
- The pool maintains the number of replicas, not their health. An existing but unhealthy VM isn't recreated, a restart at the VM level brings it back. A `Stopped` replica is preserved rather than replaced, and only a fully deleted replica is recreated.
- `Retain` disks are shared between replicas. On a scale-up, a new replica can get a freed disk of another replica along with its data; there's no hard binding between a replica and a disk.
- A change to `virtualDiskTemplates[].spec` affects only new disks, except for `size`, which grows existing ones (shrinking isn't allowed). `dataSource`, `storageClassName`, and the rest don't apply to disks that already exist.
- Each replica has its own copy of every disk from `virtualDiskTemplates`. A shared read-only image, [VirtualImage](cr.html#virtualimage) or [ClusterVirtualImage](cr.html#clustervirtualimage), for example a single ISO, can be attached to all replicas by listing it in the `blockDeviceRefs` of the template, while a writable disk isn't shared between replicas.
- An edit to the `blockDeviceRefs` of the template (reordering, adding, or removing a shared image) applies to new replicas; live replicas keep their current devices until they're recreated (rotation or scale-up), as with other template changes that require a restart.
- Template changes that require a restart apply only after the replica restarts, according to [`.spec.disruptions.restartApprovalMode`](cr.html#virtualmachine-v1alpha2-spec-disruptions-restartapprovalmode) in the template.
- A new entry in `virtualDiskTemplates` creates a disk for the running replicas too and attaches it to them. If paravirtualization is disabled for the machine (`enableParavirtualization: false`), the disk is attached after a restart.

## GPU devices

{{< alert level="info" >}}
GPU device passthrough is an experimental feature available in commercial DP editions.
{{< /alert >}}

DP attaches physical GPU devices to virtual machines using DRA (Dynamic Resource Allocation). A device is requested by a reference to a `GPUClass` in the [`.spec.gpus`](cr.html#virtualmachine-v1alpha2-spec-gpus) block of the [VirtualMachine](cr.html#virtualmachine) resource.

An administrator prepares the `GPUClass` resources, so ask them which classes are available in the cluster.

To request a GPU device, add the [`.spec.gpus`](cr.html#virtualmachine-v1alpha2-spec-gpus) block to the machine specification:

```yaml
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachine
metadata:
  name: linux-vm
spec:
  # ... other VM settings ...
  gpus:
    - gpuClassName: nvidia-h100
```

In the `gpuClassName` parameter, specify the name of an existing `GPUClass` resource. To attach several devices, add more elements to the list, their order doesn't matter. A single machine takes no more than 16 devices.

A change to the [`.spec.gpus`](cr.html#virtualmachine-v1alpha2-spec-gpus) block applies only after the virtual machine restarts.

## USB devices

{{< alert level="warning">}}
USB device passthrough is available in commercial DP editions.
{{< /alert >}}

DP supports USB device passthrough to virtual machines (VMs) using DRA (Dynamic Resource Allocation). The physical device is connected to a cluster node, and the virtual machine works with it as if the device were plugged into the machine itself.

An administrator connects the device to a node and makes it available to your namespace. After that, a [USBDevice](cr.html#usbdevice) resource appears in the namespace, and you attach it to a virtual machine. If the device you need isn't in the list, contact the administrator.

The administrator takes care of the node and cluster version requirements, so they don't depend on you.

### Project devices (USBDevice)

[USBDevice](cr.html#usbdevice) is a namespaced resource that represents a USB device available for attaching to virtual machines in a given namespace. It appears automatically after an administrator assigns the device to the namespace.

An example of viewing the USB devices in a namespace:

```bash
d8 k get usbdevice -n my-project
```

Example output:

```console {.nowrap-default}
NAME              NODE     MANUFACTURER   PRODUCT       ATTACHED   AGE
logitech-webcam   node-2   Logitech       Webcam C920   False      10m
```

The resource keeps the vendor and product identifiers, the bus, the device number, the serial number, the speed, and the rest of the device details in the [`.status.attributes`](cr.html#usbdevice-v1alpha2-status-attributes) block.

#### USBDevice conditions

Two conditions in the [`.status.conditions`](cr.html#usbdevice-v1alpha2-status-conditions) block describe the device state.

The `Ready` condition shows whether the device is ready for use, and takes one of the following reasons:

- `Ready`: The device is ready for use.
- `NotReady`: The device exists but isn't ready.
- `NotFound`: The device is absent from the node.

The `Attached` condition shows whether the device is attached to a virtual machine:

- `AttachedToVirtualMachine`: The device is attached to a VM.
- `Available`: The device is free and can be attached.
- `DetachedForMigration`: The device is detached for the duration of a VM migration and is attached again on the target node.
- `NoFreeUSBIPPort`: The device is requested by a virtual machine, but the target node has no free USBIP ports left, so the condition has the `False` status.

### Attaching a USB device to a VM

A device is attached to and detached from a machine without stopping it. A USB device is automatically passed through over the network (USBIP) to the node where the machine runs, so you don't have to place the machine on the node with the device manually.

{{< alert level="warning" >}}
During a VM migration, the USB device briefly disconnects and reconnects on the new node at the moment the machine switches over. If the migration fails, the device stays on the old node.
{{< /alert >}}

{{< tabs name="usb-attach" >}}

{{% tab name="Using the CLI" %}}

Add the device to the [`.spec.usbDevices`](cr.html#virtualmachine-v1alpha2-spec-usbdevices) parameter of the [VirtualMachine](cr.html#virtualmachine) resource:

```bash
d8 k apply -f - <<EOF
apiVersion: virtualization.deckhouse.io/v1alpha2
kind: VirtualMachine
metadata:
  name: linux-vm
spec:
  # ... other VM settings ...
  usbDevices:
    - name: logitech-webcam
EOF
```

After the VM is created or updated, the USB device is attached to the specified virtual machine.

Infrastructure requirements, USBIP port limits, and device discovery on nodes are described in the [admin guide](./admin_guide.html#usb-devices).

{{% /tab %}}

{{% tab name="Using the web interface" %}}

1. Go to the **Projects** tab and select the project you need.
1. Go to **Virtualization** → **Virtual machines**.
1. Select the VM you need from the list and click its name.
1. On the **Configuration** tab, scroll down to the **USB devices** section and click **Add**.
1. In the **Attach USB device** window that opens, select the device in the **Select USB device** field and click **Add**.
1. Click the **Save** button that appears.

The USB devices available in the project are shown in **Virtualization** → **USB devices**: the resource name, status, manufacturer, product, serial number, node, bus, and device number.

{{% /tab %}}

{{< /tabs >}}

## PCI devices

{{< alert level="info" >}}
PCI device passthrough is available in commercial DP editions.
{{< /alert >}}

PCI device passthrough lets you use a physical device of a node in a virtual machine (VM), for example an industrial controller, a hardware security module, a capture card, or an FPGA. The device works in the guest operating system under its own driver, so install that driver in the guest system yourself.

Devices are granted to a project by the administrator, who also handles the requirements for the nodes and the cluster versions.

### Attaching a PCI device to a VM

The devices that the administrator has made available to your project appear in the namespace as [PCIDevice](cr.html#pcidevice) resources. To attach such a device to a machine, follow these steps.

1. Choose a device among the available ones:

   ```bash
   d8 k get pcidevice -n my-project
   ```

   Example output:

   ```console {.nowrap-default}
   NAME                                            NODE     ADDRESS        ATTACHED   AGE
   pci-4f2c0b1e8d9a3c5b7e1f0a2d4c6b8e0f1a3c5d7e    node-1   0000:3b:00.0   False      10m
   ```

   If the list is empty, contact the administrator so that they assign a device to your namespace.

1. Add the device to the [`.spec.pciDevices`](cr.html#virtualmachine-v1alpha2-spec-pcidevices) parameter of the [VirtualMachine](cr.html#virtualmachine) resource:

   ```bash
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualMachine
   metadata:
     name: linux-vm
   spec:
     # ... other VM settings ...
     pciDevices:
       - name: pci-4f2c0b1e8d9a3c5b7e1f0a2d4c6b8e0f1a3c5d7e
   EOF
   ```

   Devices are attached when the machine starts, so a change to this parameter requires its restart.

1. Make sure that the device is attached to the machine:

   ```bash
   d8 k get vm linux-vm -o jsonpath='{.status.pciDevices}'
   ```

   The `true` value in the `ready` field means that the device is available, and the `true` value in the `attached` field means that the device is attached to the running machine. Once the machine starts, the device appears in the guest system, for example in the `lspci` output.

To detach a device, remove it from the [`.spec.pciDevices`](cr.html#virtualmachine-v1alpha2-spec-pcidevices) parameter and restart the machine. Until then, the device stays occupied even if the machine is stopped, so you can't attach it to another one.

If the device is removed from the node, the machine doesn't start and stays in the `Pending` phase. In the [`.status.pciDevices`](cr.html#virtualmachine-v1alpha2-status-pcidevices) parameter, such a device stops being ready, but it stays with the machine as long as its specification lists it. DP doesn't stop a running machine in the meantime, including when the device becomes unavailable to the project.

### Limitations

When attaching PCI devices, consider the following limitations:

- A machine with a PCI device starts only on the node of that device and can't be moved by live migration, so it has to be stopped when the node is put into maintenance.
- All PCI devices of a machine have to be on the same node, otherwise the specification is rejected.
- A device is attached to one machine only. If another one already lists it, DP rejects your specification.
- A machine takes no more than eight PCI devices.
- A network card that's passed through works around the cluster network subsystem. It doesn't appear in the [`.spec.networks`](cr.html#virtualmachine-v1alpha2-spec-networks) parameter, and DP neither assigns nor tracks its IP and MAC addresses.
