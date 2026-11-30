fn main() {
    println!("cargo::rerun-if-changed=build.rs");
    if std::env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("linux") {
        let source = "src/platform/capture/linux/pipewire_init.cc";
        println!("cargo::rerun-if-changed={source}");
        cc::Build::new()
            .cpp(true)
            .file(source)
            .compile("falky_pipewire_init");
    }
    if std::env::var_os("CARGO_FEATURE_LEAN").is_some() {
        let file = match std::env::var("CARGO_CFG_TARGET_OS").as_deref() {
            Ok("linux") => {
                println!("cargo::rustc-link-lib=X11");
                println!("cargo::rustc-link-lib=Xext");
                println!("cargo::rustc-link-lib=wayland-client");
                "linux.c"
            }
            Ok("macos") => "macos.m",
            Ok("windows") => "windows.c",
            _ => return,
        };
        let source = format!("src/shell/gl_video/{file}");
        println!("cargo::rerun-if-changed={source}");
        cc::Build::new().file(source).compile("falky_share_canvas");
    }
}
