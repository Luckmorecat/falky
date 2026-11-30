mod compare;
mod cycles;

use std::{path::Path, sync::Arc};

use falky_core::{
    Origin,
    model::{AccountSession, Participant, Room, SessionGeneration, SessionKind, Visitor},
    voice::VoiceParticipant,
};
use futures_util::{StreamExt, stream};
use iced::{
    Color, Pixels, Rectangle, Renderer, Size,
    advanced::{
        layout::{Layout, Limits},
        renderer::{self, Headless, Renderer as _},
        subscription::into_recipes,
        widget::Tree,
    },
    mouse, window,
};

use super::*;
use crate::{perf, perf_fixture};

const WIDTH: u32 = 1180;
const HEIGHT: u32 = 780;
const SAMPLES: usize = 101;
const EXPECTED_THEME: EffectiveTheme = EffectiveTheme::Dark;
const VIEWPORT: Viewport = Viewport {
    width: WIDTH as f32,
    height: HEIGHT as f32,
};

#[derive(Clone, Copy, PartialEq)]
enum Scene {
    Empty,
    Silent,
    Stage,
    Chat,
    Share,
    FullscreenShare,
    Reference,
    ReferenceChat,
}

impl Scene {
    const fn name(self) -> &'static str {
        match self {
            Self::Empty => "idle",
            Self::Silent => "voice_silent",
            Self::Stage => "stage",
            Self::Chat => "chat",
            Self::Share => "share",
            Self::FullscreenShare => "fullscreen_share",
            Self::Reference => "reference",
            Self::ReferenceChat => "reference_chat",
        }
    }

    fn has_voice(self) -> bool {
        matches!(
            self,
            Self::Silent | Self::Stage | Self::Reference | Self::ReferenceChat
        ) || self.has_share()
    }

    fn has_share(self) -> bool {
        matches!(self, Self::Share | Self::FullscreenShare)
    }

    fn has_chat(self) -> bool {
        matches!(
            self,
            Self::Chat | Self::FullscreenShare | Self::ReferenceChat
        )
    }
}

#[tokio::test]
#[ignore = "release scoreboard"]
async fn scoreboard_scenes() {
    let mut renderer = headless_renderer().await;
    println!("falky-backend {}", renderer.name());

    let preferences = compare::preferences();
    let (platform, _) = platform::Platform::boot(window::Settings::default());
    let mut view = HeadlessView::new(&mut renderer, &platform, &preferences);
    for scene in [
        Scene::Empty,
        Scene::Stage,
        Scene::Chat,
        Scene::Share,
        Scene::FullscreenShare,
    ] {
        view.run(scene);
    }
}

#[test]
#[ignore = "release scoreboard"]
#[cfg(feature = "classic")]
fn scoreboard_bundled_font_memory() {
    use iced::advanced::graphics::text::font_system;

    if std::env::var_os("FALKY_PERF_FONT_LOAD").is_none() {
        return;
    }
    let fonts = font_system();
    let count = fonts.write().unwrap().raw().db().faces().count();
    let ((), sample) = perf::measure(shell::load_bundled_fonts);
    assert!(fonts.write().unwrap().raw().db().faces().count() > count);
    perf::report("font.bundled.load", &[sample]);
}

async fn headless_renderer() -> Renderer {
    let appearance = compare::appearance();
    let (font, backend) = if appearance.is_lean() {
        (iced::Font::DEFAULT, "tiny-skia")
    } else {
        #[cfg(feature = "classic")]
        {
            shell::load_bundled_fonts();
            (shell::DEFAULT_FONT, "wgpu")
        }
        #[cfg(not(feature = "classic"))]
        panic!("the classic profile needs the classic Cargo feature")
    };
    <Renderer as Headless>::new(font, Pixels(16.0), Some(backend))
        .await
        .unwrap_or_else(|| panic!("headless {backend} unavailable"))
}

