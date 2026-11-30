# Lean desktop verification

Both desktop clients use the same Falky session, voice engine, screen capture, chat, preferences and platform integrations. The standalone lean package selects Iced 0.14 with tiny-skia and softbuffer. The classic package enables the original accelerated shell. A combined workspace build can unify Iced's features, so the lean executable explicitly selects tiny-skia at startup.

The lean window opens at 880 × 560 logical pixels. The room picker includes Settings. Chat uses a side pane when there is room for the participants and fills the content area at the minimum 320 × 420 window size. The operating system supplies the title bar.

## Renderer selection

Two release prototypes drew the same four labeled 104-pixel circles in a 1024 × 640 X11 window under Xvfb on Debian 13 x86-64. Mesa lavapipe supplied a software Vulkan device. Each of three fresh launches waited for the first drawn pixels, settled for two seconds, then sampled all threads for three seconds. The table reports medians. PSS apportions shared pages among processes.

| Iced renderer | Process PSS (KiB) | Anonymous PSS (KiB) | File PSS (KiB) | Shared PSS (KiB) | Peak RSS (KiB) | Driver library PSS (KiB) | Explicit Vulkan allocations (MiB) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| wgpu | 67,399 | 30,352 | 33,231 | 3,812 | 83,756 | 28,755 | 16 |
| tiny-skia | 10,263 | 2,740 | 6,243 | 1,280 | 13,056 | 0 | 0 |

Tiny-skia reduced prototype process PSS by 84.8%. Both prototypes recorded zero voluntary context switches in the settled intervals. Driver library PSS includes the Vulkan loader, lavapipe and LLVM. The explicit device allocations came from a separate Vulkan API trace. Hardware VRAM accounting was unavailable.

A Tk window with the same content used 9,966 KiB of process PSS and 3,035,200 bytes of X server pixmaps. Tiny-skia used shared-memory backing and reported zero XRes pixmap bytes. Keeping Iced lets the two clients share their input handling, platform services and widgets.

A separate font probe counted 445 system font files opened at startup. Restricting Fontconfig to Noto Sans regular, bold and emoji reduced median PSS by 972 KiB. The shipping client retains the system fallback fonts for multilingual chat.

## Render and media behavior

- A participant's speaking flag drives the outline. Microphone test mode continues to receive meter values. Silent and settled rooms have no scheduled shell redraw subscription.
- Share offers are selectable. Watching subscribes to coalesced frame notifications for the visible call and draws the latest decoded frame. Closing the viewer removes that subscription. Hiding the app drops its window and backing surface. The tray and voice session keep running.
- The lean shell uses the system sans-serif family and cached icon handles. It loads no bundled Falky fonts. Iced still initializes the platform font database to support fallback glyphs.
- Timer counts refer to scheduled UI work. Audio callbacks, transport keepalives and desktop services have independent wakeups. The Linux sampler records CPU scheduling and process memory separately.

## Reproduction

Run these commands from `desktop/` on a machine with the native dependencies in the [desktop build instructions](../README.md).

    python3 scoreboard/check_lean_backend.py
    python3 scoreboard/compare.py build .perf/compare-bin
    python3 scoreboard/compare.py capture .perf/compare-bin .perf/compare-results --count 3 --signin

The comparison saves PNGs from the real widgets, per-scene logs and a JSON report. Each signed-in scene uses synthetic Falky state and a real renderer. The native sign-in tier launches the release executable and samples its process through procfs. For an interactive session, use `python3 scoreboard/compare.py observe PID hidden-in-voice` after hiding its window. The DRM metric is unavailable on Linux hosts without DRM accounting.
