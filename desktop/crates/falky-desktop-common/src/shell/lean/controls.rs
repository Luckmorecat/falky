use super::{
    Action, BAR, BOLD, Colors, ConnectionNotice, Icon, Key, Language, Modal, RoomView, ShareAction,
    ShareCaptureStatus, ShellAction, VoiceAction, icon, label, press, rule,
};
use crate::ui_contract::{PttAction, PttSource};
use iced::widget::{Row, Stack, center, container, mouse_area, opaque, row, space, text, tooltip};
use iced::widget::{column, slider, svg};
use iced::{Center, Color, Element, Fill};
use std::sync::OnceLock;

pub(super) fn dock<'a, Message: Clone + 'a>(
    ctx: &RoomView<'_, '_, Message>,
) -> Element<'a, Message> {
    let c = ctx.colors;
    let voice = ctx.input.voice;
    let room = ctx.room;
    let moving = voice.room.is_some() && room.is_some_and(|r| Some(&r.id) != voice.room.as_ref());
    let compact = ctx.layout.width
        < if moving || matches!(ctx.input.language, Language::Uk) {
            820.0
        } else {
            610.0
        };
    let mark = |image| icon(image, 21.0, c.ink);
    let item = |image: svg::Svg<'a>, title: String, active, action| -> Element<'a, Message> {
        let contents = item_content(c, image, &title, compact);
        let control = press(contents, action, c, active, false).height(40);
        container(tooltip(
            control,
            label(title, 13.0, c.ink),
            tooltip::Position::Top,
        ))
        .center_x(Fill)
        .into()
    };
    let mut bar = Row::new()
        .width(Fill)
        .height(BAR)
        .padding([0, 4])
        .align_y(Center);
    if moving
        && let Some(call) = ctx
            .input
            .rooms
            .iter()
            .find(|r| Some(&r.id) == voice.room.as_ref())
    {
        bar = bar.push(item(
            mark(Icon::Left),
            ctx.copy.elsewhere(&call.name),
            false,
            Some(ctx.intent(ShellAction::ViewRoom(call.id.clone()))),
        ));
    }
    if voice.room.is_none() || moving {
        let (caption, action) = if voice.joining.is_some() {
            (ctx.copy.cancel(), Some(ctx.voice(VoiceAction::Leave)))
        } else {
            (
                if moving {
                    ctx.copy.move_here()
                } else {
                    ctx.copy.join()
                },
                room.map(|r| ctx.voice(VoiceAction::Join(r.id.clone()))),
            )
        };
        bar = bar.push(item(mark(Icon::Right), caption.into(), false, action));
    }
    if voice.room.is_some() {
        let muted = voice.muted || voice.deafened;
        let mic = if muted { Icon::MicOff } else { Icon::Mic };
        if ctx.details.push_to_talk {
            let contents = item_content(c, mark(mic), ctx.copy.ptt(), compact);
            let held = voice.ptt_held;
            let face = container(contents)
                .padding([4, 8])
                .center_y(40)
                .style(move |_| {
                    container::Style::default().background(if held { c.selected } else { c.base })
                });
            let edge = |pressed| {
                ctx.voice(VoiceAction::PushToTalk(PttAction {
                    source: PttSource::Dock,
                    pressed,
                }))
            };
            let mut hold = mouse_area(face);
            if !voice.listen_only
                && !voice.deafened
                && ctx.details.notice != Some(ConnectionNotice::ReconnectingVoice)
            {
                hold = hold
                    .on_press(edge(true))
                    .on_release(edge(false))
                    .on_exit(edge(false))
                    .interaction(iced::mouse::Interaction::Pointer);
            }
            bar = bar.push(
                container(tooltip(
                    hold,
                    label(ctx.copy.ptt(), 13.0, c.ink),
                    tooltip::Position::Top,
                ))
                .center_x(Fill),
            );
        } else {
            let caption = if muted {
                ctx.word("Unmute", "Увімк. мікрофон")
            } else {
                ctx.word("Mute", "Вимк. мікрофон")
            };
            bar = bar.push(item(
                mark(mic),
                caption.into(),
                muted,
                (!voice.listen_only && !voice.deafened).then(|| ctx.voice(VoiceAction::ToggleMute)),
            ));
        }
        let (image, caption) = if voice.deafened {
            (Icon::HeadOff, ctx.word("Undeafen", "Увімк. звук"))
        } else {
            (Icon::Head, ctx.word("Deafen", "Вимк. звук"))
        };
        bar = bar.push(item(
            mark(image),
            caption.into(),
            voice.deafened,
            Some(ctx.voice(VoiceAction::ToggleDeafen)),
        ));
        if ctx.share.capture != ShareCaptureStatus::Hidden {
            let (key, enabled) = match ctx.share.capture {
                ShareCaptureStatus::Starting => (Key::ShareStarting, false),
                ShareCaptureStatus::Stopping => (Key::ShareStopping, false),
                ShareCaptureStatus::Sharing => (Key::StopSharing, true),
                _ => (Key::ShareScreen, true),
            };
            bar = bar.push(item(
                mark(Icon::Screen),
                ctx.tr(key).into(),
                ctx.share.capture == ShareCaptureStatus::Sharing,
                enabled.then(|| ctx.action(Action::Share(ShareAction::ToggleCapture))),
            ));
        }
    }
    if let Some(room) = room {
        let caption = if room.unread > 0 && !ctx.input.chat_open {
            format!("{} ({})", ctx.copy.chat(), room.unread)
        } else {
            ctx.copy.chat().into()
        };
        bar = bar.push(item(
            mark(Icon::Chat),
            caption,
            ctx.input.chat_open,
            Some(ctx.intent(ShellAction::ToggleChat)),
        ));
    }
    if voice.room.is_some() {
        bar = bar.push(rule(c.line, 1.0, 24.0)).push(item(
            leave_icon(c.ink),
            ctx.copy.leave().into(),
            false,
            Some(ctx.action(Action::RequestLeave)),
        ));
    }
    bar.into()
}