#[tokio::test]
#[ignore = "release scoreboard"]
async fn scoreboard_scene_memory() {
    let Ok(name) = std::env::var("FALKY_PERF_SCENE") else {
        return;
    };
    let scene = [Scene::Empty, Scene::Stage, Scene::Chat, Scene::Share]
        .into_iter()
        .find(|scene| scene.name() == name)
        .expect("known scene");
    let mut renderer = headless_renderer().await;
    let preferences = compare::preferences();
    let (platform, _) = platform::Platform::boot(window::Settings::default());
    HeadlessView::new(&mut renderer, &platform, &preferences)
        .run_memory(scene)
        .await;
}

#[tokio::test]
#[ignore = "release scoreboard"]
async fn scoreboard_wakeups() {
    let preferences = compare::preferences();
    let mut scenes = vec![Scene::Empty, Scene::Silent, Scene::Stage, Scene::Share];
    if std::env::var_os("FALKY_PERF_PROFILE").is_some() {
        scenes.push(Scene::ReferenceChat);
    }
    for scene in scenes {
        let session = fixture(scene, &preferences);
        let subscription = session.shell_subscription(
            EXPECTED_THEME,
            Language::En,
            VIEWPORT,
            preferences.simplified_orbs,
        );
        let name = if scene == Scene::ReferenceChat {
            "chat"
        } else {
            scene.name()
        };
        let recipes = into_recipes(subscription);
        if std::env::var_os("FALKY_PERF_PROFILE").is_some() {
            perf::metric(&format!("shell_subscriptions.{name}.count"), recipes.len());
        }
        if session.shell.appearance().is_lean() && !scene.has_share() {
            assert!(
                recipes.is_empty(),
                "settled lean scene {name} subscribes to frame events"
            );
        }
        let mut ticks_per_second = 0.0;
        for recipe in recipes {
            let mut events = recipe.stream(Box::pin(stream::empty()));
            let mut previous = None;
            while let Ok(Some(event)) =
                tokio::time::timeout(Duration::from_secs(2), events.next()).await
            {
                if let Message::Shell(_, shell::Action::Frame(tick)) = event {
                    if let Some(last) = previous {
                        ticks_per_second += 1.0 / tick.duration_since(last).as_secs_f64();
                        break;
                    }
                    previous = Some(tick);
                }
            }
        }
        perf::metric(&format!("wakeups.{name}.hz"), ticks_per_second);
    }
}

struct HeadlessView<'a> {
    renderer: &'a mut Renderer,
    platform: &'a platform::Platform,
    preferences: &'a settings::Preferences,
    language: Language,
    theme: EffectiveTheme,
}

impl<'a> HeadlessView<'a> {
    fn new(
        renderer: &'a mut Renderer,
        platform: &'a platform::Platform,
        preferences: &'a settings::Preferences,
    ) -> Self {
        Self {
            renderer,
            platform,
            preferences,
            language: Language::En,
            theme: EXPECTED_THEME,
        }
    }

