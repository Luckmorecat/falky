use iced::advanced::{
    Clipboard, Layout, Shell, Widget, layout, renderer,
    widget::{Tree, tree},
};
use iced::{Element, Event, Fill, Length, Rectangle, Renderer, Size, Theme, mouse, touch, window};

#[derive(Clone, Copy, PartialEq)]
enum Pointer {
    Mouse,
    Touch(touch::Finger),
}

#[derive(Default)]
struct Held(Option<Pointer>);

impl Held {
    fn edge(
        &mut self,
        event: &Event,
        bounds: Rectangle,
        cursor: mouse::Cursor,
        enabled: bool,
    ) -> Option<bool> {
        if let Some(pointer) = self.0 {
            let finished = match event {
                Event::Mouse(
                    mouse::Event::ButtonReleased(mouse::Button::Left) | mouse::Event::CursorLeft,
                ) => pointer == Pointer::Mouse,
                Event::Touch(
                    touch::Event::FingerLost { id, .. } | touch::Event::FingerLifted { id, .. },
                ) => pointer == Pointer::Touch(*id),
                Event::Window(window::Event::Unfocused) => true,
                _ => false,
            };
            if finished || !enabled {
                self.0 = None;
                return Some(false);
            }
        } else if enabled {
            self.0 = match event {
                Event::Mouse(mouse::Event::ButtonPressed(mouse::Button::Left))
                    if cursor.is_over(bounds) =>
                {
                    Some(Pointer::Mouse)
                }
                Event::Touch(touch::Event::FingerPressed { id, position })
                    if bounds.contains(*position) =>
                {
                    Some(Pointer::Touch(*id))
                }
                _ => None,
            };
            if self.0.is_some() {
                return Some(true);
            }
        }
        None
    }
}

pub(super) fn hit<'a, Message: Clone + 'a>(
    down: Message,
    up: Message,
    enabled: bool,
) -> Element<'a, Message> {
    Element::new(Hold { down, up, enabled })
}

struct Hold<Message> {
    down: Message,
    up: Message,
    enabled: bool,
}

impl<Message: Clone> Widget<Message, Theme, Renderer> for Hold<Message> {
    fn tag(&self) -> tree::Tag {
        tree::Tag::of::<Held>()
    }
    fn state(&self) -> tree::State {
        tree::State::new(Held::default())
    }
    fn size(&self) -> Size<Length> {
        Size::new(Fill, Fill)
    }
    fn layout(&mut self, _: &mut Tree, _: &Renderer, limits: &layout::Limits) -> layout::Node {
        layout::Node::new(limits.max())
    }
    fn draw(
        &self,
        _: &Tree,
        _: &mut Renderer,
        _: &Theme,
        _: &renderer::Style,
        _: Layout<'_>,
        _: mouse::Cursor,
        _: &Rectangle,
    ) {
    }
    fn update(
        &mut self,
        tree: &mut Tree,
        event: &Event,
        layout: Layout<'_>,
        cursor: mouse::Cursor,
        _: &Renderer,
        _: &mut dyn Clipboard,
        shell: &mut Shell<'_, Message>,
        _: &Rectangle,
    ) {
        let held = tree.state.downcast_mut::<Held>();
        if let Some(down) = held.edge(event, layout.bounds(), cursor, self.enabled) {
            shell.publish(if down {
                self.down.clone()
            } else {
                self.up.clone()
            });
            if down {
                shell.capture_event();
            }
        }
    }
    fn mouse_interaction(
        &self,
        _: &Tree,
        layout: Layout<'_>,
        cursor: mouse::Cursor,
        _: &Rectangle,
        _: &Renderer,
    ) -> mouse::Interaction {
        if self.enabled && cursor.is_over(layout.bounds()) {
            mouse::Interaction::Pointer
        } else {
            mouse::Interaction::None
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn lost_touch_releases_only_the_finger_that_started_the_hold() {
        let mut held = Held::default();
        let bounds = Rectangle::with_size(Size::new(40.0, 40.0));
        let position = iced::Point::new(10.0, 10.0);
        let cursor = mouse::Cursor::Unavailable;
        let event = |e| Event::Touch(e);
        let id = touch::Finger(3);
        assert_eq!(
            held.edge(
                &event(touch::Event::FingerPressed { id, position }),
                bounds,
                cursor,
                true
            ),
            Some(true)
        );
        assert_eq!(
            held.edge(
                &event(touch::Event::FingerLifted {
                    id: touch::Finger(1),
                    position
                }),
                bounds,
                cursor,
                true
            ),
            None
        );
        assert_eq!(
            held.edge(
                &event(touch::Event::FingerLost { id, position }),
                bounds,
                cursor,
                true
            ),
            Some(false)
        );
        assert_eq!(
            held.edge(
                &Event::Window(window::Event::Unfocused),
                bounds,
                cursor,
                true
            ),
            None
        );
    }
}