fn leave_icon<'a>(color: Color) -> svg::Svg<'a> {
    static HANDLE: OnceLock<svg::Handle> = OnceLock::new();
    let handle = HANDLE.get_or_init(|| svg::Handle::from_memory(
        br#"<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="black" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h5m6-14 5 5-5 5M8 12h13"/></svg>"#.as_slice()
    ));
    svg::Svg::new(handle.clone())
        .width(21)
        .height(21)
        .style(move |_, _| svg::Style { color: Some(color) })
}

fn item_content<'a, Message: 'a>(
    c: Colors,
    image: svg::Svg<'a>,
    name: &str,
    compact: bool,
) -> Element<'a, Message> {
    let mut content = row![image].align_y(Center).spacing(9);
    if !compact {
        content = content.push(label(name.to_owned(), 15.0, c.ink).wrapping(text::Wrapping::None));
    }
    container(content).center_y(32).into()
}

pub(super) fn dialog<'a, Message: Clone + 'a>(
    ctx: &RoomView<'_, '_, Message>,
    emit: impl Fn(Action) -> Message + 'a,
) -> Option<Element<'a, Message>> {
    let c = ctx.colors;
    let close = press(
        label(ctx.copy.cancel(), 15.0, c.ink),
        Some(ctx.action(Action::Dismiss)),
        c,
        false,
        true,
    );
    let content = match ctx.state.modal.as_ref()? {
        Modal::Leave => column![
            label(ctx.copy.confirm_leave(), 20.0, c.ink).font(BOLD),
            row![
                close,
                press(
                    label(ctx.copy.leave(), 15.0, c.ink),
                    Some(ctx.action(Action::ConfirmLeave)),
                    c,
                    true,
                    true
                )
            ]
            .spacing(8),
        ]
        .spacing(16),
        Modal::Gain(id) => {
            let participant = ctx
                .input
                .stage
                .iter()
                .find(|p| p.connection_id == id && !p.local)?;
            let id = id.clone();
            let value = participant.gain_percent.min(200);
            let reset = ctx.voice(VoiceAction::SetGain {
                connection_id: id.clone(),
                percent: 100,
            });
            let range = slider(0..=200, value, move |percent| {
                emit(Action::Intent(ShellAction::Voice(VoiceAction::SetGain {
                    connection_id: id.clone(),
                    percent,
                })))
            })
            .step(5_u16)
            .default(100_u16);
            column![
                label(
                    format!("{} · {}", ctx.copy.volume(), participant.name),
                    18.0,
                    c.ink
                )
                .font(BOLD),
                row![range, label(format!("{value}%"), 14.0, c.ink)]
                    .spacing(8)
                    .align_y(Center),
                row![
                    press(label("100%", 15.0, c.ink), Some(reset), c, false, true),
                    press(
                        label(ctx.tr(Key::Close), 15.0, c.ink),
                        Some(ctx.action(Action::Dismiss)),
                        c,
                        false,
                        true
                    )
                ]
                .spacing(8),
            ]
            .spacing(14)
        }
    };
    let card = container(content)
        .width((ctx.layout.width - 32.0).clamp(1.0, 330.0))
        .padding(16)
        .style(move |_| {
            container::Style::default()
                .background(c.panel)
                .border(super::edge(c.line, 1.0, 21.0))
        });
    let dismiss =
        mouse_area(space().width(Fill).height(Fill)).on_press(ctx.action(Action::Dismiss));
    Some(opaque(
        Stack::new()
            .push(dismiss)
            .push(center(opaque(card)).width(Fill).height(Fill)),
    ))
}
