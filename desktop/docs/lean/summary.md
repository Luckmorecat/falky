# Desktop renderer comparison

Each row uses a fresh release test process, a synthetic session and the headless renderer. PSS includes shared pages weighted by the number of processes mapping them. Vulkan figures count explicit live allocations in a separate traced run.

| Scene | Client | PSS MiB | Peak RSS MiB | Rust live MiB | Vulkan live MiB | Shell timer Hz |
|---|---|---:|---:|---:|---:|---:|
| idle | classic | 117.75 | 137.67 | 2.80 | 62.09 | 0.0 |
| voice_silent | classic | 126.20 | 146.07 | 3.25 | 78.09 | 14.9 |
| stage | classic | 125.93 | 145.86 | 3.25 | 78.09 | 58.8 |
| chat | classic | 123.72 | 146.72 | 3.37 | 78.09 | 58.8 |
| share | classic | 138.62 | 155.62 | 6.32 | 86.09 | 58.8 |
| idle | simplified | 118.15 | 137.96 | 2.80 | 62.09 | 0.0 |
| voice_silent | simplified | 121.62 | 141.42 | 3.11 | 78.09 | 2.0 |
| stage | simplified | 121.71 | 141.68 | 3.11 | 78.09 | 2.0 |
| chat | simplified | 125.87 | 146.09 | 3.23 | 78.09 | 2.0 |
| share | simplified | 134.99 | 151.95 | 6.19 | 86.09 | 58.8 |
| idle | lean | 18.95 | 28.58 | 0.62 | 0.00 | 0.0 |
| voice_silent | lean | 19.17 | 28.63 | 0.73 | 0.00 | 0.0 |
| stage | lean | 18.88 | 28.40 | 0.73 | 0.00 | 0.0 |
| chat | lean | 27.78 | 29.70 | 0.93 | 0.00 | 0.0 |
| share | lean | 45.66 | 47.57 | 19.48 | 0.00 | 0.0 |

## Memory after closing chat or a screen share

Values show the change in MiB from the same process before opening the view.

| Scene | Client | PSS after 1 | PSS after 5 | PSS after 50 | Rust after 1 | Rust after 5 | Rust after 50 |
|---|---|---:|---:|---:|---:|---:|---:|
| chat | classic | 4.45 | 4.35 | 2.28 | 0.07 | 0.07 | 0.07 |
| share | classic | 19.00 | 20.04 | 20.16 | 0.11 | 0.12 | 0.12 |
| chat | simplified | 4.51 | 4.54 | 4.54 | 0.07 | 0.07 | 0.07 |
| share | simplified | 18.14 | 21.17 | 21.22 | 0.11 | 0.11 | 0.11 |
| chat | lean | 9.07 | 9.95 | 9.94 | 0.15 | 0.15 | 0.15 |
| share | lean | 11.04 | 10.17 | 10.17 | 0.02 | 0.02 | 0.02 |

## Native application at sign-in

| Client | PSS MiB | Peak RSS MiB | Kernel wakeups/s | Voluntary context switches/s |
|---|---:|---:|---:|---:|
| classic | 100.17 | 119.46 | — | 0.0 |
| simplified | 100.45 | 119.75 | — | 0.0 |
| lean | 21.64 | 24.84 | — | 0.0 |
