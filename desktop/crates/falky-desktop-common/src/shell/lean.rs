mod controls;
mod layout;
mod stage;

use super::icon::{Icon, icon};
use super::{
    Action, ConnectionNotice, CopyText, Details, Modal, ShareAction, ShareCaptureStatus, ShareView,
    State,
};
use crate::locale::{self, Key};
use crate::ui_contract::{
    EffectiveTheme, Language, RoomIndicator, ShellAction, ShellInput, VoiceAction,
};
use iced::widget::{
    Column, Row, Stack, button, column, container, mouse_area, opaque, row, scrollable, space, text,
};
use iced::{Border, Center, Color, Element, Fill, Font, Length, Padding, Size, font};
use layout::{BAR, HEADER, Layout};

const BOLD: Font = Font {
    weight: font::Weight::Bold,
    ..Font::DEFAULT
};

#[derive(Clone, Copy)]
struct Colors {
    base: Color,
    panel: Color,
    selected: Color,
    ink: Color,
    secondary: Color,
    line: Color,
}

impl Colors {
    fn new(theme: EffectiveTheme) -> Self {
        let rgb = Color::from_rgb8;
        match theme {
            EffectiveTheme::Dark => Self {
                base: Color::BLACK,
                panel: rgb(17, 17, 19),
                selected: rgb(40, 40, 43),
                ink: rgb(249, 249, 249),
                secondary: rgb(183, 183, 188),
                line: rgb(88, 88, 93),
            },
            EffectiveTheme::Light => Self {
                base: Color::WHITE,
                panel: rgb(246, 246, 248),
                selected: rgb(227, 227, 231),
                ink: rgb(24, 24, 26),
                secondary: rgb(84, 84, 90),
                line: rgb(135, 135, 142),
            },
        }
    }
}

struct RoomView<'s, 'f, Message> {
    input: ShellInput<'s>,
    room: Option<&'s RoomIndicator>,
    state: &'s State,
    details: Details<'s>,
    share: ShareView<'s>,
    layout: Layout,
    colors: Colors,
    copy: CopyText,
    emit: &'f dyn Fn(Action) -> Message,
}

impl<Message> RoomView<'_, '_, Message> {
    fn viewing_call(&self) -> bool {
        self.room
            .is_some_and(|room| Some(&room.id) == self.input.voice.room.as_ref())
    }

    fn action(&self, action: Action) -> Message {
        (self.emit)(action)
    }

    fn intent(&self, action: ShellAction) -> Message {
        self.action(Action::Intent(action))
    }

    fn voice(&self, action: VoiceAction) -> Message {
        self.intent(ShellAction::Voice(action))
    }

    fn word(&self, en: &'static str, uk: &'static str) -> &'static str {
        match self.input.language {
            Language::En => en,
            Language::Uk => uk,
        }
    }

    fn tr(&self, key: Key) -> &'static str {
        locale::text(self.input.language, key)
    }
}

pub(super) fn view<'a, Message: Clone + 'a>(
    state: &State,
    input: ShellInput<'_>,
    details: Details<'_>,
    share: ShareView<'_>,
    chat: Option<Element<'a, Message>>,
    on_action: impl Fn(Action) -> Message + Clone + 'a,
) -> Element<'a, Message> {
    let layout = Layout::new(input.viewport, input.chat_open && chat.is_some());
    let ctx = RoomView {
        room: input.rooms.iter().find(|room| room.viewed),
        input,
        state,
        details,
        share,
        layout,
        colors: Colors::new(input.theme),
        copy: CopyText::new(input.language),
        emit: &on_action,
    };
    let c = ctx.colors;
    if state.share_fullscreen()
        && let Some(person) = stage::watched(&ctx)
    {
        return stage::viewer(
            &ctx,
            person,
            Size::new(layout.width, layout.height),
            on_action.clone(),
        );
    }
    let mut panes = Row::new().width(Fill).height(Fill);
    if layout.stage > 0.0 {
        let stage_height = (layout.height - BAR - HEADER - 1.0).max(1.0);
        let mut stage = Column::new().push(header(&ctx));
        let notice = match details.notice {
            Some(ConnectionNotice::ReconnectingVoice) => Some(ctx.copy.reconnecting_voice()),
            Some(ConnectionNotice::Reconnecting) => Some(ctx.copy.reconnecting()),
            None if input.voice.joining.is_some() => Some(ctx.copy.joining()),
            None => None,
        };
        if let Some(notice) = notice {
            stage = stage.push(
                container(label(notice, 14.0, c.secondary))
                    .center_x(Fill)
                    .height(24),
            );
        }
        let content = if let Some(person) = stage::watched(&ctx) {
            let size = Size::new(
                layout.stage,
                stage_height - if notice.is_some() { 24.0 } else { 0.0 },
            );
            stage::viewer(&ctx, person, size, on_action.clone())
        } else {
            stage::participants(&ctx)
        };
        let stage = stage.push(content).width(Fill).height(Fill);
        let mut layers = Stack::new().push(stage);
        if state.room_strip_open() {
            layers = layers.push(room_menu(&ctx));
        }
        panes = panes.push(container(layers).width(layout.stage).height(Fill));
    }
    if layout.chat > 0.0
        && let Some(chat) = chat
    {
        if layout.stage > 0.0 {
            panes = panes.push(rule(c.line, 1.0, Fill));
        }
        panes = panes.push(
            container(chat)
                .width(layout.chat)
                .height(Fill)
                .style(move |_| container::Style::default().background(c.panel)),
        );
    }
    let body = container(column![
        panes,
        rule(c.line, Fill, 1.0),
        controls::dock(&ctx)
    ])
    .width(Fill)
    .height(Fill)
    .style(move |_| container::Style::default().background(c.base));
    if let Some(modal) = controls::dialog(&ctx, on_action.clone()) {
        Stack::new()
            .push(body)
            .push(modal)
            .width(Fill)
            .height(Fill)
            .into()
    } else {
        body.into()
    }
}

