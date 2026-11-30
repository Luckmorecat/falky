use std::io::{self, Write};

use super::*;
use crate::{login, shell::Appearance};
use falky_core::session::OriginStore;

pub(super) fn appearance() -> Appearance {
    match std::env::var("FALKY_PERF_PROFILE").ok().as_deref() {
        Some("lean") => Appearance::Lean,
        Some("classic" | "simplified") => Appearance::Classic,
        None if cfg!(feature = "classic") => Appearance::Classic,
        None => Appearance::Lean,
        Some(other) => panic!("unknown scoreboard profile {other}"),
    }
}

pub(super) fn preferences() -> settings::Preferences {
    let mut prefs = settings::Preferences::default();
    if std::env::var("FALKY_PERF_PROFILE").as_deref() == Ok("simplified") {
        prefs.simplified_orbs = true;
    }
    prefs
}

#[tokio::test]
#[ignore = "release comparison scene"]
async fn compare_desktop_scene() {
    let Ok(name) = std::env::var("FALKY_COMPARE_SCENE") else {
        return;
    };
    let scene = match name.as_str() {
        "idle" => Scene::Empty,
        "voice_silent" => Scene::Silent,
        "stage" => Scene::Stage,
        "chat" => Scene::ReferenceChat,
        "share" => Scene::Share,
        _ => panic!("unknown comparison scene {name}"),
    };
    let mut renderer = headless_renderer().await;
    println!("falky-backend {}", renderer.name());
    let preferences = preferences();
    let (platform, _) = platform::Platform::boot(window::Settings::default());
    let mut view = HeadlessView::new(&mut renderer, &platform, &preferences);
    let mut tree = Tree::empty();
    let mut session = fixture(
        if scene == Scene::ReferenceChat {
            Scene::Reference
        } else {
            scene
        },
        &preferences,
    );
    if scene == Scene::ReferenceChat || scene.has_share() {
        let (_, joined) = cycles::voice_snapshots(&session);
        let mut watching = joined.clone();
        watching.watched_share = Some("connection-1".into());
        if scene.has_share() {
            session.update_voice(joined.clone());
        }
        view.draw(&session, &mut tree, None);
        drop(view.screenshot());
        checkpoint("before");
        let cycles = if std::env::var_os("FALKY_TRACE_ONE_CYCLE").is_some() {
            1
        } else {
            50
        };
        for cycle in 1..=cycles {
            let picture = if scene.has_share() {
                session.update_voice(watching.clone());
                Some(Arc::new(perf_fixture::Picture::new(1920, 1080, 0))
                    as Arc<dyn shell::PlanarFrame>)
            } else {
                drop(session.chat.set_open(true));
                session.chat_open = true;
                if cycle == 1 {
                    chat::scoreboard::reference_conversation(
                        &mut session.chat,
                        &RoomId::from("studio"),
                    );
                }
                None
            };
            view.draw(&session, &mut tree, picture.as_ref());
            drop(view.screenshot());
            if cycle == 1 {
                checkpoint("open");
            }

            let weak = picture.as_ref().map(Arc::downgrade);
            drop(picture);
            if scene.has_share() {
                session.update_voice(joined.clone());
                assert!(session.share.watched.is_none());
            } else {
                drop(session.chat.set_open(false));
                session.chat_open = false;
            }
            view.draw(&session, &mut tree, None);
            drop(view.screenshot());
            if appearance().is_lean()
                && let Some(weak) = weak
            {
                assert!(
                    weak.upgrade().is_none(),
                    "closed viewer still owns the frame"
                );
            }
            match cycle {
                1 => checkpoint("closed"),
                5 => checkpoint("closed_5"),
                50 => checkpoint("closed_50"),
                _ => {}
            }
        }
    } else {
        view.draw(&session, &mut tree, None);
        drop(view.screenshot());
        checkpoint("open");
    }
}

