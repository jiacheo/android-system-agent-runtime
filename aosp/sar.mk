# System Agent Runtime product configuration. Inherit from a device product:
#   $(call inherit-product, vendor/sar/aosp/sar.mk)
# Not built in this repository's CI (AOSP needs a Linux x86_64 host); the acceptance emulator image is produced by
# image/build-image.sh, which installs exactly these components.

PRODUCT_PACKAGES += \
    sard \
    sar-exec \
    SarSystem \
    sar_base_release

# SELinux: daemon domain, socket, data and the kernel loop worker's access to environment volumes.
SYSTEM_EXT_PRIVATE_SEPOLICY_DIRS += vendor/sar/aosp/sepolicy

# The base userland is a dedicated read-only logical partition in super, flashed from sar-base.img.
# Size it from `du` of the built image plus headroom (the emulator build is about 2.0 GB).
BOARD_SAR_BASEIMAGE_PARTITION_SIZE := 2684354560
BOARD_SUPER_PARTITION_GROUPS += sar_group
BOARD_SAR_GROUP_PARTITION_LIST := sar_base
BOARD_SAR_GROUP_SIZE := 2700000000
# The flashing step for sar_base is device specific (an extra image in the update package); sard mounts
# /dev/block/by-name/sar_base or /dev/block/mapper/sar_base (a logical partition, as declared here) read-only by
# label at boot, so no fstab entry is needed.

# Kernel: PID and user namespaces strengthen isolation (process listing, signals) and enable the browser's
# namespace sandbox. The stock GKI emulator kernel lacks both. The runtime does not create PID or user namespaces
# for environments yet; with user namespaces in the kernel, Chromium uses its own namespace sandbox.
# See kernel/sar.config.

# Defaults (persist.* so OEMs and the support matrix can tune them without a rebuild)
PRODUCT_SYSTEM_EXT_PROPERTIES += \
    persist.sar.env_size_mb=8192 \
    persist.sar.env_memory_mb=3072 \
    persist.sar.max_envs=8
