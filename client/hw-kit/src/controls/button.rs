use rune::{Anim, Color, El, Icon, IntoPressHandler, TextStyle, el, icon, row};
use rune_headless as headless;

use super::DIMMED;
use crate::motion::HOVER;
use crate::text::{self, control, say};
use crate::theme::{Theme, cover};

#[derive(Clone, Copy, PartialEq, Eq)]
enum Kind {
    Plain,
    Primary,
    Danger,
}

#[derive(Clone, Copy)]
enum Can {
    Press,
    Wait,
    Not(Option<&'static str>),
}

#[must_use]
pub struct Button<'a> {
    t: &'a Theme,
    label: String,
    key: Option<String>,
    icon: Option<&'static Icon>,
    kind: Kind,
    can: Can,
    height: f32,
    padding: f32,
    font: TextStyle,
}

pub fn button(t: &Theme, label: impl Into<String>) -> Button<'_> {
    Button {
        t,
        label: label.into(),
        key: None,
        icon: None,
        kind: Kind::Plain,
        can: Can::Press,
        height: 34.0,
        padding: 14.0,
        font: control(text::BODY_MEDIUM),
    }
}

impl Button<'_> {
    pub fn key(mut self, key: impl Into<String>) -> Self {
        self.key = Some(key.into());
        self
    }

    pub fn icon(mut self, icon: &'static Icon) -> Self {
        self.icon = Some(icon);
        self
    }

    pub fn primary(mut self) -> Self {
        self.kind = Kind::Primary;
        self
    }

    pub fn danger(mut self) -> Self {
        self.kind = Kind::Danger;
        self
    }

    pub fn compact(mut self) -> Self {
        self.height = 26.0;
        self.padding = 10.0;
        self.font = control(text::SMALL_MEDIUM);
        self
    }

    pub fn beside_field(mut self) -> Self {
        self.height = 36.0;
        self
    }

    pub fn busy(mut self, busy: bool) -> Self {
        if busy {
            self.can = Can::Wait;
        }
        self
    }

    pub fn disabled(mut self, disabled: bool) -> Self {
        if disabled {
            self.can = Can::Not(None);
        }
        self
    }

    pub fn blocked(mut self, why: Option<&'static str>) -> Self {
        if why.is_some() {
            self.can = Can::Not(why);
        }
        self
    }

    pub fn on_press<M>(self, handler: impl IntoPressHandler<M>) -> El {
        let t = self.t;
        let (fill, ink, edge, press) = match self.kind {
            Kind::Plain => (t.panel, t.text, Some(t.line_2), t.press),
            Kind::Primary => (t.text, t.bg, None, t.bg.alpha(0.22)),
            Kind::Danger => (t.crit_soft, t.crit_ink, Some(t.crit_edge), t.press),
        };
        let mut body = row()
            .center()
            .gap(7.0)
            .h(self.height)
            .px(self.padding)
            .radius(10.0)
            .children(
                self.icon
                    .map(|drawing| icon(drawing, 14.0).color(ink).offset(0.0, 0.5)),
            )
            .child(say(&*self.label, self.font, ink).nowrap());
        if let Some(edge) = edge {
            body = body.border(1.0, edge);
        }
        let body = match self.can {
            Can::Press => pressable(body, fill, press),
            Can::Wait => body.fill(fill).layer_opacity(0.7).busy(true),
            Can::Not(_) => body.fill(fill).layer_opacity(DIMMED),
        };
        finish(body, self.key, self.label, self.can, handler)
    }
}

#[derive(Clone, Copy)]
enum Frame {
    Back,
    Tool,
    Close,
}

#[must_use]
pub struct IconButton<'a> {
    t: &'a Theme,
    icon: &'static Icon,
    label: String,
    key: Option<String>,
    frame: Frame,
    can: Can,
}

pub fn icon_button<'a>(
    t: &'a Theme,
    icon: &'static Icon,
    label: impl Into<String>,
) -> IconButton<'a> {
    IconButton {
        t,
        icon,
        label: label.into(),
        key: None,
        frame: Frame::Back,
        can: Can::Press,
    }
}

impl IconButton<'_> {
    pub fn key(mut self, key: impl Into<String>) -> Self {
        self.key = Some(key.into());
        self
    }

    pub fn tool(mut self) -> Self {
        self.frame = Frame::Tool;
        self
    }

    pub fn close(mut self) -> Self {
        self.frame = Frame::Close;
        self
    }

    pub fn disabled(mut self, disabled: bool) -> Self {
        if disabled {
            self.can = Can::Not(None);
        }
        self
    }

    pub fn on_press<M>(self, handler: impl IntoPressHandler<M>) -> El {
        let t = self.t;
        let (size, radius, drawn, framed) = match self.frame {
            Frame::Back => (28.0, 8.0, 14.0, true),
            Frame::Tool => (32.0, 9.0, 16.0, true),
            Frame::Close => (26.0, 7.0, 14.0, false),
        };
        let mut body = row().center().size(size, size).radius(radius);
        if framed {
            body = body.border(1.0, t.line);
        }
        let mut drawing = icon(self.icon, drawn).color(t.muted);
        let body = match (self.can, self.frame) {
            (Can::Press, Frame::Back) => {
                pressable(body, Color::TRANSPARENT, t.press).press_color(t.body)
            }
            (Can::Press, _) => {
                drawing = drawing.group_color(t.text).group_motion(HOVER, HOVER);
                pressable(body.hover_group_pointer(), Color::TRANSPARENT, t.press)
                    .hover(t.hover)
                    .hover_motion(HOVER, HOVER)
            }
            _ => body.layer_opacity(DIMMED),
        };
        let tip = self.label.clone();
        finish(body.child(drawing), self.key, self.label, self.can, handler).help(tip)
    }
}

pub(crate) fn veil(radius: f32, press: Color) -> El {
    pressable(el().absolute(0.0, 0.0), Color::TRANSPARENT, press)
        .w_full()
        .h_full()
        .radius(radius)
        .group_press()
}

pub(crate) fn pressable(body: El, fill: Color, press: Color) -> El {
    body.fill(fill)
        .press_fill(cover(fill, press))
        .press_motion(Anim::INSTANT, Anim::INSTANT)
}

fn finish<M>(
    body: El,
    key: Option<String>,
    label: String,
    can: Can,
    handler: impl IntoPressHandler<M>,
) -> El {
    let body = match key {
        Some(key) => body.key(key),
        None => body,
    };
    let button = headless::Button::new(body).label(label).on_press(handler);
    match can {
        Can::Press => button.build(),
        Can::Wait | Can::Not(None) => button.aria_disabled(true).build(),
        Can::Not(Some(why)) => button
            .aria_disabled(true)
            .description(why)
            .build()
            .help(why),
    }
}
