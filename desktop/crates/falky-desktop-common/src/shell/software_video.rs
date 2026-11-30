use iced::{Size, advanced::image};
use std::{fmt::Debug, sync::Arc};

#[derive(Clone, Copy, Debug)]
pub struct Plane<'a> {
    pub bytes: &'a [u8],
    pub stride: usize,
}

/// Top-down I420 with BT.601 limited-range samples and separately padded Y, U, and V rows.
pub trait PlanarFrame: Debug + Send + Sync {
    fn dimensions(&self) -> (u32, u32);
    fn planes(&self) -> [Plane<'_>; 3];
}

pub(super) fn contained(viewport: Size, (width, height): (u32, u32)) -> Size {
    let (width, height) = (width.max(1) as f32, height.max(1) as f32);
    let scale = (viewport.width / width).min(viewport.height / height);
    Size::new(width * scale, height * scale)
}

#[cfg(any(feature = "lean", test))]
pub(super) use software_widget::widget;

#[cfg(any(feature = "lean", test))]
mod software_widget {
    use super::*;
    use iced::advanced::{Layout, Widget, layout, renderer, widget::Tree, widget::tree};
    use iced::{Element, Length, Rectangle, Renderer, Theme, mouse};
    use std::cell::RefCell;
    pub(crate) fn widget<'a, Message: 'a>(
        frame: &Arc<dyn PlanarFrame>,
        size: Size,
    ) -> Element<'a, Message> {
        Element::new(Screen {
            frame: frame.clone(),
            size,
        })
    }

    struct Screen {
        frame: Arc<dyn PlanarFrame>,
        size: Size,
    }

    impl<Message> Widget<Message, Theme, Renderer> for Screen {
        fn tag(&self) -> tree::Tag {
            tree::Tag::of::<RefCell<SoftwareFrame>>()
        }

        fn state(&self) -> tree::State {
            tree::State::new(RefCell::new(SoftwareFrame::default()))
        }

        fn size(&self) -> Size<Length> {
            Size::new(self.size.width.into(), self.size.height.into())
        }

        fn layout(&mut self, _: &mut Tree, _: &Renderer, limits: &layout::Limits) -> layout::Node {
            layout::Node::new(limits.resolve(self.size.width, self.size.height, self.size))
        }

        fn draw(
            &self,
            tree: &Tree,
            renderer: &mut Renderer,
            _: &Theme,
            _: &renderer::Style,
            layout: Layout<'_>,
            _: mouse::Cursor,
            viewport: &Rectangle,
        ) {
            let bounds = layout.bounds();
            let Some(clip) = bounds.intersection(viewport) else {
                return;
            };
            let mut cache = tree
                .state
                .downcast_ref::<RefCell<SoftwareFrame>>()
                .borrow_mut();
            #[cfg(feature = "lean")]
            if super::super::gl_video::opening() {
                return;
            }
            #[cfg(feature = "lean")]
            if super::super::gl_video::draw(&self.frame, bounds, clip) {
                #[cfg(feature = "share-benchmark")]
                super::super::viewer_benchmark::drawn(&self.frame, true);
                *cache = SoftwareFrame::default();
                return;
            }
            if let Some(handle) = cache.handle(&self.frame) {
                let frame = image::Image::new(handle).filter_method(image::FilterMethod::Linear);
                image::Renderer::draw_image(renderer, frame, bounds, clip);
                #[cfg(feature = "share-benchmark")]
                super::super::viewer_benchmark::drawn(&self.frame, false);
            }
        }
    }
}

#[derive(Default)]
pub(super) struct SoftwareFrame {
    source: Option<Arc<dyn PlanarFrame>>,
    rgba: Option<image::Handle>,
}

impl SoftwareFrame {
    pub(super) fn handle(&mut self, frame: &Arc<dyn PlanarFrame>) -> Option<image::Handle> {
        if self
            .source
            .as_ref()
            .is_none_or(|previous| !Arc::ptr_eq(previous, frame))
        {
            self.rgba = None;
            self.rgba = rgba(frame.as_ref());
            self.source = Some(Arc::clone(frame));
        }
        self.rgba.clone()
    }
}

fn rgba(frame: &dyn PlanarFrame) -> Option<image::Handle> {
    let (width, height) = frame.dimensions();
    if width == 0 || height == 0 {
        return None;
    }
    let [y, u, v] = validated_planes(frame, (width, height))?;
    let row_bytes = (width as usize).checked_mul(4)?;
    let mut pixels = vec![0; row_bytes.checked_mul(height as usize)?];
    let encode = |value: i32| ((value + 128) >> 8).clamp(0, 255) as u8;
    for (row, output) in pixels.chunks_exact_mut(row_bytes).enumerate() {
        let y_row = &y.bytes[row * y.stride..];
        let u_row = &u.bytes[(row / 2) * u.stride..];
        let v_row = &v.bytes[(row / 2) * v.stride..];
        for (column, pixel) in output.as_chunks_mut::<4>().0.iter_mut().enumerate() {
            let luma = (i32::from(y_row[column]) - 16) * 298;
            let blue = i32::from(u_row[column / 2]) - 128;
            let red = i32::from(v_row[column / 2]) - 128;
            *pixel = [
                encode(luma + 409 * red),
                encode(luma - 100 * blue - 208 * red),
                encode(luma + 516 * blue),
                255,
            ];
        }
    }
    Some(image::Handle::from_rgba(width, height, pixels))
}

pub(super) fn plane_sizes((width, height): (u32, u32)) -> [(u32, u32); 3] {
    [
        (width, height),
        (width.div_ceil(2), height.div_ceil(2)),
        (width.div_ceil(2), height.div_ceil(2)),
    ]
}

