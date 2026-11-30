import tempfile
import unittest
from pathlib import Path

import compare


class GraphicsMemoryTests(unittest.TestCase):
    def test_counts_one_resident_allocation_per_drm_client(self):
        with tempfile.TemporaryDirectory() as root:
            proc = Path(root)
            info = proc / "fdinfo"
            info.mkdir()
            for filename, client, region in (("0", 2, 4), ("4", 2, 4), ("5", 3, 8)):
                (info / filename).write_text(
                    f"drm-driver: amdgpu\ndrm-pdev: 0000:01:00.0\ndrm-client-id: {client}\n"
                    f"drm-resident-vram: {region} KiB\ndrm-memory-vram: 64 KiB\n"
                )
            self.assertEqual(compare.drm_memory(proc), {"resident-vram": 12 * 1024})

    def test_missing_residency_is_unknown_even_if_total_allocations_are_available(self):
        with tempfile.TemporaryDirectory() as root:
            proc = Path(root)
            info = proc / "fdinfo"
            info.mkdir()
            self.assertIsNone(compare.drm_memory(proc))
            (info / "0").write_text("drm-driver: mock\ndrm-client-id: 1\ndrm-memory-gtt: 64 KiB\n")
            self.assertIsNone(compare.drm_memory(proc))

    def test_vulkan_peak_and_live_after_release(self):
        trace = compare.VulkanAllocations()
        for device, size in ((1, 512), (2, 256)):
            for line in ("vkAllocateMemory(...) returns VkResult VK_SUCCESS (0):",
                         f"device: VkDevice = 0x{device}", f"allocationSize: VkDeviceSize = {size}",
                         "pMemory: VkDeviceMemory* = 0xa"):
                trace.consume(line)
        for line in ("vkFreeMemory(...)", "device: VkDevice = 0x1", "memory: VkDeviceMemory = 0xa",
                     "vkAllocateMemory(...) returns VkResult VK_ERROR_OUT_OF_DEVICE_MEMORY:",
                     "allocationSize: VkDeviceSize = 4096", "pMemory: VkDeviceMemory* = 0x0"):
            trace.consume(line)
        self.assertEqual(trace.sample(), {"vk_allocations": 2, "vk_live_bytes": 256, "vk_peak_bytes": 768})

    def test_driver_mapping_pss_excludes_anonymous_buffers(self):
        with tempfile.TemporaryDirectory() as root:
            proc = Path(root)
            (proc / "smaps").write_text(
                "0010-0020 r-xp 00 fd:00 20 /usr/lib/libvulkan.so.1\nPss: 16 kB\n"
                "0020-0030 rw-p 00 fd:00 20 /usr/lib/libvulkan.so.1\nPss: 2 kB\n"
                "0030-0040 rw-p 00 00:00 00\nPss: 64 kB\n"
            )
            self.assertEqual(compare.driver_mapping_pss(proc), {"libvulkan.so.1": 18 * 1024})


if __name__ == "__main__":
    unittest.main()
