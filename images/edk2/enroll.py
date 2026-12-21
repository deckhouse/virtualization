# Copyright 2026 Flant JSC
# SPDX-License-Identifier: Apache-2.0

"""Populate the empty OVMF template with Microsoft and Red Soft trust anchors."""

import base64
import hashlib
import struct
import sys
from pathlib import Path
from uuid import UUID

GLOBAL = UUID("8be4df61-93ca-11d2-aa0d-00e098032b8c")
DATABASE = UUID("d719b2cb-3d3a-4596-a3bc-dad00e67656f")
X509 = UUID("a5c059a1-94e4-4aa7-87b5-ab155c2bf072")
MICROSOFT = UUID("77fa9abd-0359-4d32-bd60-28f4e78f784b")
# UUIDv5 of red-soft.ru in the DNS namespace identifies the signature owner.
RED_SOFT = UUID("b73c2c00-64e2-54ff-9a0a-2a2d32482836")
EMPTY_TEMPLATE_SHA256 = "5d2ac383371b408398accee7ec27c8c09ea5b74a0de0ceea6513388b15be5d1e"
SECURE_BOOT_TEMPLATE_SHA256 = "9030981c8d131d85acf27388104969962356e62cd04f65efb516831081751e40"


def certificates(directory, *names, owner=MICROSOFT):
    result = bytearray()
    for name in names:
        pem = (directory / (name + ".pem")).read_text()
        body = pem.split("-----BEGIN CERTIFICATE-----", 1)[1].split("-----END CERTIFICATE-----")[0]
        signature = owner.bytes_le + base64.b64decode("".join(body.split()), validate=True)
        # One EFI_SIGNATURE_LIST per certificate because their sizes differ.
        result += X509.bytes_le + struct.pack("<III", 28 + len(signature), 0, len(signature))
        result += signature
    return result


def variable(name, vendor, data, timestamp=None):
    key = (name + "\0").encode("utf-16-le")
    # EDK2 AUTHENTICATED_VARIABLE_HEADER. Only the key databases use
    # time-based authenticated writes and are visible at runtime.
    attributes = 0x27 if timestamp else 0x03
    header = struct.pack("<HBxIQ16sIII16s", 0x55AA, 0x3F, attributes, 0,
                         timestamp or bytes(16), 0, len(key), len(data), vendor.bytes_le)
    record = header + key + data
    return record + b"\xff" * (-len(record) % 4)


def efi_time(*fields):
    return struct.pack("<H5B9x", *fields)


def enroll(directory, update, template):
    # The pinned 4 MiB OVMF layout has a 72-byte volume header and a
    # 28-byte variable store header. Never overwrite an existing store.
    if hashlib.sha256(template).hexdigest() != EMPTY_TEMPLATE_SHA256:
        raise ValueError("unexpected OVMF template, check the variable store layout")

    # Skip EFI_TIME and WIN_CERTIFICATE_UEFI_GUID in EFI_VARIABLE_AUTHENTICATION_2.
    auth_size = struct.unpack_from("<I", update, 16)[0]
    dbx = update[16 + auth_size:]
    # Match virt-firmware v26.12 --enroll-microsoft --secure-boot. Each
    # database timestamp is the latest notBefore among its certificates.
    records = b"".join([
        variable("CustomMode", UUID("c076ec0c-7028-4399-a072-71ee5c448b9f"), b"\0"),
        variable("KEK", GLOBAL, certificates(directory, "ms-kek-2011", "ms-kek-2023"),
                 efi_time(2023, 3, 2, 20, 21, 35)),
        variable("PK", GLOBAL, certificates(directory, "ms-oem-pk-2023"),
                 efi_time(2023, 9, 21, 20, 28, 26)),
        variable("SecureBootEnable", UUID("f0a30bc7-af08-4556-99c4-001009c93a44"), b"\1"),
        variable("db", DATABASE, certificates(directory, "windows-2011", "windows-2023",
                                              "ms-uefi-2011", "ms-uefi-2023", "ms-uefi-rom-2023")
                 + certificates(directory, "red-soft-ca", owner=RED_SOFT),
                 efi_time(2023, 10, 26, 19, 2, 20)),
        variable("dbx", DATABASE, dbx, update[:16]),
    ])
    result = template[:100] + records + template[100 + len(records):]
    # Compare every byte with the independently generated reference before publishing.
    if hashlib.sha256(result).hexdigest() != SECURE_BOOT_TEMPLATE_SHA256:
        raise ValueError("Secure Boot template differs from the virt-firmware reference")
    return result


if __name__ == "__main__":
    certs, dbx_file, source, target = map(Path, sys.argv[1:])
    target.write_bytes(enroll(certs, dbx_file.read_bytes(), source.read_bytes()))
