use crate::ui_contract::Viewport;

pub(super) const BAR: f32 = 56.0;
pub(super) const HEADER: f32 = 64.0;

#[derive(Clone, Copy)]
pub(super) struct Layout {
    pub width: f32,
    pub height: f32,
    pub stage: f32,
    pub chat: f32,
}

impl Layout {
    pub fn new(size: Viewport, chat_open: bool) -> Self {
        let width = size.width.max(1.0);
        let chat = if !chat_open {
            0.0
        } else if width < crate::shell::LEAN_SPLIT_MIN_WIDTH {
            width
        } else {
            (width * 5.0 / 12.0).clamp(280.0, 640.0).round()
        };
        let rule = if chat > 0.0 && chat < width { 1.0 } else { 0.0 };
        Self {
            width,
            height: size.height.max(1.0),
            stage: width - chat - rule,
            chat,
        }
    }

    pub fn grid(self, count: usize) -> Grid {
        let available = (self.stage - 24.0).max(1.0);
        let limit = if self.chat > 0.0 && count <= 4 { 2 } else { 8 };
        let capacity = ((available / 142.0) as usize).clamp(1, limit);
        let rows = count.max(1).div_ceil(capacity);
        let columns = count.max(1).div_ceil(rows);
        let tile_fraction = if self.chat > 0.0 { 0.21 } else { 0.194 };
        let width =
            (available / columns as f32).min((self.width * tile_fraction).clamp(146.0, 310.0));
        let height = (self.height - BAR - HEADER - 24.0).max(1.0);
        let row_gap = if rows > 1 { 16.0 } else { 0.0 };
        let row_height = (height - row_gap * (rows - 1) as f32) / rows as f32;
        let target = if self.chat > 0.0 {
            self.width * 0.12
        } else {
            self.width * 0.135
        };
        let disk = target
            .min(width - 18.0)
            .min(row_height - 62.0)
            .clamp(52.0, 176.0);
        Grid {
            columns,
            width,
            disk,
            row_gap,
        }
    }
}

pub(super) struct Grid {
    pub columns: usize,
    pub width: f32,
    pub disk: f32,
    pub row_gap: f32,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn four_participants_reflow_when_chat_opens() {
        let viewport = Viewport {
            width: 768.0,
            height: 483.0,
        };
        let wide = Layout::new(viewport, false);
        let split = Layout::new(viewport, true);
        assert_eq!(wide.grid(4).columns, 4);
        assert_eq!(split.grid(4).columns, 2);
        assert_eq!(split.stage + 1.0 + split.chat, viewport.width);
        assert!(split.grid(4).disk < wide.grid(4).disk);
        assert_eq!(wide.grid(6).columns, 3);
        let large = Layout::new(
            Viewport {
                width: 1536.0,
                height: 1024.0,
            },
            true,
        );
        assert_eq!((large.grid(4).columns, large.chat), (2, 640.0));
    }

    #[test]
    fn minimum_window_gives_chat_the_entire_content_area() {
        let viewport = Viewport {
            width: 320.0,
            height: 420.0,
        };
        let layout = Layout::new(viewport, true);
        assert_eq!((layout.stage, layout.chat), (0.0, viewport.width));
        let grid = Layout::new(viewport, false).grid(20);
        assert!(grid.disk >= 52.0);
        assert!(grid.width * grid.columns as f32 <= viewport.width);
    }
}
