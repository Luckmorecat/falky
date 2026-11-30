use super::{
    Action, BOLD, EffectiveTheme, HEADER, Icon, Key, RoomView, ShareAction, edge, icon, label,
    layout, locale, press,
};
use crate::ui_contract::StageParticipant;
use iced::widget::{
    Column, Row, button, center, container, mouse_area, row, scrollable, text, tooltip,
};
use iced::widget::{column, slider};
use iced::{Center, Color, Element, Fill, Padding, Size};

pub(super) fn participants<'a, Message: Clone + 'a>(
    ctx: &RoomView<'_, '_, Message>,
) -> Element<'a, Message> {
    let c = ctx.colors;
    if ctx.input.stage.is_empty() {
        let (title, body) = if ctx.room.is_some() {
            (ctx.copy.quiet(), ctx.copy.quiet_body())
        } else {
            (ctx.copy.no_rooms(), ctx.copy.no_rooms_body())
        };
        return center(
            column![
                label(title, 22.0, c.ink).font(BOLD),
                label(body, 14.0, c.secondary).align_x(Center)
            ]
            .spacing(5)
            .align_x(Center)
            .max_width(280),
        )
        .width(Fill)
        .height(Fill)
        .into();
    }
    let grid = ctx.layout.grid(ctx.input.stage.len());
    let mut rows = Column::new()
        .spacing(grid.row_gap)
        .width(Fill)
        .align_x(Center);
    for people in ctx.input.stage.chunks(grid.columns) {
        let mut cards = Row::new().align_y(iced::Top);
        for person in people {
            cards = cards.push(tile(ctx, person, &grid));
        }
        rows = rows.push(cards);
    }
    let roster = container(rows).center_x(Fill).padding(Padding {
        top: 8.0,
        bottom: 8.0 + HEADER / 2.0,
        ..Default::default()
    });
    center(scrollable(roster).width(Fill))
        .width(Fill)
        .height(Fill)
        .into()
}

fn tile<'a, Message: Clone + 'a>(
    ctx: &RoomView<'_, '_, Message>,
    person: &StageParticipant<'_>,
    grid: &layout::Grid,
) -> Element<'a, Message> {
    let c = ctx.colors;
    let accent = super::super::style::lean_identity(person.palette, EffectiveTheme::Dark);
    let speaking = person.speaking && !person.muted && !person.deafened && person.gain_percent != 0;
    let self_name = ctx.tr(Key::AccountYou);
    let name = if person.local { self_name } else { person.name };
    let initial = name
        .trim_start()
        .chars()
        .next()
        .map_or_else(|| "·".into(), |ch| ch.to_uppercase().to_string());
    let disk = grid.disk;
    let face = center(label(initial, disk * 0.43, Color::BLACK).font(BOLD))
        .width(disk)
        .height(disk)
        .style(move |_| {
            container::Style::default()
                .background(accent)
                .border(edge(accent, 0.0, disk * 0.5))
        });
    let ring = center(face)
        .width(disk + 8.0)
        .height(disk + 8.0)
        .style(move |_| {
            container::Style::default().border(edge(
                accent,
                if speaking { 2.0 } else { 0.0 },
                disk * 0.5 + 4.0,
            ))
        });
    let adjustable = !person.local && ctx.viewing_call();
    let ring: Element<'a, Message> = if adjustable {
        let gain = button(ring)
            .padding(0)
            .on_press(ctx.action(Action::OpenGain(person.connection_id.clone())))
            .style(move |_, state| button::Style {
                border: edge(
                    c.line,
                    if state == button::Status::Hovered {
                        1.0
                    } else {
                        0.0
                    },
                    disk / 2.0 + 4.0,
                ),
                ..Default::default()
            });
        tooltip(
            gain,
            label(
                format!("{} · {}", ctx.copy.volume(), person.name),
                13.0,
                c.ink,
            ),
            tooltip::Position::Top,
        )
        .into()
    } else {
        ring.into()
    };
    let name = label(
        name.to_owned(),
        if disk < 96.0 { 18.0 } else { 20.0 },
        c.ink,
    )
    .font(BOLD)
    .wrapping(text::Wrapping::None);
    let title = container(name).center_x(grid.width - 6.0).clip(true);
    let status = if !ctx.viewing_call() {
        ctx.word("In voice", "У голосі")
    } else if person.deafened {
        ctx.word("Deafened", "Без звуку")
    } else if person.local && ctx.input.voice.listen_only {
        ctx.copy.listen_only()
    } else if person.muted {
        ctx.word("Muted", "Мікрофон вимкнено")
    } else if person.gain_percent == 0 {
        ctx.copy.locally_muted()
    } else if speaking {
        ctx.word("Speaking", "Говорить")
    } else if person.camera {
        ctx.copy.camera()
    } else {
        ctx.word("Listening", "Слухає")
    };
    let detail: Element<'a, Message> = if person.screen_share {
        let mut badges = row![
            icon(Icon::Screen, 16.0, c.ink),
            label(ctx.tr(Key::SharingScreen), 13.0, c.ink)
        ]
        .spacing(6)
        .align_y(Center);
        if person.deafened || person.muted {
            badges = badges.push(icon(
                if person.deafened {
                    Icon::HeadOff
                } else {
                    Icon::MicOff
                },
                13.0,
                c.secondary,
            ));
        }
        if ctx.viewing_call() {
            press(
                badges,
                Some(ctx.action(Action::Share(ShareAction::Watch(
                    person.connection_id.clone(),
                )))),
                c,
                false,
                false,
            )
            .padding([2, 3])
            .into()
        } else {
            container(badges).padding([2, 3]).into()
        }
    } else {
        container(label(status, 13.0, c.ink).align_x(Center))
            .padding([2, 3])
            .into()
    };
    column![ring, title, detail]
        .align_x(Center)
        .spacing(2)
        .width(grid.width)
        .into()
}

