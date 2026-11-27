# Integration tests

## Prerequisites

### Utilities

Some utilities should be installed to run e2e tests:

- task (https://taskfile.dev)
- kubectl (https://kubernetes.io/docs/tasks/tools/#kubectl)
- d8 (https://github.com/deckhouse/deckhouse-cli/releases)
- ginkgo
  - Download from https://github.com/onsi/ginkgo
  - Or just run `go install github.com/onsi/ginkgo/v2/ginkgo@$(go list -f '{{.Version}}' -m github.com/onsi/ginkgo/v2)`

### Deckhouse cluster

Integration tests require a running Deckhouse cluster with the virtualization module installed.

### Permissions

When adding a new set of integration tests, ensure that the test user has the necessary RBAC permissions to access and manipulate the required resources. The test user should have permissions to:

- Create, read, update and delete test resources
- Access cluster-wide resources if needed
- Execute commands in pods
- Access node resources if required by the tests

Add appropriate ClusterRole/Role and ClusterRoleBinding/RoleBinding resources to grant the required permissions.

You can check the permissions for the corresponding service account using `kubectl auth can-i` commands, for example:

```
kubectl auth can-i --as=virt-e2e-sa ...
```

### Default Storage Class

Default storage class should be set in the cluster. You can set a default storage class in the `global` module config:

```bash
$ kubectl get moduleconfigs.deckhouse.io global --output yaml | yq .spec
```
```yaml
settings:
  defaultClusterStorageClass: replicated-storage-class
```

Additionally, the storage class in the tests can be defined by the environment variable `STORAGE_CLASS_NAME`:
```bash
STORAGE_CLASS_NAME=replicated-storage-class task run
```

The override applies to the whole run: every VirtualDisk (and every PVC-backed
VirtualImage) built through `internal/object` is pinned to `STORAGE_CLASS_NAME` unless the
test picks a StorageClass itself. Without the variable no StorageClass is written to the
spec, so the cluster default StorageClass applies.

The StorageClass (`STORAGE_CLASS_NAME` or the cluster default) may use any volume binding
mode. When the cluster has no default StorageClass, set `STORAGE_CLASS_NAME` explicitly.

`LOCAL_STORAGE_CLASS_NAME` names a second, node-local StorageClass. Only the module upgrade
suite requires it (see below); the regular suite ignores it.

Note: `task run VAR=value` style passes variables to the Taskfile templates only, not to the
environment of the test process. Environment variables consumed by the tests themselves
(`STORAGE_CLASS_NAME` aside, which the Taskfile forwards, e.g. `*_PRECHECK=no` switches)
must be passed as real environment variables: `DEFAULT_STORAGE_CLASS_PRECHECK=no task run ...`.

### E2E configuration

Temp directories, prefixes, images and ssh settings can be set in the
YAML configuration file.
Path to custom file can be set with the `E2E_CONFIG` environment variable.
Default config file is `default_config.yaml` in `test/e2e` directory.

You can override config field with environment variables. Use E2E_ prefix and join uppercased fields with _ (underscore).

For example, to override curl image, set `E2E_HELPERIMAGES_CURLIMAGE` environment variable.

### Cluster connection settings

Connection settings priority from highest to lowest:

- Token and endpoint in E2E_CLUSTERTRANSPORT_TOKEN and E2E_CLUSTERTRANSPORT_ENDPOINT envs.
- Token and endpoint in clusterTransport field in e2e config file.
- A path to kubeconfig file in clusterTransport.kubeConfig field in e2e config file.
- A path to kubeconfig file in KUBECONFIG env.
- A path to kubeconfig file in `~/.kube/config`.


## Run tests from developer machine

Setup cluster connection in "$HOME/.kube/config" or by [switch](https://github.com/danielfoehrKn/kubeswitch)ing the `KUBECONFIG` env and run tests:

```bash
task run
```

Tests run in parallel by default (`--procs=24`, override with the `PROCS` env variable, timeout 1h).
To run them sequentially (timeout 3h):

```bash
SEQUENTIAL=true task run
```

`task runp` is deprecated and is just an alias for `task run`.

### Test a module build

`task run` without `TAG` tests the module that is on the cluster now and does not change it.
To test a build of the module, give its image tag:

```bash
crane auth login dev-registry.deckhouse.io
task run TAG=mr123
```

The cluster must get the module through the `virtualization` ModulePullOverride. `task run TAG=...` runs three steps:

1. `task prepare TAG=...` freezes every ModulePullOverride of the cluster (`scanInterval: 24h`), puts the build on
   the cluster and waits until the cluster is stable. A new build of any module does not replace it during the run.
2. The tests.
3. `task restore` removes the `scanInterval` of every ModulePullOverride: they follow their tags again with the
   default interval of 15 seconds. It runs also when the tests fail. The module stays on the tested build.

If a run is interrupted, run `task restore`, or start the next run: `prepare` removes the freeze first.
A freeze that nobody removed ends by itself after 24 hours. `task restore TAG=main` also puts the module back on `main`.

### Debugging options

- Use the FOCUS environment variable to run a specific test.
- Set `POST_CLEANUP=never` to disable cleanup after tests (takes precedence over `postCleanupMode` in config).
- Set LABELS to run tests with specific label(https://onsi.github.io/ginkgo/#spec-labels).
- Manage timeouts for e2e tests using env variables `E2E_SHORT_TIMEOUT`, `E2E_MIDDLE_TIMEOUT`, `E2E_LONG_TIMEOUT` and `E2E_MAX_TIMEOUT`.

For example, to run only one test and leave all created resources in the cluster, use the following command:
```bash
FOCUS="VirtualMachineConnectivity" POST_CLEANUP=never task run
```

### Run on a Community Edition cluster

Specs that rely on Enterprise Edition features are labelled `EE`. Exclude them on a CE cluster:

```bash
LABELS='!EE' task run
```

In sequential mode `LABELS` replaces the default `!Slow` filter, so add it back explicitly:

```bash
HOTPLUG_MEMORY_LIVE_MIGRATION_PRECHECK=no SEQUENTIAL=true LABELS='!EE && !Slow' task run
```

The prechecks of the excluded specs are skipped as well. The exception is the precheck selection, which does not
parse `&&` expressions, so with the filter above it still runs the precheck of the pending `HotplugMemory`
live-migration spec. That precheck fails on CE, so skip it with `HOTPLUG_MEMORY_LIVE_MIGRATION_PRECHECK=no`.

### PostCleanUp option

`POST_CLEANUP` defines an environment variable used to explicitly request the deletion of created/used resources.

Valid values:
- `always` or "" (empty) - perform cleanup after tests (default)
- `never` - skip cleanup after tests
- `no-on-failure` - perform cleanup only when the spec passes (skip cleanup on failure, preserving resources for investigation)

You can also control cleanup behavior via the `postCleanupMode` field in `default_config.yaml`:
```yaml
postCleanupMode: always  # default: cleanup enabled
```

The `POST_CLEANUP` environment variable takes precedence over the YAML config.

For example, run a test in no-cleanup mode:
```bash
POST_CLEANUP=never task run
```

## Module upgrade tests

`test/e2e/release` checks that running virtual machines survive an upgrade of the
virtualization module. The suite is run twice, around an upgrade that something else
performs (the release bot, a CI job, a human):

```bash
# on the version being upgraded from: creates the virtual machines and checks them
UPGRADE_PHASE=pre-upgrade STORAGE_CLASS_NAME=nested-thin-r1 LOCAL_STORAGE_CLASS_NAME=nested-local-thin task run:upgrade

# ... upgrade the module and wait for the migrations it triggers ...

# on the new version: finds the same virtual machines and checks that the upgrade did not disturb them
UPGRADE_PHASE=post-upgrade STORAGE_CLASS_NAME=nested-thin-r1 LOCAL_STORAGE_CLASS_NAME=nested-local-thin task run:upgrade
```

- `STORAGE_CLASS_NAME` is the replicated (migratable) StorageClass for the root disks and most
  data disks, `LOCAL_STORAGE_CLASS_NAME` the node-local one for the rest. Both are required.
- `UPGRADE_MIGRATES_VMS=false` tells the post-upgrade phase that the upgrade ships the same
  virt-handler and virt-launcher and never migrates a virtual machine; the checks that need a
  migration are then skipped.
- The virtual machines live in the `v12n-e2e-upgrade` Project between the phases; the
  pre-upgrade phase recreates it. `task cleanup` removes it like any other e2e namespace.
- The suite is built with the `upgrade` build tag (`release_test.go`) and never runs as part of
  `task run`.

### Working with `Virtualization-controller` errors

When the Ginkgo tests suite is running, it also runs the Virtualization-controller log stream. If you see an error in the STDOUT, it is not an error of the Ginkgo contexts. You can ignore this error by adding an ignore-pattern to the configuration file (default_config.yaml). But remember that the Virtualization-controller should work without errors while the tests suite is running. If your changes may be causing errors, check the code.

Example:
```yaml
logFilter:
  - "failed to sync virtual disk data source objectref" # "err": "failed to sync virtual disk data source objectref: admission webhook \"datavolume-validate.cdi.kubevirt.io\" denied the request:  Destination PVC winwin/vd-win2022-8a136ef9-32d9-4ae3-a27f-e42e15c15f47 already exists"
  - "failed to detach: intvirtvm not found to unplug" # "err": "failed to detach: intvirtvm not found to unplug"
```