fn label<'a>(value: impl text::IntoFragment<'a>, size: f32, color: Color) -> text::Text<'a> {
    text(value)
        .color(color)
        .size(size)
        .shaping(text::Shaping::Advanced)
}

fn rule<'a, Message: 'a>(
    color: Color,
    width: impl Into<Length>,
    height: impl Into<Length>,
) -> Element<'a, Message> {
    container(space())
        .width(width)
        .height(height)
        .style(move |_| container::Style::default().background(color))
        .into()
}

fn edge(color: Color, width: f32, radius: f32) -> Border {
    Border {
        color,
        width,
        radius: radius.into(),
    }
}

fn press<'a, Message: Clone + 'a>(
    content: impl Into<Element<'a, Message>>,
    action: Option<Message>,
    c: Colors,
    active: bool,
    outlined: bool,
) -> button::Button<'a, Message> {
    button(content)
        .on_press_maybe(action)
        .padding([4, 8])
        .style(move |_, status| {
            let hover = matches!(status, button::Status::Hovered | button::Status::Pressed);
            button::Style {
                background: (hover || active).then_some(c.selected.into()),
                text_color: if status == button::Status::Disabled {
                    c.secondary
                } else {
                    c.ink
                },
                border: edge(c.line, if outlined { 1.0 } else { 0.0 }, 5.0),
                ..Default::default()
            }
        })
}

fn header<'a, Message: Clone + 'a>(ctx: &RoomView<'_, '_, Message>) -> Element<'a, Message> {
    let c = ctx.colors;
    let room = ctx.room;
    let name = room.map_or_else(|| ctx.copy.rooms().into(), |r| r.name.clone());
    let picker_width = (ctx.layout.stage * 0.44).clamp(112.0, 154.0);
    let name = container(
        label(name, 16.0, c.ink)
            .font(BOLD)
            .wrapping(text::Wrapping::None),
    )
    .width(Fill)
    .clip(true);
    let open = ctx.state.room_strip_open();
    let chevron = icon(Icon::Chevron, 15.0, c.ink).rotation(iced::Radians(if open {
        std::f32::consts::PI
    } else {
        0.0
    }));
    let picker = press(
        row![name, chevron].align_y(Center),
        Some(ctx.action(Action::ToggleRooms)),
        c,
        open,
        true,
    )
    .padding([5, 10])
    .width(picker_width);
    let mut line = row![picker].spacing(15).align_y(Center);
    if let Some(room) = room {
        let occupancy = match ctx.input.language {
            Language::En => format!("{} in voice", room.occupancy),
            Language::Uk => ctx.copy.voice_count(room.occupancy),
        };
        line = line
            .push(rule(c.line, 1.0, 24.0))
            .push(label(occupancy, 15.0, c.ink));
    }
    container(line)
        .padding(Padding::from([0, 18]))
        .center_y(HEADER)
        .width(Fill)
        .into()
}

fn room_menu<'a, Message: Clone + 'a>(ctx: &RoomView<'_, '_, Message>) -> Element<'a, Message> {
    let c = ctx.colors;
    let mut rooms = Column::new().spacing(2);
    for room in ctx.input.rooms {
        let name = container(label(room.name.clone(), 15.0, c.ink).wrapping(text::Wrapping::None))
            .clip(true)
            .width(Fill);
        let mut contents = row![name, label(room.occupancy.to_string(), 14.0, c.secondary)]
            .align_y(Center)
            .spacing(6);
        if room.in_voice {
            contents = contents.push(icon(Icon::Mic, 14.0, c.ink));
        }
        if room.unread > 0 {
            contents = contents.push(label(format!("+{}", room.unread), 13.0, c.ink));
        }
        rooms = rooms.push(
            press(
                contents,
                Some(ctx.intent(ShellAction::ViewRoom(room.id.clone()))),
                c,
                room.viewed,
                false,
            )
            .width(Fill)
            .height(36),
        );
    }
    let mut list = Column::new().spacing(6);
    if !ctx.input.rooms.is_empty() {
        let height = (ctx.input.rooms.len() as f32 * 38.0)
            .min((ctx.layout.height - HEADER - BAR - 96.0).max(38.0));
        list = list
            .push(scrollable(rooms).height(height))
            .push(rule(c.line, Fill, 1.0));
    }
    list = list.push(
        press(
            row![
                icon(Icon::Sliders, 16.0, c.ink),
                label(ctx.copy.settings(), 15.0, c.ink)
            ]
            .spacing(8)
            .align_y(Center),
            Some(ctx.intent(ShellAction::OpenSettings)),
            c,
            false,
            false,
        )
        .width(Fill)
        .height(36),
    );
    let menu = container(list)
        .padding(6)
        .width((ctx.layout.stage - 36.0).clamp(1.0, 256.0))
        .style(move |_| {
            container::Style::default()
                .background(c.panel)
                .border(edge(c.line, 1.0, 11.0))
        });
    let dismiss =
        mouse_area(space().width(Fill).height(Fill)).on_press(ctx.action(Action::CloseRooms));
    Stack::new()
        .push(dismiss)
        .push(container(opaque(menu)).padding(Padding {
            left: 18.0,
            top: HEADER - 8.0,
            ..Default::default()
        }))
        .width(Fill)
        .height(Fill)
        .into()
}