    fn run(&mut self, scene: Scene) {
        let mut session = fixture(scene, self.preferences);
        if scene == Scene::FullscreenShare {
            session
                .shell
                .update(shell::Action::Share(shell::ShareAction::ToggleFullscreen));
        }
        let pictures = scene_pictures(scene);
        let sample_frame = |index: usize| pictures.as_ref().map(|frames| &frames[index / 2 % 2]);
        let mut tree = Tree::empty();
        let mut phase_samples: [Vec<perf::Sample>; 4] =
            std::array::from_fn(|_| Vec::with_capacity(SAMPLES));

        session
            .shell
            .set_scoreboard_time(Duration::from_millis(731));
        self.draw(&session, &mut tree, sample_frame(0));
        let screenshot = self.screenshot();
        save_screenshot(scene.name(), &screenshot);

        for index in 0..SAMPLES {
            session.shell.set_scoreboard_time(elapsed(index));
            let window = perf::HeapWindow::start();
            let start_bytes = window.start;
            let phases = self.draw(&session, &mut tree, sample_frame(index));
            let total = perf::Sample {
                nanoseconds: phases.iter().map(|sample| sample.nanoseconds).sum(),
                allocations: phases.iter().map(|sample| sample.allocations).sum(),
                peak_bytes: window.finish(),
                residue_bytes: perf::live_bytes() - start_bytes,
                start_bytes,
            };
            for (samples, value) in phase_samples
                .iter_mut()
                .zip(phases.into_iter().chain([total]))
            {
                samples.push(value);
            }
        }
        save_screenshot(&format!("{}.warm", scene.name()), &self.screenshot());

        for (name, samples) in ["build", "layout", "draw", "total"]
            .into_iter()
            .zip(&phase_samples)
        {
            perf::report(&format!("scene.{}.{name}", scene.name()), samples);
        }

        if matches!(scene, Scene::Stage | Scene::Share) {
            let mut total = perf_fixture::GpuWork::default();
            let mut hashes = [0; 8];
            for (index, hash) in hashes.iter_mut().enumerate() {
                session.shell.set_scoreboard_time(elapsed(index + SAMPLES));
                self.draw(&session, &mut tree, sample_frame(index + 2));
                let (pixels, counts) = perf_fixture::gpu_frame(|| self.screenshot());
                *hash = perf::hash(&[&pixels]);
                total.passes += counts.passes;
                total.submissions += counts.submissions;
                total.uploads += counts.uploads;
            }
            for (name, count) in [
                ("render_passes", total.passes),
                ("submissions", total.submissions),
                ("texture_uploads", total.uploads),
            ] {
                perf::metric(
                    &format!("gpu.{}.{name}", scene.name()),
                    count as f64 / hashes.len() as f64,
                );
            }
            perf::golden(
                &format!("scene.{}.playback", scene.name()),
                &[&hashes.map(u64::to_le_bytes).concat()],
            );
        }

        if scene == Scene::FullscreenShare {
            assert!(session.shell.exit_share_fullscreen());
            assert!(session.chat_open);
            session.shell.set_scoreboard_time(elapsed(0));
            self.draw(&session, &mut tree, sample_frame(0));
            save_screenshot("fullscreen_share.return_to_chat", &self.screenshot());
        }
    }

    async fn run_memory(&mut self, scene: Scene) {
        let window = perf::HeapWindow::start();
        let start = window.start;
        let mut session = fixture(scene, self.preferences);
        let pictures = scene_pictures(scene);
        let mut tree = Tree::empty();
        let mut retained = 0;
        for frame in 1..=1000 {
            let index = frame - 1;
            session.shell.set_scoreboard_time(elapsed(index));
            let picture = pictures.as_ref().map(|frames| &frames[index / 2 % 2]);
            self.draw(&session, &mut tree, picture);
            if matches!(frame, 1 | 100 | 1000) {
                drop(self.screenshot());
            }
            if frame == 100 {
                retained = perf::live_bytes() - start;
            }
        }
        let growth = (perf::live_bytes() - start - retained) as f64 / 900.0;
        let peak = window.finish();
        #[cfg(target_os = "linux")]
        let process = perf::process_bytes();

        let mut snapshots = session.voice.snapshots();
        drop((session, pictures, tree));
        tokio::time::timeout(Duration::from_secs(2), async {
            while snapshots.changed().await.is_ok() {}
        })
        .await
        .expect("scene voice actor shuts down");
        drop(snapshots);
        self.renderer.reset(Rectangle::with_size(Size::new(
            VIEWPORT.width,
            VIEWPORT.height,
        )));
        drop(self.screenshot());
        let residue = perf::live_bytes() - start;

        let name = scene.name();
        perf::metric(&format!("scene.{name}.heap.retained_bytes"), retained);
        perf::metric(&format!("scene.{name}.heap.peak_bytes"), peak);
        perf::metric(&format!("scene.{name}.heap.residue_bytes"), residue);
        perf::metric(&format!("scene.{name}.heap.growth_bytes_per_frame"), growth);
        #[cfg(target_os = "linux")]
        {
            perf::metric(&format!("scene.{name}.process.pss_anon_bytes"), process.0);
            perf::metric(&format!("scene.{name}.process.vm_hwm_bytes"), process.1);
        }
    }

