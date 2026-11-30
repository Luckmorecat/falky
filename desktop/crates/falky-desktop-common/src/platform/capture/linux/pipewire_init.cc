namespace webrtc {
bool InitializePipeWire();
}

extern "C" bool falky_initialize_pipewire() {
    return webrtc::InitializePipeWire();
}
