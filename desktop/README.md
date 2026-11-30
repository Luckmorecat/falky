# Falky desktop

Falky is a native Rust client for an existing Falky server. Enter the server origin, then approve the displayed QR request from an already signed-in Falky account. The app remembers one origin. Use a reachable HTTPS origin for approval from a different device. Plain HTTP is available for local development at localhost and 127.0.0.1.

## Build and run

Install the current stable Rust toolchain with Cargo. The locked workspace was verified with Rust 1.100.0 on Linux x86-64. The workspace and its Linux dependency metadata declare Rust 1.90 or later.

- **Linux** needs Clang 21 or newer, the corresponding libclang, pkg-config, and the GLib, ALSA, D-Bus, Wayland, X11, Xext, XCB, XKB, and PipeWire development libraries. Ubuntu 24.04 package names and the Clang setup appear in the [desktop workflow](../.github/workflows/desktop.yml). Enable a Secret Service provider such as GNOME Keyring to retain sign-in across restarts. A StatusNotifier host supplies the tray. A notification daemon and, on Wayland, a GlobalShortcuts portal supply the corresponding system features.
- **macOS** needs Xcode command line tools. Global push-to-talk needs the app's Accessibility permission.
- **Windows** needs a Rust MSVC toolchain and the Visual Studio C++ Build Tools with a Windows SDK.

Run these commands from the repository root. Select the installed Clang compiler on Linux as shown in the workflow.

    cd desktop
    cargo +stable build --locked --workspace
    cargo +stable run --locked -p falky-desktop

For normal use or when measuring memory footprint, run the optimized build from `desktop/` with `cargo +stable run --release --locked -p falky-desktop`. Record the Cargo profile when comparing measurements.

### Lean desktop client

Build the standalone lean client from `desktop/`:

    cargo +stable run --release --locked -p falky-desktop-lean

The lean client uses Iced's tiny-skia renderer and the same account, preferences, chat history, voice engine and screen capture implementations as the classic client. Use the room picker at the top left to change rooms or open Settings. Select a participant's initial to adjust their volume. Open Chat from the bottom bar to read or reply alongside the call. At narrow widths, chat fills the content area.

Select **Sharing screen** beneath a participant to watch. The room and chat stay on tiny-skia. A watched share uses an inline OpenGL 3.2 surface when a hardware driver is available. Closing the viewer releases the surface, context, textures and decoded frame. The CPU viewer takes over if OpenGL is unavailable. To select a backend explicitly, see the [screen-share renderer comparison](docs/share-viewer.md). With a tray available, hiding the lean client closes its native window while retaining the call. Restoring from the tray creates a new window.

To check the standalone renderer dependencies and reproduce the release comparison, run:

    python3 scoreboard/check_lean_backend.py
    python3 scoreboard/compare.py build .perf/compare-bin
    python3 scoreboard/compare.py capture .perf/compare-bin .perf/compare-results --signin

The `--signin` process measurement uses Xvfb, xwininfo and ImageMagick on Linux. Omit it to collect the headless scenes on other platforms. The results directory must be new. See the [lean desktop measurements](docs/lean-desktop.md) for the render path, test conditions and measured limits.

When global push-to-talk is available, use Ctrl+Shift+F9 or the binding reported by the Wayland compositor. The editable in-app binding is Space by default. The dock mic button can also be held while push-to-talk is enabled. While in voice, closing the window hides it if the tray is available. Use the tray to restore the window or quit.

Use `/` or Enter to open and focus chat and the left and right arrow keys to navigate rooms. These shortcuts apply when an editor or dialog does not hold keyboard focus.

Falky remembers your selected microphone and speakers by device ID. If a selection becomes unavailable, reconnect the device, choose another one, or choose System default to use the device selected by the OS.

## Screen sharing

Use **Share screen** in the voice dock to choose a window or display in the system picker. Falky keeps sharing while you browse another room or hide to the tray. Use **Stop sharing** in the dock or tray to end the capture.

- **Linux** needs PipeWire and an XDG Desktop Portal backend that supports ScreenCast for your desktop session and offers mappable shared-memory video buffers. Outgoing shares are video only.
- **macOS** supports showing a screen and sharing sound on macOS 14 and later. Grant Falky Screen Recording permission when prompted.
- **Windows** supports showing a screen on Windows 10 version 1903 and later. Sharing with sound requires build 20348 or later and includes audio from all other apps, even when sharing a single window.

Watching screen shares with sound works on all three platforms. The video pauses when you hide Falky or view another room. Screen audio continues according to your share volume and deafen settings.

## Checks

    cd desktop
    cargo +stable fmt --all -- --check
    cargo +stable check --workspace --all-targets --locked
    cargo +stable test --workspace --locked
    cargo +stable clippy --workspace --all-targets --locked -- -D warnings

See [Phase 1 verification](docs/phase1-verification.md) for runtime evidence and platform limits.

## Release scoreboard

From `desktop/`, run the ignored scoreboard tests on a host with a headless wgpu adapter.

    cargo +stable test --release --workspace --locked scoreboard_ -- --ignored --test-threads=1 --nocapture

Set `FALKY_PERF_GOLDENS` to an existing directory to save scene screenshots. The
tests print the renderer name, screenshot and hot-path hashes, and metric values.
Scene timers cover view construction, widget tree reconciliation and layout, and
draw recording. The total sums these three phases. Allocation counts cover
Rust allocations and reallocations on the measured thread. GPU counts cover
Falky's render passes, queue submissions, and texture uploads per rendered frame.

Use the runner to save release binaries and collect five adjacent A/B pairs. Point
both inputs at the same directory for an A/A noise-floor run.

    python3 scoreboard/run.py build .perf/bin/A
    python3 scoreboard/run.py run .perf/bin/A .perf/bin/A .perf/noise

On Linux, add `--process` to measure sign-in with Xvfb, xwininfo, ImageMagick
and procfs. Use the same options for both sides of a comparison.

The runner captures each scene's memory in a fresh process. Its Rust allocator
tracks live requested bytes across threads, including successful reallocations.
Scene retained bytes are sampled at frame 100. The 1,000-frame recording pass
submits and reads back frames 1, 100, and 1,000. Growth is the change between the
last two checkpoints divided by 900, and residue is measured after dropping the
scene and drawing an empty frame with the same renderer. Hot paths report the
highest per-operation peak and median residue. Standalone hot paths drop the
return value before sampling residue. Phase samples retain outputs used by the
next phase.
The image cache reports its retained bytes and its own accounting at capacity.

Cycle fixtures use application update messages and supply deterministic replies
for network or clipboard work. The voice and watch cycles cover desktop state
using synthetic voice snapshots, and the resolution cycle supplies decoded
frames to the renderer. The runner reports residue at five and fifty cycles
and the growth over cycles 1–5 and 5–50.

Linux scene processes report anonymous PSS and peak RSS from procfs. The sign-in
tier additionally reports file and shared-memory PSS and thread count. Compare
times between binaries built with the same allocator instrumentation.