    fn draw(
        &mut self,
        session: &SignedIn,
        tree: &mut Tree,
        picture: Option<&Arc<dyn shell::PlanarFrame>>,
    ) -> [perf::Sample; 3] {
        self.draw_at(session, tree, picture, VIEWPORT)
    }

    fn draw_at(
        &mut self,
        session: &SignedIn,
        tree: &mut Tree,
        picture: Option<&Arc<dyn shell::PlanarFrame>>,
        viewport: Viewport,
    ) -> [perf::Sample; 3] {
        let theme = shell::theme_for(self.theme, session.shell.appearance());
        let (widget, build) = perf::measure(|| {
            let context = ViewContext {
                preferences: self.preferences,
                preferences_unavailable: false,
                platform: self.platform,
                theme: self.theme,
                language: self.language,
                viewport,
                storage_notice: None,
                share_frame: picture,
            };
            session.view(context)
        });
        let [layout, draw] = paint(self.renderer, tree, widget, viewport, &theme);
        [build, layout, draw]
    }

    fn screenshot(&mut self) -> Vec<u8> {
        self.renderer
            .screenshot(Size::new(WIDTH, HEIGHT), 1.0, Color::BLACK)
    }
}

fn paint<M>(
    renderer: &mut Renderer,
    tree: &mut Tree,
    mut widget: Element<'_, M>,
    viewport: Viewport,
    theme: &iced::Theme,
) -> [perf::Sample; 2] {
    let size = Size::new(viewport.width, viewport.height);
    let bounds = Rectangle::with_size(size);
    let (node, layout) = perf::measure(|| {
        tree.diff(widget.as_widget());
        widget
            .as_widget_mut()
            .layout(tree, renderer, &Limits::new(Size::ZERO, size))
    });
    if std::env::var_os("FALKY_PERF_PROFILE").is_some() {
        widget.as_widget_mut().update(
            tree,
            &iced::Event::Window(window::Event::RedrawRequested(iced::time::Instant::now())),
            Layout::new(&node),
            mouse::Cursor::Unavailable,
            renderer,
            &mut iced::advanced::clipboard::Null,
            &mut iced::advanced::Shell::new(&mut Vec::new()),
            &bounds,
        );
    }
    let ((), draw) = perf::measure(|| {
        renderer.reset(bounds);
        widget.as_widget().draw(
            tree,
            renderer,
            theme,
            &renderer::Style {
                text_color: theme.palette().text,
            },
            Layout::new(&node),
            mouse::Cursor::Unavailable,
            &bounds,
        );
    });
    [layout, draw]
}

fn scene_pictures(scene: Scene) -> Option<[Arc<dyn shell::PlanarFrame>; 2]> {
    scene.has_share().then(|| {
        [0, 1].map(|variant| {
            Arc::new(perf_fixture::Picture::new(1920, 1080, variant)) as Arc<dyn shell::PlanarFrame>
        })
    })
}

fn elapsed(index: usize) -> Duration {
    Duration::from_millis(731 + index as u64 * 17)
}

fn save_screenshot(name: &str, pixels: &[u8]) {
    save_screenshot_at(name, pixels, Size::new(WIDTH, HEIGHT));
}

fn save_screenshot_at(name: &str, pixels: &[u8], size: Size<u32>) {
    assert_eq!(pixels.len(), size.width as usize * size.height as usize * 4);
    let (rgba, _) = pixels.as_chunks::<4>();
    assert!(rgba.iter().any(|pixel| *pixel != rgba[0]));
    perf::golden(&format!("scene.{name}"), &[pixels]);
    if let Some(directory) = std::env::var_os("FALKY_PERF_GOLDENS") {
        let path = Path::new(&directory).join(format!("{name}.png"));
        image::save_buffer(
            path,
            pixels,
            size.width,
            size.height,
            image::ColorType::Rgba8,
        )
        .unwrap();
    }
}

