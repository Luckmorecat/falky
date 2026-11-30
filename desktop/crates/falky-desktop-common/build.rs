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
}
