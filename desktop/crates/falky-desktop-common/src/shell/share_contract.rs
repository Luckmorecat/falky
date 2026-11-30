use super::PlanarFrame;
use falky_core::model::ConnectionId;
use std::sync::Arc;

#[derive(Clone, Debug, Eq, PartialEq)]
pub enum ShareAction {
    ToggleCapture,
    Watch(ConnectionId),
    StopWatching,
    Volume(u16),
    ToggleVolumeMute,
    ToggleFullscreen,
    PointerMoved,
}

#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub enum ShareCaptureStatus {
    #[default]
    Hidden,
    Idle,
    Starting,
    Sharing,
    Stopping,
}

#[derive(Clone, Debug)]
pub struct ShareView<'a> {
    pub selected: Option<&'a ConnectionId>,
    pub frame: Option<Arc<dyn PlanarFrame>>,
    pub volume: u16,
    pub capture: ShareCaptureStatus,
}

impl Default for ShareView<'_> {
    fn default() -> Self {
        Self {
            selected: None,
            frame: None,
            volume: 100,
            capture: ShareCaptureStatus::default(),
        }
    }
}