fn checkpoint(phase: &str) {
    perf::metric(&format!("{phase}.rust_heap_bytes"), perf::live_bytes());
    if std::env::var_os("FALKY_INSPECT_PROCESS").is_some() {
        println!("falky-inspect {phase}");
        io::stdout().flush().unwrap();
        let mut ack = String::new();
        assert!(
            io::stdin().read_line(&mut ack).unwrap() > 0,
            "sampler disconnected"
        );
    }
}

#[tokio::test]
#[ignore = "release screenshot matrix"]
async fn compare_desktop_screenshots() {
    let mut renderer = headless_renderer().await;
    let preferences = preferences();
    let (platform, _) = platform::Platform::boot(window::Settings::default());
    let mut view = HeadlessView::new(&mut renderer, &platform, &preferences);
    let dir = tempfile::tempdir().unwrap();
    let (mut login, _) =
        login::Login::open_with_store(OriginStore::at(dir.path().join("origin.json")));
    let scenes = [
        ("login", Scene::Empty),
        ("qr", Scene::Empty),
        ("idle", Scene::Empty),
        ("voice", Scene::Reference),
        ("chat", Scene::ReferenceChat),
        ("six_speaking", Scene::Stage),
        ("share", Scene::Share),
        ("settings", Scene::Reference),
        ("gain", Scene::Reference),
        ("leave", Scene::Reference),
        ("rooms", Scene::Reference),
        ("attachment", Scene::Chat),
        ("chat-uk", Scene::ReferenceChat),
        ("audio-settings-light", Scene::Reference),
    ];
    for (name, scene) in scenes {
        let mut session = fixture(scene, &preferences);
        view.language = if name == "chat-uk" {
            Language::Uk
        } else {
            Language::En
        };
        view.theme = if name == "audio-settings-light" {
            EffectiveTheme::Light
        } else {
            EXPECTED_THEME
        };
        match name {
            "attachment" => {
                let id = falky_core::model::AttachmentId::from("attachment-39");
                drop(session.chat.update(chat::Message::OpenImage(id.clone())));
                let loaded = chat::scoreboard::image_reply(&session.chat, id);
                drop(session.chat.update(loaded));
            }
            "audio-settings-light" => {
                let visitor = &session.live.account.visitor;
                session.settings.open(visitor);
                session.settings.update(
                    settings::Message::Tab(settings::Tab::Voice),
                    &mut preferences.clone(),
                    visitor,
                    &session.audio,
                );
            }
            "settings" => {
                session.settings.open(&session.live.account.visitor);
            }
            "gain" => session
                .shell
                .update(shell::Action::OpenGain("connection-1".into())),
            "leave" => session.shell.update(shell::Action::RequestLeave),
            "rooms" => session.shell.update(shell::Action::ToggleRooms),
            _ => {}
        }
        let pictures = scene_pictures(scene);
        session
            .shell
            .set_scoreboard_time(Duration::from_millis(731));
        for (width, height) in [(1024, 640), (768, 483), (320, 420)] {
            let size = Size::new(width, height);
            let viewport = Viewport {
                width: width as f32,
                height: height as f32,
            };
            let mut tree = Tree::empty();
            if matches!(name, "login" | "qr") {
                if name == "qr" {
                    login.scoreboard_qr();
                }
                let widget = login.view_for(view.language, appearance());
                paint(
                    view.renderer,
                    &mut tree,
                    widget,
                    viewport,
                    &shell::theme_for(EXPECTED_THEME, appearance()),
                );
            } else {
                view.draw_at(
                    &session,
                    &mut tree,
                    pictures.as_ref().map(|frames| &frames[0]),
                    viewport,
                );
            }
            let pixels = view.renderer.screenshot(size, 1.0, Color::BLACK);
            save_screenshot_at(&format!("{name}-{width}x{height}"), &pixels, size);
            if width == 768 && matches!(name, "voice" | "chat") {
                let retina = Size::new(width * 2, height * 2);
                let pixels = view.renderer.screenshot(retina, 2.0, Color::BLACK);
                save_screenshot_at(&format!("{name}-{width}x{height}@2x"), &pixels, retina);
            }
        }
    }
}
