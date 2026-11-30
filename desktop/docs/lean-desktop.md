# Lean desktop verification

Both desktop clients use the same Falky session, voice engine, screen capture, chat, preferences and platform integrations. The standalone lean package selects Iced 0.14 with tiny-skia and softbuffer. The classic package enables the original accelerated shell. A combined workspace build can unify Iced's features, so the lean executable explicitly selects tiny-skia at startup.

The lean window opens at 880 × 560 logical pixels. The room picker includes Settings. Chat uses a side pane when there is room for the participants and fills the content area at the minimum 320 × 420 window size. The operating system supplies the title bar.

The following measurements cover the original tiny-skia release and its CPU share viewer. The current client can also open a native OpenGL surface while watching a share. [OpenGL and CPU share measurements](share-viewer.md)

## The client in a live voice room

The original release at `0adfcfe` and the standalone lean release signed into the same local Falky server on Linux x86-64. Each opened a 900 × 600 X11 window, joined voice, hid to a StatusNotifier tray and restored the same call five times. Each cell shows the live process PSS in MiB. Shared library PSS can change as other processes start and stop mapping the same files.

| Live state | Classic | Classic with simplified orbs | Lean |
| --- | ---: | ---: | ---: |
| Signed in, outside voice | 83.8 | 101.5 | 30.4 |
| In voice, window visible | 110.5 | 124.1 | 43.4 |
| In voice, window hidden | 112.6 | 124.1 | 41.9 |
| Restored after five cycles | 130.4 | 124.2 | 44.2 |

The lean process used 60.7% less PSS in the visible call than classic and 65.0% less than classic with simplified orbs. Its shared-memory PSS fell from 1.03 MiB to zero on hide. Classic retained 27.0 MiB of shared-memory PSS. All three clients stayed in voice. Earlier lean builds measured 42.6–42.7 MiB visible and 41.1 MiB hidden. The lean client also restored its window after the tray host disappeared, in 0.27 seconds in both the signaled and fallback checks. The raw samples include PSS by region, peak RSS, driver mappings, scheduling counters and each hide cycle. [Native measurements](lean/native-tray.json)

## Measured release scenes

Three fresh processes per scene rendered the same fixture state with the selected renderer. Separate instrumented runs counted successful Vulkan device allocations. In the six-participant speaking scene, classic used 125.93 MiB PSS, simplified orbs used 121.71 MiB and lean used 19.27 MiB. The two classic modes each held 78.09 MiB of Vulkan allocations. Lean recorded zero across all scenes.

After 50 screen-share open/close cycles, the lean heap was 0.02 MiB above its initial value. Process PSS was 10.03 MiB above its initial value at both cycle 5 and cycle 50. Cached allocator and renderer pages can remain resident after the decoded frame and converted image are dropped. Chat retained 0.15 MiB on the Rust heap after 50 closes. The settled room, silent voice, speaking stage and chat installed zero lean shell subscriptions. Watching a share installed one event subscription and scheduled zero animation ticks.

At native sign-in the median lean process used 21.81 MiB PSS, compared with 100.17 MiB for classic and 100.45 MiB with simplified orbs. The lean process recorded zero voluntary context switches per second during those intervals. The host kernel did not expose per-thread wakeup counts or a hardware VRAM counter. Audio, transport and desktop services can wake the full application independently of the renderer. [Scene, cycle and sign-in tables](lean/summary.md) · [Individual samples and binary checksums](lean/measurements.json)

## Release screenshots

The normal-size captures use a 768 × 483 logical content area with native window decorations excluded. There are captures at 320 × 420 and 1024 × 640, plus two at 2× scale for inspecting text and the speaking outline. The room selector, attachment, QR approval, light-theme voice settings, Ukrainian chat, participant volume and leave confirmation are included. [All screenshots](lean/screenshots/)

| Voice room | Room with chat |
| --- | --- |
| ![Four participants in Studio](lean/screenshots/voice-768x483.png) | ![Studio with chat open](lean/screenshots/chat-768x483.png) |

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
- Share offers are selectable. Watching subscribes to coalesced frame notifications for the visible call and draws the latest decoded frame. Closing the viewer removes that subscription. Opening an opaque dialog or letting narrow chat cover the entire stage pauses the video until the stage is visible again. Hiding the app drops its window and backing surface. The tray and voice session keep running.
- The lean shell uses the system sans-serif family and cached icon handles. It loads no bundled Falky fonts. Iced still initializes the platform font database to support fallback glyphs.
- Timer counts refer to scheduled UI work. Audio callbacks, transport keepalives and desktop services have independent wakeups. The Linux sampler records CPU scheduling and process memory separately.

## Functional verification

The Linux release connected to a disposable Falky server and LiveKit room over loopback. The real-client tests exercised the following flows.

- A QR was decoded from the native window and approved from a signed-in account. Room occupancy updated as the client joined voice. The release restored the same account on restart through the Linux credential store.
- A second participant published a screen share from the web client. The native stage displayed the offer, showed decoded frames after selection, and returned to the roster on close. The native client then published an 800 × 600 virtual Wayland display through the desktop portal and PipeWire. An independent web client decoded two successive colors from that display. Stopping the share returned the native client to the voice controls. [Web participant receiving the release client’s share](lean/live-screen-share.png)
- Mute and deafen changed their controls and participant status. Participant volume and leave confirmation opened from the stage. Pressing and releasing Space in the app and Ctrl+Shift+F9 with another window focused changed the local microphone state.
- Chat accepted a native file chooser selection, a clipboard image and a file dragged from a GTK drag source. The server transcript confirmed all three uploads. The pasted image opened in the lightbox. A saved text attachment matched the uploaded bytes. An enabled message notification opened the originating room from the desktop notification service. Changing the theme and language in Settings produced the light Ukrainian room layout and persisted both choices.
- The QR decoded at each of the three capture sizes. The standalone Linux release passed 83 regular desktop tests. The combined workspace passed 97 desktop tests and 78 core tests, including explicit share selection, visible-frame retention, bounded attachment reads, the Send icon and releasing a lost push-to-talk contact.

The Linux checks used virtual display and audio devices. Physical microphone and speaker quality, hardware VRAM, and interactive macOS and Windows screen capture remain unmeasured.

## Reproduction

Run these commands from `desktop/` on a machine with the native dependencies in the [desktop build instructions](../README.md).

    python3 scoreboard/check_lean_backend.py
    python3 scoreboard/compare.py build .perf/compare-bin
    python3 scoreboard/compare.py capture .perf/compare-bin .perf/compare-results --count 3 --signin

The comparison saves PNGs from the real widgets, per-scene logs and a JSON report. Each signed-in scene uses synthetic Falky state and a real renderer. The native sign-in tier launches the release executable and samples its process through procfs. For an interactive session, use `python3 scoreboard/compare.py observe PID hidden-in-voice` after hiding its window. The DRM metric is unavailable on Linux hosts without DRM accounting.

Add `--vulkan-allocations` to `capture` on a machine with the Vulkan SDK’s `VK_LAYER_LUNARG_api_dump` installed to record explicit device allocations in a separate run. The process-memory samples use the uninstrumented renderer. Use the same Vulkan adapter and driver across classic runs. The lean client requires neither for rendering.

To repeat the tray observations, run each release executable in turn, use the same window size, approve sign-in, and call `python3 scoreboard/compare.py observe PID SCENE --seconds 3` at each row of the live-state table. Close the window while joined to voice, check occupancy from a second client, and restore from the tray. Repeat five times. Use a fresh process for each client. Enable **Simplified orbs** in classic Settings for the middle column.
