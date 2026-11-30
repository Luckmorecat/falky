mod canvas;
mod presenter;

use crate::shell::PlanarFrame;
use falky_core::model::ConnectionId;
use iced::{Rectangle, Task, window};
use presenter::Presenter;
use std::{
    cell::{Cell, RefCell},
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
    },
};

thread_local! {
    // Iced dispatches window callbacks and draws widgets on the native UI thread.
    static SURFACE: RefCell<Option<Presenter>> = const { RefCell::new(None) };
    static OPENING: Cell<bool> = const { Cell::new(false) };
    static SCALE: Cell<f32> = const { Cell::new(1.0) };
}

#[derive(Default)]
pub(crate) struct Viewer {
    active: Option<(window::Id, ConnectionId, Arc<AtomicBool>)>,
}

impl Viewer {
    pub fn sync(&mut self, target: Option<(window::Id, &ConnectionId)>) -> Task<()> {
        if self.active.as_ref().map(|(id, who, _)| (*id, who)) == target {
            return Task::none();
        }
        self.close();
        let Some((id, who)) = target else {
            return Task::none();
        };
        let live = Arc::new(AtomicBool::new(true));
        self.active = Some((id, who.clone(), live.clone()));
        let mode = std::env::var("FALKY_SHARE_RENDERER").unwrap_or_default();
        if mode == "cpu" {
            return Task::none();
        }
        let force = mode == "opengl";
        #[cfg(target_os = "linux")]
        if !force
            && !["/dev/dri", "/dev/nvidiactl", "/dev/dxg"]
                .iter()
                .any(|node| std::path::Path::new(node).exists())
            && std::env::var_os("DISPLAY").is_none_or(|d| d.as_encoded_bytes().starts_with(b":"))
        {
            return Task::none();
        }
        OPENING.set(true);
        window::scale_factor(id).then(move |scale| {
            let live = live.clone();
            window::run(id, move |window| {
                if !live.load(Ordering::Acquire) {
                    return;
                }
                OPENING.set(false);
                set_scale(scale);
                match Presenter::new(window, force) {
                    Ok(viewer) => {
                        eprintln!("Falky screen share uses OpenGL ({})", viewer.driver);
                        SURFACE.set(Some(viewer));
                    }
                    Err(error) => eprintln!("Falky screen share uses CPU rendering: {error}"),
                }
            })
        })
    }

    pub fn close(&mut self) {
        if let Some((_, _, live)) = self.active.take() {
            live.store(false, Ordering::Release);
            OPENING.set(false);
            SURFACE.with_borrow_mut(|surface| {
                surface.take();
            });
        }
    }
}

impl Drop for Viewer {
    fn drop(&mut self) {
        self.close();
    }
}

pub(crate) fn set_scale(scale: f32) {
    SCALE.set(scale);
}

pub(super) fn opening() -> bool {
    OPENING.get()
}

pub(super) fn draw(frame: &Arc<dyn PlanarFrame>, bounds: Rectangle, clip: Rectangle) -> bool {
    SURFACE.with_borrow_mut(|slot| {
        let Some(viewer) = slot.as_mut() else {
            return false;
        };
        // A child surface cannot be partially covered by Iced painting in its parent.
        let result = if bounds.width - clip.width > 0.01 || bounds.height - clip.height > 0.01 {
            Err("clipped video region".into())
        } else {
            viewer.draw(frame, bounds, SCALE.get())
        };
        if let Err(error) = result {
            eprintln!("Falky screen share switched to CPU rendering: {error}");
            slot.take();
            return false;
        }
        true
    })
}