#[cfg(feature = "lean")]
#[tokio::test]
async fn covered_lean_stage_pauses_video_and_resumes_the_same_share() {
    let mut session = fixture(Scene::Share, &settings::Preferences::default());
    session.shell = shell::State::with_appearance(shell::Appearance::Lean);
    let narrow = Viewport {
        width: 320.0,
        height: 420.0,
    };
    session.chat_open = true;
    session.sync_share(true, narrow);
    assert!(session.visible_share(narrow).is_none());
    assert!(!session.share.video_visible());

    session.sync_share(true, VIEWPORT);
    assert_eq!(
        session.visible_share(VIEWPORT),
        Some(&ConnectionId::from("connection-1"))
    );
    assert!(session.share.video_visible());
    session.settings.open(&session.live.account.visitor);
    session.sync_share(true, VIEWPORT);
    assert!(!session.share.video_visible());
    assert!(session.visible_share(VIEWPORT).is_none());

    session.settings.close();
    session.chat_open = false;
    session.sync_share(true, narrow);
    assert!(session.share.video_visible());
    assert_eq!(
        session.visible_share(narrow),
        Some(&ConnectionId::from("connection-1"))
    );
}

#[tokio::test]
async fn stage_projection_follows_viewed_room_and_active_voice_participants() {
    let mut session = fixture(Scene::Stage, &settings::Preferences::default());
    session.live.account.visitor.name = "Current profile".into();
    session.live.rooms[0].occupancy[1].name = "Current occupancy".into();
    session.live.rooms[0].occupancy.truncate(2);
    let other = RoomId::from("other");
    session.live.rooms.push(Room {
        id: other.clone(),
        name: "Other".into(),
        occupancy: vec![Participant {
            connection_id: "other-connection".into(),
            visitor_id: "other-visitor".into(),
            name: "Other participant".into(),
        }],
    });
    let changed_connection = ConnectionId::from("reconnected");
    session.participants[1].connection_id = changed_connection.clone();
    session.gains.insert(changed_connection.clone(), 65);

    let stage = session.stage();
    assert_eq!(stage[0].name, "Current profile");
    assert_eq!(stage[1].name, "Current occupancy");
    assert_eq!(stage[1].connection_id, &changed_connection);
    assert_eq!(stage[1].gain_percent, 65);
    assert_eq!(stage[2].name, "Member 3");

    drop(session.chat.select_room(Some(other)));
    let stage = session.stage();
    assert_eq!(stage.len(), 1);
    assert_eq!(stage[0].name, "Other participant");
    assert_eq!(
        stage[0].connection_id,
        &ConnectionId::from("other-connection")
    );
    assert_eq!(stage[0].gain_percent, 100);
    assert!(!stage[0].speaking);
}

