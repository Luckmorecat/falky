use super::canvas::Canvas;
use crate::shell::{
    PlanarFrame,
    software_video::{plane_sizes, validated_planes},
};
use glow::HasContext;
use glutin::{
    config::{Api, ConfigTemplateBuilder},
    context::{ContextApi, ContextAttributesBuilder, GlProfile, PossiblyCurrentContext, Version},
    display::{Display, DisplayApiPreference},
    prelude::*,
    surface::{Surface, SurfaceAttributesBuilder, SwapInterval, WindowSurface},
};
use iced::Rectangle;
use std::{ffi::CString, num::NonZeroU32, sync::Arc};

struct Current(PossiblyCurrentContext);

impl Drop for Current {
    fn drop(&mut self) {
        // A current EGL context can outlive eglDestroyContext until it is unbound.
        if self.0.is_current() {
            let _ = self.0.make_not_current_in_place();
        }
    }
}

struct ViewerDisplay {
    inner: Display,
    #[cfg(target_os = "linux")]
    private_x11: bool,
}

impl Drop for ViewerDisplay {
    fn drop(&mut self) {
        #[cfg(target_os = "linux")]
        if self.private_x11 {
            let Display::Egl(egl) = &self.inner;
            // No other toolkit can own EGL resources on our private X connection.
            unsafe { egl.clone().terminate() };
        }
    }
}

pub(super) struct Presenter {
    gl: glow::Context,
    context: Current,
    surface: Surface<WindowSurface>,
    _display: ViewerDisplay,
    canvas: Canvas,
    textures: [glow::Texture; 3],
    limit: u32,
    source_size: (u32, u32),
    uploaded: Option<Arc<dyn PlanarFrame>>,
    placement: Option<(Rectangle, f32)>,
    pub driver: String,
}

impl Presenter {
    pub fn new(window: &dyn iced::window::Window, allow_software: bool) -> Result<Self, String> {
        let raw_display = window.display_handle().map_err(|e| e.to_string())?.as_raw();
        let parent = window.window_handle().map_err(|e| e.to_string())?.as_raw();
        let canvas = Canvas::new(raw_display, parent)?;
        #[cfg(target_os = "linux")]
        let api = DisplayApiPreference::Egl;
        #[cfg(target_os = "windows")]
        let api = DisplayApiPreference::Wgl(Some(canvas.handle));
        #[cfg(target_os = "macos")]
        let api = DisplayApiPreference::Cgl;
        // All native handles belong to the live main window or our owned child, on the UI thread.
        let owned_display = ViewerDisplay {
            inner: unsafe { Display::new(canvas.display, api) }
                .map_err(|e| format!("opening OpenGL display: {e}"))?,
            #[cfg(target_os = "linux")]
            private_x11: matches!(canvas.handle, raw_window_handle::RawWindowHandle::Xlib(_)),
        };
        let display = &owned_display.inner;
        let template = ConfigTemplateBuilder::new()
            .with_api(Api::OPENGL)
            .with_alpha_size(0)
            .with_depth_size(0)
            .with_stencil_size(0)
            .compatible_with_native_window(canvas.handle)
            .build();
        let config = unsafe { display.find_configs(template) }
            .map_err(|e| e.to_string())?
            .min_by_key(|cfg| (!cfg.hardware_accelerated(), cfg.num_samples()))
            .ok_or("no compatible OpenGL window format")?;
        let attrs = ContextAttributesBuilder::new()
            .with_profile(GlProfile::Core)
            .with_context_api(ContextApi::OpenGl(Some(Version::new(3, 2))))
            .build(Some(canvas.handle));
        let context = unsafe { display.create_context(&config, &attrs) }
            .map_err(|e| format!("creating OpenGL context: {e}"))?;
        let attrs = SurfaceAttributesBuilder::<WindowSurface>::new().build(
            canvas.handle,
            NonZeroU32::MIN,
            NonZeroU32::MIN,
        );
        let surface =
            unsafe { display.create_window_surface(&config, &attrs) }.map_err(|e| e.to_string())?;
        let context = Current(context.make_current(&surface).map_err(|e| e.to_string())?);
        let gl = unsafe {
            glow::Context::from_loader_function(|name| {
                let name = CString::new(name).expect("GL function name");
                display.get_proc_address(&name)
            })
        };
        let driver = unsafe { gl.get_parameter_string(glow::RENDERER) };
        // WGL can return the legacy 1.1 context when a machine has no OpenGL ICD.
        let version = gl.version();
        if version.is_embedded || (version.major, version.minor) < (3, 2) {
            return Err(format!(
                "{driver} supplies {version:?}; desktop OpenGL 3.2 is required"
            ));
        }
        let name = driver.to_ascii_lowercase();
        if !allow_software
            && [
                "llvmpipe",
                "softpipe",
                "swrast",
                "software",
                "gdi generic",
                "swiftshader",
            ]
            .iter()
            .any(|id| name.contains(id))
        {
            return Err(format!("software GL driver {driver}"));
        }
        let _ = surface.set_swap_interval(&context.0, SwapInterval::DontWait);
        let limit = unsafe { gl.get_parameter_i32(glow::MAX_TEXTURE_SIZE) } as u32;
        let textures = unsafe { prepare(&gl)? };
        Ok(Self {
            gl,
            context,
            surface,
            _display: owned_display,
            canvas,
            textures,
            limit,
            source_size: (0, 0),
            uploaded: None,
            placement: None,
            driver,
        })
    }