pub(super) fn validated_planes(
    frame: &dyn PlanarFrame,
    size: (u32, u32),
) -> Option<[Plane<'_>; 3]> {
    let planes = frame.planes();
    planes
        .iter()
        .zip(plane_sizes(size))
        .all(|(plane, size)| valid_plane(*plane, size))
        .then_some(planes)
}

fn valid_plane(plane: Plane<'_>, (width, height): (u32, u32)) -> bool {
    let width = width as usize;
    plane.stride >= width
        && u32::try_from(plane.stride).is_ok()
        && plane
            .stride
            .checked_mul(height.saturating_sub(1) as usize)
            .and_then(|full_rows| full_rows.checked_add(width))
            .is_some_and(|length| length <= plane.bytes.len())
}

#[cfg(test)]
mod tests {
    use super::widget as software_widget;
    use super::*;
    use iced::advanced::{Layout, layout, renderer, widget::Tree};
    use iced::{Element, Rectangle, Renderer, Size, Theme, mouse};

    #[test]
    fn contains_landscape_ultrawide_and_portrait_on_hidpi() {
        for (source, expected) in [
            ((1920, 1080), Size::new(960.0, 540.0)),
            ((2560, 1080), Size::new(960.0, 405.0)),
            ((1080, 1920), Size::new(337.5, 600.0)),
        ] {
            let viewport = Size::new(960.0, 600.0);
            let fitted = contained(viewport, source);
            assert_eq!(fitted, expected);
            assert_eq!(contained(viewport * 2.0, source), expected * 2.0);
        }
    }

    #[test]
    fn uneven_sizes_and_stride_do_not_assume_packed_rows() {
        assert_eq!(plane_sizes((5, 3)), [(5, 3), (3, 2), (3, 2)]);
        assert!(valid_plane(
            Plane {
                bytes: &[0; 21],
                stride: 8
            },
            (5, 3)
        ));
        assert!(!valid_plane(
            Plane {
                bytes: &[0; 20],
                stride: 8
            },
            (5, 3)
        ));
        assert!(!valid_plane(
            Plane {
                bytes: &[0; 24],
                stride: 4
            },
            (5, 3)
        ));
    }

    #[tokio::test]
    async fn software_frames_follow_the_visible_rows_and_cache_the_current_image() {
        use iced::advanced::renderer::{Headless, Renderer as _};
        use iced::{Color, Font, Pixels};

        #[derive(Debug)]
        struct PaddedPicture;

        impl PlanarFrame for PaddedPicture {
            fn dimensions(&self) -> (u32, u32) {
                (3, 3)
            }

            fn planes(&self) -> [Plane<'_>; 3] {
                [
                    Plane {
                        bytes: &[16, 235, 81, 255, 235, 16, 81, 255, 81, 81, 235],
                        stride: 4,
                    },
                    Plane {
                        bytes: &[128, 90, 255, 90, 128],
                        stride: 3,
                    },
                    Plane {
                        bytes: &[128, 240, 255, 255, 240, 128],
                        stride: 4,
                    },
                ]
            }
        }

        let frame: Arc<dyn PlanarFrame> = Arc::new(PaddedPicture);
        let mut cache = SoftwareFrame::default();
        let handle = cache.handle(&frame).unwrap();
        assert_eq!(cache.handle(&frame).unwrap().id(), handle.id());
        let image::Handle::Rgba {
            width,
            height,
            ref pixels,
            ..
        } = handle
        else {
            panic!("expected decoded RGBA");
        };
        assert_eq!((width, height), (3, 3));
        let black = [0, 0, 0, 255];
        let white = [255; 4];
        let red = [255, 0, 0, 255];
        let expected = [black, white, red, white, black, red, red, red, white].concat();
        assert_eq!(pixels.as_ref(), expected);
        let other: Arc<dyn PlanarFrame> = Arc::new(PaddedPicture);
        assert_ne!(cache.handle(&other).unwrap().id(), handle.id());
        let resized: Arc<dyn PlanarFrame> = Arc::new(crate::perf_fixture::Picture::new(2, 1, 0));
        let new_handle = cache.handle(&resized).unwrap();
        assert!(matches!(
            new_handle,
            image::Handle::Rgba {
                width: 2,
                height: 1,
                ..
            }
        ));
        assert_eq!(cache.handle(&resized).unwrap().id(), new_handle.id());
        let invalid: Arc<dyn PlanarFrame> = Arc::new(crate::perf_fixture::Picture::new(0, 0, 0));
        assert!(cache.handle(&invalid).is_none());
        assert!(cache.handle(&invalid).is_none());
        assert_ne!(cache.handle(&frame).unwrap().id(), handle.id());
        assert_eq!(pixels.as_ref(), expected);

        let mut renderer =
            <Renderer as Headless>::new(Font::DEFAULT, Pixels(16.0), Some("tiny-skia"))
                .await
                .unwrap();
        let size = Size::new(3.0, 3.0);
        let bounds = Rectangle::with_size(size);
        let mut widget: Element<'_, ()> = software_widget(&frame, size);
        let mut tree = Tree::new(widget.as_widget());
        let node = widget.as_widget_mut().layout(
            &mut tree,
            &renderer,
            &layout::Limits::new(Size::ZERO, size),
        );
        renderer.reset(bounds);
        widget.as_widget().draw(
            &tree,
            &mut renderer,
            &Theme::Dark,
            &renderer::Style::default(),
            Layout::new(&node),
            mouse::Cursor::Unavailable,
            &bounds,
        );
        let screenshot = renderer.screenshot(Size::new(3, 3), 1.0, Color::BLACK);
        assert_eq!(screenshot, expected);
    }
}