fn fixture(scene: Scene, preferences: &settings::Preferences) -> SignedIn {
    let room = RoomId::from("studio");
    let scope = SessionScope {
        origin: Origin::parse("http://127.0.0.1:1").unwrap(),
        generation: SessionGeneration(1),
    };
    let reference = matches!(scene, Scene::Reference | Scene::ReferenceChat);
    let local_id = if reference { "visitor-3" } else { "visitor-0" };
    let visitor = Visitor {
        id: local_id.into(),
        name: if reference { "You" } else { "Member 1" }.into(),
        name_taken: false,
        colour: VisitorColour {
            visitor_id: local_id.into(),
            palette: if reference {
                PaletteName::Lagoon
            } else {
                PaletteName::Sky
            },
            revision: 1,
        },
    };
    let account = AccountSession {
        visitor: visitor.clone(),
        kind: SessionKind::Account,
        expires_at: None,
    };
    let api = ApiClient::new(scope.origin.clone()).unwrap();
    let read = ReadState::default();
    let voice = Voice::start(
        scope.clone(),
        api.clone(),
        voice_settings(preferences),
        BTreeMap::new(),
    );
    let mut snapshot = voice.snapshots().borrow().clone();
    let (relevant, _) = watch::channel(vec![visitor.id.clone()]);
    let mut session = SignedIn {
        live: LiveState::new(scope.clone(), account),
        chat: chat::Chat::new(scope, api.clone(), visitor, read.clone()),
        chat_open: scene.has_chat(),
        editor_focused: false,
        settings: settings::State::default(),
        shell: shell::State::with_appearance(compare::appearance()),
        voice,
        voice_status: VoiceStatus::default(),
        audio: settings::AudioStatus::default(),
        gains: BTreeMap::new(),
        flash: None,
        deferred_share_flash: None,
        share: share::Share::default(),
        read_checkpoint: ReadCheckpoint {
            saved: read,
            retry_at: None,
        },
        colour_requests: ColourRequests::default(),
        participants: Vec::new(),
        voice_connection: None,
        voice_reconnecting: false,
        voice_joined: None,
        holds: HashSet::new(),
        relevant,
        _background: std::array::from_fn(|_| Task::<Message>::none().abortable().1),
        api,
    };
    session.chat.set_appearance(compare::appearance());
    if scene.has_voice() {
        snapshot.room = Some(room.clone());
        snapshot.connection = Some("connection-0".into());
        let count = match scene {
            Scene::Reference | Scene::ReferenceChat => 4,
            _ if scene.has_share() => 2,
            _ => 6,
        };
        snapshot.participants = (0..count)
            .map(|index| VoiceParticipant {
                connection_id: format!("connection-{index}").into(),
                visitor_id: format!("visitor-{index}").into(),
                name: format!("Member {}", index + 1),
                local: index == 0,
                muted: false,
                deafened: false,
                camera: false,
                screen: scene.has_share() && index == 1,
                speaking: scene == Scene::Stage,
                level: if scene == Scene::Stage {
                    0.55 + index as f32 * 0.033
                } else {
                    0.0
                },
            })
            .collect();
        snapshot.watched_share = scene.has_share().then(|| "connection-1".into());
    }
    if matches!(scene, Scene::Reference | Scene::ReferenceChat) {
        let identities = [
            ("Mira", PaletteName::Apricot),
            ("Alex", PaletteName::Indigo),
            ("Ivo", PaletteName::Rose),
            ("You", PaletteName::Lagoon),
        ];
        snapshot.connection = Some("connection-3".into());
        snapshot.muted = false;
        for (index, (person, (name, palette))) in
            snapshot.participants.iter_mut().zip(identities).enumerate()
        {
            person.name = name.to_owned();
            person.local = index == 3;
            person.speaking = index == 0;
            person.muted = index == 2;
            person.screen = index == 1;
            let colour = VisitorColour {
                visitor_id: person.visitor_id.clone(),
                palette,
                revision: 1,
            };
            session
                .live
                .colours
                .insert(person.visitor_id.clone(), colour);
        }
    }
    let occupancy = snapshot
        .participants
        .iter()
        .map(|person| Participant {
            connection_id: person.connection_id.clone(),
            visitor_id: person.visitor_id.clone(),
            name: person.name.clone(),
        })
        .collect();
    session.live.rooms = vec![Room {
        id: room.clone(),
        name: "Studio".into(),
        occupancy,
    }];
    drop(session.chat.select_room(Some(room.clone())));
    if scene.has_chat() {
        drop(session.chat.set_open(true));
        if scene == Scene::ReferenceChat {
            chat::scoreboard::reference_conversation(&mut session.chat, &room);
        } else {
            chat::scoreboard::load_timeline(&mut session.chat, &room);
        }
    }
    session.update_voice(snapshot);
    session
}