pub(super) fn watched<'s, Message>(
    ctx: &RoomView<'s, '_, Message>,
) -> Option<&'s StageParticipant<'s>> {
    let selected = ctx.share.selected?;
    if !ctx.viewing_call() {
        return None;
    }
    ctx.input
        .stage
        .iter()
        .find(|person| person.screen_share && person.connection_id == selected)
}

pub(super) fn viewer<'a, Message: Clone + 'a>(
    ctx: &RoomView<'_, '_, Message>,
    person: &StageParticipant<'_>,
    size: Size,
    emit: impl Fn(Action) -> Message + 'a,
) -> Element<'a, Message> {
    let c = ctx.colors;
    let video = Size::new(
        size.width.max(1.0),
        (size.height - if person.local { 50.0 } else { 90.0 }).max(1.0),
    );
    let picture: Element<'a, Message> = if let Some(frame) = &ctx.share.frame {
        let size = super::super::software_video::contained(video, frame.dimensions());
        super::super::software_video::widget(frame, size)
    } else {
        label(ctx.tr(Key::ShareWaiting), 15.0, Color::WHITE).into()
    };
    let picture = mouse_area(
        center(picture)
            .width(video.width)
            .height(video.height)
            .style(|_| container::Style::default().background(Color::BLACK)),
    )
    .on_double_click(ctx.action(Action::Share(ShareAction::ToggleFullscreen)));
    let action = |i, key, action| {
        tooltip(
            press(
                icon(i, 18.0, c.ink),
                Some(ctx.action(Action::Share(action))),
                c,
                false,
                true,
            )
            .width(38)
            .height(34),
            label(ctx.tr(key), 13.0, c.ink),
            tooltip::Position::Top,
        )
    };
    let full = ctx.state.share_fullscreen();
    let bar = row![
        share_selector(ctx, person),
        action(
            if full { Icon::Collapse } else { Icon::Expand },
            if full {
                Key::ExitFullscreen
            } else {
                Key::Fullscreen
            },
            ShareAction::ToggleFullscreen
        ),
        action(Icon::X, Key::StopWatching, ShareAction::StopWatching)
    ]
    .align_y(Center)
    .spacing(6)
    .padding(8);
    let mut body = column![picture, bar];
    if !person.local {
        let volume = ctx.share.volume.min(200);
        let sliders = row![
            action(
                if volume == 0 {
                    Icon::SpeakerOff
                } else {
                    Icon::Speaker
                },
                if volume == 0 {
                    Key::ShareUnmute
                } else {
                    Key::ShareMute
                },
                ShareAction::ToggleVolumeMute
            ),
            slider(0..=200, volume, move |v| emit(Action::Share(
                ShareAction::Volume(v)
            )))
            .step(5_u16)
            .default(100_u16),
            label(format!("{volume}%"), 13.0, c.ink)
        ]
        .spacing(8)
        .align_y(Center)
        .padding([0, 8]);
        body = body.push(sliders);
    }
    container(body)
        .width(size.width.max(1.0))
        .height(size.height.max(1.0))
        .style(move |_| container::Style::default().background(c.panel))
        .into()
}

fn share_selector<'a, Message: Clone + 'a>(
    ctx: &RoomView<'_, '_, Message>,
    selected: &StageParticipant<'_>,
) -> Element<'a, Message> {
    let c = ctx.colors;
    let title = |participant: &StageParticipant<'_>| {
        if participant.local {
            ctx.tr(Key::YourScreen).to_owned()
        } else {
            locale::screen_of(ctx.input.language, participant.name)
        }
    };
    let sharers = ctx
        .input
        .stage
        .iter()
        .filter(|participant| participant.screen_share);
    if sharers.clone().count() <= 1 {
        return container(
            label(title(selected), 16.0, c.ink)
                .font(BOLD)
                .wrapping(text::Wrapping::None),
        )
        .width(Fill)
        .clip(true)
        .into();
    }
    let tabs = Row::with_children(sharers.map(|participant| {
        let action = ctx.action(Action::Share(ShareAction::Watch(
            participant.connection_id.clone(),
        )));
        press(
            label(title(participant), 14.0, c.ink),
            Some(action),
            c,
            participant.connection_id == selected.connection_id,
            false,
        )
        .into()
    }))
    .spacing(4);
    scrollable(tabs).horizontal().width(Fill).into()
}
