# Screen-share rendering

The lean client draws its room, chat and controls with tiny-skia. Watching a share can open one native OpenGL 3.2 surface inside the room window. Three single-channel textures receive the decoded I420 planes, including their row padding. A fragment shader converts the video to RGB and scales it directly into that surface. Screen capture, publishing and decoding use the existing media pipeline.

The surface opens when the selected share has a frame. Closing the viewer, hiding the room or covering the stage releases the context and textures. Resizing, opening side-by-side chat and toggling fullscreen reposition the same surface. If OpenGL initialization or presentation fails, the CPU viewer displays the selected share.

## Choosing the renderer

The default tries hardware OpenGL and uses the CPU viewer on software-only systems. Set `FALKY_SHARE_RENDERER` before starting the lean client to compare either path.

| Value | Behavior |
| --- | --- |
| `cpu` | Convert frames on the CPU and draw them with tiny-skia. |
| `opengl` | Try OpenGL, including software GL drivers. Fall back to the CPU viewer if the context or presentation fails. |

## Release comparison

The Linux test used an AMD EPYC 7763 host, Xvfb, Mesa llvmpipe with four rendering threads, and a four-core process-group quota. Both paths received the same changing 1920 × 1080 frames at a target of 60 fps. The GL runs explicitly selected llvmpipe. The default on this host uses tiny-skia.

| Output | Renderer | Frames/s | CPU | p95 interval | Idle PSS | Watching PSS | Closed PSS |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 960 × 540 | tiny-skia | 47.0 | 101% | 25.8 ms | 12.7 MiB | 56.4 MiB | 12.9 MiB |
| 960 × 540 | OpenGL (llvmpipe) | 59.3 | 79% | 20.6 ms | 12.4 MiB | 72.0 MiB | 55.1 MiB |
| 1920 × 1080 | tiny-skia | 33.7 | 101% | 37.7 ms | 17.0 MiB | 60.7 MiB | 17.2 MiB |
| 1920 × 1080 | OpenGL (llvmpipe) | 60.0 | 273% | 20.7 ms | 16.9 MiB | 81.1 MiB | 59.2 MiB |

Each cell is the median of three fresh release processes. The order alternated by trial. Measurements started after a two-second warmup and ran for six seconds. Frame rate counts distinct frames submitted by the viewer. The p95 interval measures the time between submissions. CPU includes all process threads, with 100% equal to one core. Memory is Linux proportional set size (PSS), sampled while watching and 1.5 seconds after closing. The fixture includes the native window and renderer and supplies decoded frames directly, so these values exclude network and decoding work. [Individual samples](lean/share-viewer.json)

At 960 × 540, software OpenGL submitted more frames and used less CPU time over the same interval. At 1920 × 1080 it reached 60 fps by using 2.73 CPU cores, compared with 1.01 cores for tiny-skia. OpenGL used more memory at both sizes. A separate close check found 21.0 MiB of proportional memory in Mesa and LLVM library mappings after the native child had been destroyed. This explains part of the post-close footprint. The automatic software-only path kept those mappings at zero.

The X11 color bars matched the CPU output to within one RGB level on a padded 1279 × 719 source. A Wayland compositor capture also showed the expected colors. In a live Linux call, an independent web participant shared a screen. The lean client displayed it, entered fullscreen by double-click, resized beside chat and removed its native child on close. Reopening the same share created a new child.

## Reproducing the measurements

Build the fixture from `desktop/` in a graphical session. On Windows, use `share_viewer.exe`. With a custom Cargo target directory, use the example binary inside that directory.

    cargo build --release --locked -p falky-desktop-common --no-default-features --features share-benchmark --example share_viewer
    python3 scoreboard/share_viewer.py target/release/examples/share_viewer --require-gl --json windowed.json
    python3 scoreboard/share_viewer.py target/release/examples/share_viewer --view 1920x1080 --require-gl --json full-size.json

The output records the GL driver, actual backend and individual trials. Omit `--require-gl` to measure fallback on machines without a desktop OpenGL 3.2 context. For a headless Linux run, launch the comparison and its X server together with `xvfb-run -a -s '-screen 0 2048x1200x24'`. A physical GPU and display are needed to compare hardware acceleration, display refresh and power consumption on a particular machine.
