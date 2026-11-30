//! Windowed release fixture for the screen-share comparison.
use super::{PlanarFrame, Plane, gl_video::Viewer, software_video};
use falky_core::model::ConnectionId;
use iced::{
    Color, Element, Fill, Size, Subscription, Task, Theme, time,
    widget::{center, column, container, space, text},
    window,
};
use std::{
    cell::RefCell,
    sync::{Arc, Weak},
    time::{Duration, Instant},
};

#[derive(Debug)]
struct Pattern {
    size: (u32, u32),
    planes: [(Vec<u8>, usize); 3],
}

impl Pattern {
    fn new(size: (u32, u32), variant: usize) -> Self {
        let planes = std::array::from_fn(|i| {
            let (width, height) = software_video::plane_sizes(size)[i];
            let stride = width as usize + 7 + i;
            let mut bytes = vec![255; stride * height as usize];
            let bars = [[81, 145, 41, 235], [90, 54, 240, 128], [240, 34, 110, 128]][i];
            for (row, y) in bytes.chunks_exact_mut(stride).zip(0..) {
                for (x, pixel) in row[..width as usize].iter_mut().enumerate() {
                    let bar = x * 4 / width as usize;
                    *pixel = if y >= height as usize * 3 / 4 {
                        [32, 128, 128][i]
                    } else if y > height as usize / 2 && (y + variant * 8) % 100 < 8 {
                        [48, 128, 128][i]
                    } else {
                        bars[bar]
                    };
                }
            }
            (bytes, stride)
        });
        Self { size, planes }
    }
}

#[derive(Debug)]
struct Frame(Arc<Pattern>);
impl PlanarFrame for Frame {
    fn dimensions(&self) -> (u32, u32) {
        self.0.size
    }
    fn planes(&self) -> [Plane<'_>; 3] {
        self.0.planes.each_ref().map(|(bytes, stride)| Plane {
            bytes,
            stride: *stride,
        })
    }
}

#[derive(Default)]
struct Draws {
    last: Option<Weak<dyn PlanarFrame>>,
    times: Vec<Instant>,
    gl: u64,
}
thread_local! { static DRAWS: RefCell<Option<Draws>> = const { RefCell::new(None) }; }

thread_local! { static CHECK_PIXELS: std::cell::Cell<bool> = const { std::cell::Cell::new(false) }; }

pub(super) fn verify_back_buffer(gl: &glow::Context) {
    use glow::HasContext;
    if !CHECK_PIXELS.replace(false) {
        return;
    }
    let mut viewport = [0; 4];
    unsafe {
        gl.get_parameter_i32_slice(glow::VIEWPORT, &mut viewport);
    }
    for (x, y, expected) in [
        (0.125, 0.75, [255, 0, 0]),
        (0.375, 0.75, [0, 255, 0]),
        (0.625, 0.75, [0, 0, 255]),
        (0.875, 0.75, [255, 255, 255]),
        (0.125, 0.1, [19, 19, 19]),
    ] {
        let mut rgba = [0u8; 4];
        unsafe {
            gl.read_pixels(
                (viewport[2] as f32 * x) as i32,
                (viewport[3] as f32 * y) as i32,
                1,
                1,
                glow::RGBA,
                glow::UNSIGNED_BYTE,
                glow::PixelPackData::Slice(Some(&mut rgba)),
            );
        }
        assert!(
            rgba[..3]
                .iter()
                .zip(expected)
                .all(|(a, b)| a.abs_diff(b) <= 4),
            "Unexpected share pixel at ({x}, {y}): {rgba:?}, expected {expected:?}"
        );
    }
    println!("OpenGL back buffer matched all five color probes");
}

pub(super) fn drawn(frame: &Arc<dyn PlanarFrame>, gl: bool) {
    DRAWS.with_borrow_mut(|record| {
        let Some(record) = record else { return };
        let weak = Arc::downgrade(frame);
        if record
            .last
            .as_ref()
            .is_some_and(|last| Weak::ptr_eq(last, &weak))
        {
            return;
        }
        record.times.push(Instant::now());
        record.gl += u64::from(gl);
        record.last = Some(weak);
    });
}

#[derive(Clone, Debug)]
enum Message {
    Open,
    Baseline,
    Closed,
    Start,
    Verify,
    Sample,
    End,
    Close,
    Tick,
    Trim,
    Exit,
    Ready,
}
struct Benchmark {
    id: window::Id,
    viewer: Viewer,
    pool: Vec<Arc<Pattern>>,
    frame: Option<Arc<dyn PlanarFrame>>,
    source: (u32, u32),
    target: (u32, u32),
    fps: u32,
    seconds: u64,
    frame_number: usize,
    trim: u8,
}