    pub fn draw(
        &mut self,
        frame: &Arc<dyn PlanarFrame>,
        bounds: Rectangle,
        scale: f32,
    ) -> Result<(), String> {
        let moved = self.placement != Some((bounds, scale));
        let changed = self
            .uploaded
            .as_ref()
            .is_none_or(|last| !Arc::ptr_eq(last, frame));
        if !moved && !changed {
            return Ok(());
        }
        let size = frame.dimensions();
        if size.0 == 0 || size.1 == 0 || size.0.max(size.1) > self.limit {
            return Err("unsupported share dimensions".into());
        }
        let planes = validated_planes(frame.as_ref(), size).ok_or("invalid I420 planes")?;
        let context = &self.context.0;
        if !context.is_current() {
            context
                .make_current(&self.surface)
                .map_err(|e| e.to_string())?;
        }
        let gl = &self.gl;
        if moved {
            let (w, h) = self.canvas.place(bounds, scale);
            self.surface.resize(
                context,
                NonZeroU32::new(w).unwrap(),
                NonZeroU32::new(h).unwrap(),
            );
            unsafe { gl.viewport(0, 0, w as i32, h as i32) };
            self.placement = Some((bounds, scale));
        }
        unsafe {
            if changed {
                for (unit, (plane, (w, h))) in planes.into_iter().zip(plane_sizes(size)).enumerate()
                {
                    gl.active_texture(glow::TEXTURE0 + unit as u32);
                    gl.bind_texture(glow::TEXTURE_2D, Some(self.textures[unit]));
                    let stride = i32::try_from(plane.stride).map_err(|_| "invalid share stride")?;
                    gl.pixel_store_i32(glow::UNPACK_ROW_LENGTH, stride);
                    if self.source_size != size {
                        gl.tex_image_2d(
                            glow::TEXTURE_2D,
                            0,
                            glow::R8 as i32,
                            w as i32,
                            h as i32,
                            0,
                            glow::RED,
                            glow::UNSIGNED_BYTE,
                            glow::PixelUnpackData::Slice(None),
                        );
                    }
                    gl.tex_sub_image_2d(
                        glow::TEXTURE_2D,
                        0,
                        0,
                        0,
                        w as i32,
                        h as i32,
                        glow::RED,
                        glow::UNSIGNED_BYTE,
                        glow::PixelUnpackData::Slice(Some(plane.bytes)),
                    );
                }
            }
            gl.draw_arrays(glow::TRIANGLES, 0, 3);
            #[cfg(feature = "share-benchmark")]
            crate::shell::viewer_benchmark::verify_back_buffer(gl);
            let error = gl.get_error();
            if error != glow::NO_ERROR {
                return Err(format!("OpenGL error {error:#x}"));
            }
        }
        self.surface
            .swap_buffers(context)
            .map_err(|e| e.to_string())?;
        self.source_size = size;
        self.uploaded = Some(Arc::clone(frame));
        Ok(())
    }
}

// The private context owns all GL objects, including objects from partial initialization.
unsafe fn prepare(gl: &glow::Context) -> Result<[glow::Texture; 3], String> {
    unsafe {
        let program = gl.create_program()?;
        for (kind, source) in [
            (glow::VERTEX_SHADER, include_str!("vertex.glsl")),
            (glow::FRAGMENT_SHADER, include_str!("fragment.glsl")),
        ] {
            let shader = gl.create_shader(kind)?;
            gl.shader_source(shader, source);
            gl.compile_shader(shader);
            if !gl.get_shader_compile_status(shader) {
                return Err(gl.get_shader_info_log(shader));
            }
            gl.attach_shader(program, shader);
            gl.delete_shader(shader);
        }
        gl.link_program(program);
        if !gl.get_program_link_status(program) {
            return Err(gl.get_program_info_log(program));
        }
        gl.use_program(Some(program));
        gl.bind_vertex_array(Some(gl.create_vertex_array()?));
        gl.pixel_store_i32(glow::UNPACK_ALIGNMENT, 1);
        let textures = [
            gl.create_texture()?,
            gl.create_texture()?,
            gl.create_texture()?,
        ];
        for (unit, (texture, name)) in textures.iter().zip(["luma", "cb", "cr"]).enumerate() {
            gl.uniform_1_i32(gl.get_uniform_location(program, name).as_ref(), unit as i32);
            gl.active_texture(glow::TEXTURE0 + unit as u32);
            gl.bind_texture(glow::TEXTURE_2D, Some(*texture));
            for param in [glow::TEXTURE_MIN_FILTER, glow::TEXTURE_MAG_FILTER] {
                gl.tex_parameter_i32(glow::TEXTURE_2D, param, glow::LINEAR as i32);
            }
            for param in [glow::TEXTURE_WRAP_S, glow::TEXTURE_WRAP_T] {
                gl.tex_parameter_i32(glow::TEXTURE_2D, param, glow::CLAMP_TO_EDGE as i32);
            }
        }
        Ok(textures)
    }
}
