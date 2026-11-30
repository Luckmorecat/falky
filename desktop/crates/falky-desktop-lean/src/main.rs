#![cfg_attr(all(windows, not(debug_assertions)), windows_subsystem = "windows")]

fn main() -> falky_desktop_common::app::RunResult {
    // SAFETY: This is the first operation in main, before Iced or Tokio start threads.
    // A workspace build can unify Iced's two renderer features.
    unsafe { std::env::set_var("ICED_BACKEND", "tiny-skia") };
    falky_desktop_common::app::run_lean()
}