fn delay(seconds: f32, message: Message) -> Task<Message> {
    Task::perform(
        tokio::time::sleep(Duration::from_secs_f32(seconds)),
        move |()| message.clone(),
    )
}

impl Benchmark {
    fn boot() -> (Self, Task<Message>) {
        let args: Vec<_> = std::env::args().skip(1).collect();
        let number = |i: usize, default: u32| {
            args.get(i)
                .map_or(default, |s| s.parse().expect("positive integer"))
        };
        let source = (number(0, 1920), number(1, 1080));
        let target = (number(2, 960), number(3, 540));
        let (id, open) = window::open(window::Settings {
            size: Size::new(target.0 as f32, target.1 as f32 + 42.0),
            resizable: false,
            ..Default::default()
        });
        (
            Self {
                id,
                viewer: Viewer::default(),
                pool: Vec::new(),
                frame: None,
                source,
                target,
                fps: number(4, 60),
                seconds: u64::from(number(5, 6)),
                frame_number: 0,
                trim: 0,
            },
            open.map(|_| Message::Open),
        )
    }

    fn update(&mut self, msg: Message) -> Task<Message> {
        match msg {
            Message::Open => delay(1.5, Message::Baseline),
            Message::Baseline => {
                println!("viewer idle");
                delay(0.4, Message::Start)
            }
            Message::Start => {
                for i in 0..4 {
                    self.pool.push(Arc::new(Pattern::new(self.source, i)));
                }
                self.advance();
                let target = ConnectionId::from("benchmark");
                Task::batch([
                    self.viewer
                        .sync(Some((self.id, &target)))
                        .map(|()| Message::Ready),
                    delay(1.0, Message::Verify),
                ])
            }
            Message::Verify => {
                CHECK_PIXELS.set(true);
                delay(1.0, Message::Sample)
            }
            Message::Sample => {
                DRAWS.set(Some(Draws::default()));
                println!("viewer sampling");
                delay(self.seconds as f32, Message::End)
            }
            Message::End => {
                let record = DRAWS.take().unwrap();
                let mut intervals: Vec<_> = record
                    .times
                    .windows(2)
                    .map(|t| (t[1] - t[0]).as_secs_f64() * 1000.0)
                    .collect();
                intervals.sort_by(f64::total_cmp);
                let p95 = intervals
                    .get(intervals.len().saturating_mul(95) / 100)
                    .copied()
                    .unwrap_or_default();
                println!(
                    "viewer measured {} {} {:.2}",
                    record.times.len(),
                    record.gl,
                    p95
                );
                delay(0.35, Message::Close)
            }
            Message::Close => {
                self.viewer.close();
                self.frame = None;
                self.pool.clear();
                self.trim = 2;
                delay(1.5, Message::Closed)
            }
            Message::Tick => {
                if !self.pool.is_empty() {
                    self.advance();
                }
                Task::none()
            }
            Message::Trim => {
                self.trim = self.trim.saturating_sub(1);
                Task::none()
            }
            Message::Closed => {
                println!("viewer closed");
                delay(0.4, Message::Exit)
            }
            Message::Exit => iced::exit(),
            Message::Ready => Task::none(),
        }
    }

    fn advance(&mut self) {
        self.frame_number += 1;
        self.frame = Some(Arc::new(Frame(
            self.pool[self.frame_number % self.pool.len()].clone(),
        )));
    }

    fn view(&self, _: window::Id) -> Element<'_, Message> {
        let viewport = Size::new(self.target.0 as f32, self.target.1 as f32);
        let picture = self.frame.as_ref().map_or_else(
            || Element::from(space()),
            |f| software_video::widget(f, software_video::contained(viewport, f.dimensions())),
        );
        column![
            center(picture)
                .width(Fill)
                .height(viewport.height)
                .style(|_| container::Style::default().background(Color::BLACK)),
            center(text("Falky screen share")).height(42)
        ]
        .into()
    }
    fn subscription(&self) -> Subscription<Message> {
        if self.frame.is_some() {
            time::every(Duration::from_secs_f64(1.0 / self.fps as f64)).map(|_| Message::Tick)
        } else if self.trim > 0 {
            window::frames().map(|_| Message::Trim)
        } else {
            Subscription::none()
        }
    }
}

pub fn run() -> iced::Result {
    iced::daemon(Benchmark::boot, Benchmark::update, Benchmark::view)
        .title("Falky share benchmark")
        .theme(Theme::Dark)
        .subscription(Benchmark::subscription)
        .run()
}
