use rune::{Color, Current, El, IntoPressHandler, col, el, row};
use rune_headless as headless;

use crate::controls::pressable;
use crate::motion::ROW;
use crate::text::{self, caps, prose, say};
use crate::theme::Theme;

pub fn section_head(t: &Theme, title: &str) -> El {
    row().pt(16.0).px(10.0).pb(6.0).child(
        caps(title, text::CAPS, t.faint)
            .nowrap()
            .role("heading")
            .level(3),
    )
}

pub fn group_head(t: &Theme, title: &str, note: &str) -> El {
    row()
        .items_baseline()
        .gap(10.0)
        .pt(16.0)
        .px(28.0)
        .pb(6.0)
        .child(
            caps(title, text::CAPS_STRONG, t.body)
                .nowrap()
                .role("heading")
                .level(3),
        )
        .child(say(note, text::SMALL, t.faint).truncate().shrink())
}

pub fn page_head(t: &Theme, title: &str, words: &str, action: Option<El>) -> El {
    row()
        .w_full()
        .items_end()
        .justify_between()
        .gap(16.0)
        .child(
            col()
                .gap(6.0)
                .min_w(0.0)
                .shrink()
                .child(
                    say(title, text::PAGE_TITLE, t.text)
                        .role("heading")
                        .level(1),
                )
                .child(prose(words, text::BODY, t.muted)),
        )
        .children(action)
}

pub fn name_button<M>(t: &Theme, name: &str, key: &str, handler: impl IntoPressHandler<M>) -> El {
    headless::Button::new(
        row()
            .key(key)
            .radius(4.0)
            .child(say(name, text::BODY_MEDIUM, t.text).truncate()),
    )
    .label(name)
    .on_press(handler)
    .build()
}

#[must_use]
pub struct ListRow<'a> {
    t: &'a Theme,
    name: String,
    key: Option<String>,
    current: bool,
    holds_controls: bool,
    content: El,
}

pub fn list_row(t: &Theme, name: impl Into<String>, content: El) -> ListRow<'_> {
    ListRow {
        t,
        name: name.into(),
        key: None,
        current: false,
        holds_controls: false,
        content,
    }
}

impl ListRow<'_> {
    pub fn key(mut self, key: impl Into<String>) -> Self {
        self.key = Some(key.into());
        self
    }

    pub fn current(mut self, current: bool) -> Self {
        self.current = current;
        self
    }

    pub fn holds_controls(mut self) -> Self {
        self.holds_controls = true;
        self
    }

    pub fn on_press<M>(self, handler: impl IntoPressHandler<M>) -> El {
        let t = self.t;
        let mut body = pressable(
            row(),
            if self.current {
                t.accent_soft
            } else {
                Color::TRANSPARENT
            },
            t.press,
        )
        .w_full()
        .h(50.0)
        .px(28.0)
        .gap(14.0)
        .items_center()
        .press_group()
        .border_sides([0.0, 0.0, 1.0, 0.0], t.line)
        .border_layout();
        body = if self.current {
            let mark = el().absolute(0.0, 0.0).w(2.0).h_full().fill(t.accent);
            body.child(mark)
        } else {
            body.hover(t.hover).hover_motion(ROW, ROW)
        };
        if let Some(key) = self.key {
            body = body.key(key);
        }
        let body = body.child(self.content.grow(1.0).min_w(0.0));
        if self.holds_controls {
            return body.focusable(false).on_press(handler);
        }
        let row = headless::Button::new(body.focus_ring(2.0, -2.0, t.accent))
            .label(self.name)
            .on_press(handler)
            .build();
        if self.current {
            row.current(Current::True)
        } else {
            row
        }
    }
}
