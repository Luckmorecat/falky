use iced::Rectangle;
use raw_window_handle::{RawDisplayHandle, RawWindowHandle};
use std::{ffi::c_void, ptr::NonNull};

unsafe extern "C" {
    #[cfg(target_os = "linux")]
    fn falky_x11_canvas(
        display: *mut c_void,
        parent: std::ffi::c_ulong,
        child: *mut std::ffi::c_ulong,
        visual: *mut std::ffi::c_ulong,
        connection: *mut *mut c_void,
    ) -> *mut c_void;
    #[cfg(target_os = "linux")]
    fn falky_wayland_canvas(
        display: *mut c_void,
        parent: *mut c_void,
        child: *mut *mut c_void,
    ) -> *mut c_void;
    #[cfg(target_os = "macos")]
    fn falky_appkit_canvas(parent: *mut c_void) -> *mut c_void;
    #[cfg(target_os = "windows")]
    fn falky_win32_canvas(parent: *mut c_void) -> *mut c_void;
    fn falky_canvas_place(child: *mut c_void, x: i32, y: i32, width: i32, height: i32, scale: i32);
    fn falky_canvas_drop(child: *mut c_void);
}

pub(super) struct Canvas {
    child: NonNull<c_void>,
    pub handle: RawWindowHandle,
    pub display: RawDisplayHandle,
}

impl Canvas {
    pub fn new(display: RawDisplayHandle, parent: RawWindowHandle) -> Result<Self, String> {
        let (child, handle, native_display) = match (display, parent) {
            #[cfg(target_os = "linux")]
            (RawDisplayHandle::Xlib(display), RawWindowHandle::Xlib(parent)) => {
                let dpy = display.display.ok_or("missing X11 display")?;
                let mut connection = std::ptr::null_mut();
                let (mut window, mut visual) = (0, 0);
                let child = unsafe {
                    falky_x11_canvas(
                        dpy.as_ptr(),
                        parent.window,
                        &mut window,
                        &mut visual,
                        &mut connection,
                    )
                };
                let mut handle = raw_window_handle::XlibWindowHandle::new(window);
                handle.visual_id = visual;
                let private =
                    NonNull::new(connection).ok_or("could not open a private X11 connection")?;
                let native =
                    raw_window_handle::XlibDisplayHandle::new(Some(private), display.screen);
                (child, handle.into(), native.into())
            }
            #[cfg(target_os = "linux")]
            (RawDisplayHandle::Wayland(display), RawWindowHandle::Wayland(parent)) => {
                let mut surface = std::ptr::null_mut();
                let child = unsafe {
                    falky_wayland_canvas(
                        display.display.as_ptr(),
                        parent.surface.as_ptr(),
                        &mut surface,
                    )
                };
                let surface =
                    NonNull::new(surface).ok_or("Wayland compositor has no usable subsurface")?;
                (
                    child,
                    raw_window_handle::WaylandWindowHandle::new(surface).into(),
                    display.into(),
                )
            }
            #[cfg(target_os = "macos")]
            (RawDisplayHandle::AppKit(_), RawWindowHandle::AppKit(parent)) => {
                let child = unsafe { falky_appkit_canvas(parent.ns_view.as_ptr()) };
                let view = NonNull::new(child).ok_or("could not create AppKit view")?;
                (
                    child,
                    raw_window_handle::AppKitWindowHandle::new(view).into(),
                    display,
                )
            }
            #[cfg(target_os = "windows")]
            (RawDisplayHandle::Windows(_), RawWindowHandle::Win32(parent)) => {
                let child = unsafe { falky_win32_canvas(parent.hwnd.get() as *mut c_void) };
                let hwnd = std::num::NonZeroIsize::new(child as isize)
                    .ok_or("could not create Win32 child")?;
                let mut handle = raw_window_handle::Win32WindowHandle::new(hwnd);
                handle.hinstance = parent.hinstance;
                (child, handle.into(), display)
            }
            _ => return Err("unsupported native share surface".into()),
        };
        Ok(Self {
            child: NonNull::new(child).ok_or("could not create share surface")?,
            handle,
            display: native_display,
        })
    }

    pub fn place(&self, bounds: Rectangle, scale: f32) -> (u32, u32) {
        let wayland = matches!(self.handle, RawWindowHandle::Wayland(_));
        let logical = wayland || matches!(self.handle, RawWindowHandle::AppKit(_));
        let units = if logical { 1.0 } else { scale };
        let x = (bounds.x * units).round() as i32;
        let y = (bounds.y * units).round() as i32;
        let w = ((bounds.x + bounds.width) * units).round() as i32 - x;
        let h = ((bounds.y + bounds.height) * units).round() as i32 - y;
        let (w, h) = (w.max(1), h.max(1));
        let buffer_scale = scale.round().max(1.0) as i32;
        unsafe { falky_canvas_place(self.child.as_ptr(), x, y, w, h, buffer_scale) };
        let pixels = if wayland {
            buffer_scale as f32
        } else if logical {
            scale
        } else {
            1.0
        };
        (
            ((w as f32 * pixels).round() as u32).max(1),
            ((h as f32 * pixels).round() as u32).max(1),
        )
    }
}

impl Drop for Canvas {
    fn drop(&mut self) {
        unsafe { falky_canvas_drop(self.child.as_ptr()) };
    }
}
