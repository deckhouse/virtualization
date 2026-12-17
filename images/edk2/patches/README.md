# Patches

This directory contains downstream patches applied to the EDK2 source during the image build.
Patch files are applied in lexicographical order.

## 001-debug-device-no-bootable-device-message.patch

If OVMF cannot find a bootable device, or the firmware drops into the EFI shell,
output `No bootable device.` to the debug port at address `0x403`.

This patch is intended to be used together with the QEMU patch that watches the
debug console and emits a `NO_BOOTABLE_DEVICE` QMP event.

## 002-shell-no-bootable-message-only-without-startup-options.patch

Limits the EFI shell debug marker emission to fallback shell startups only.

Why this patch is kept:

- Some operating systems legitimately launch EFI shell with startup parameters.
- Emitting `No bootable device.` unconditionally from shell entry causes false
  `NO_BOOTABLE_DEVICE` detections in QEMU.

Effect:

- The marker is emitted only when shell is started without a target file and
  without `NoConsoleIn` or `Exit` options.
- Real "no bootable device" firmware fallback remains detectable, while normal
  parameterized shell boot flows are not treated as failures.

## 003-tdx-stack-memory.patch

For Intel TDX guests with multiple virtual CPUs, OVMF must accept memory
for the application processor stacks before it calculates their addresses.
The release build omits the assertion that checks for a suitable region.

Return an error if no region is large enough or if memory acceptance fails.
Only pass the end address to the next phase after successful acceptance.

## 004-sev-initialization.patch

For SEV-SNP, use the existing termination handler if the page state is
neither shared nor private. This prevents a release build from sending an
undefined page operation to the hypervisor.

## 006-tdx-mmio.patch

Return EFI_UNSUPPORTED immediately for an unknown TDX MMIO opcode.
Only decoded instructions have a read or write direction.

## 007-sev-apic-ids.patch

For AMD SEV-SNP, read the initialization flag once when starting all
application processors. Use the same flag to select the processor count
and the APIC ID source. This keeps the first boot path consistent across
calls that create processor save areas.

## 008-mp-handoff.patch

Initialize the block index and pointer before the processor loop in PEI.
The first iteration always creates a hand-off block at index zero. GCC
can still report both values as uninitialized at the first access.
Keep the block size and the processor order unchanged.

## 010-nvme-clear-status.patch

Return EFI_INVALID_PARAMETER if PassCount is zero. In that case the NVMe
media clear loop makes no write requests. Otherwise, return the status of
the last write.

## 012-sev-snp-boot-table.patch

If the driver cannot allocate the SEV-SNP table, it calls CpuDeadLoop().
A debugger can skip this loop. Return the allocation error in that case
to prevent the driver from installing an uninitialized table pointer.

## 016-qemu-command-line.patch

Initialize the x86 kernel command line pointer to NULL, as the generic
loader does. The x86 loader can format options for shim or initrd even
when QEMU supplies no kernel command line.
