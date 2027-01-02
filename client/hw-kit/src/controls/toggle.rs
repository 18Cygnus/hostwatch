use rune::{Color, El, el, icon, row};
use rune_headless as headless;

use super::DIMMED;
use super::button::pressable;
use crate::icons;
use crate::motion::{HOVER, KNOB, TRACK};
use crate::text::{self, num, prose, say};
use crate::theme::{Scheme, Theme, drop_shadow};

#[must_use]
pub struct Switch<'a> {
    t: &'a Theme,
    label: String,
    on: bool,
    key: Option<String>,
    blocked: Option<&'static str>,
}

pub fn switch(t: &Theme, label: impl Into<String>, on: bool) -> Switch<'_> {
    Switch {
        t,
        label: label.into(),
        on,
        key: None,
        blocked: None,
    }
}

impl Switch<'_> {
    pub fn key(mut self, key: impl Into<String>) -> Self {
        self.key = Some(key.into());
        self
    }

    pub fn blocked(mut self, why: Option<&'static str>) -> Self {
        self.blocked = why;
        self
    }

    pub fn on_toggle<S: 'static>(self, toggle: impl Fn(&mut S) + 'static) -> El {
        let Switch { t, on, .. } = self;
        let lit = el()
            .absolute(0.0, 0.0)
            .w_full()
            .h_full()
            .radius(9.0)
            .opacity(if on { 1.0 } else { 0.0 })
            .opacity_motion(TRACK);
        let knob = el()
            .key("knob")
            .absolute(if on { 14.0 } else { 2.0 }, 2.0)
            .size(14.0, 14.0)
            .radius(7.0)
            .fill(Color::WHITE)
            .box_shadow(drop_shadow(0.0, 1.0, 2.0, 0.0, Color::BLACK.alpha(0.25)));
        let track = el().size(30.0, 18.0).radius(9.0);
        let mut track = match self.blocked {
            None => {
                let lit = pressable(lit, t.accent, Color::BLACK.alpha(0.2)).group_press();
                pressable(track, t.line_2, t.press)
                    .press_group()
                    .child(lit)
                    .child(knob.frame_motion(KNOB))
            }
            Some(_) => {
                let fill = if on { t.accent } else { t.line_2 };
                el().layer_opacity(DIMMED)
                    .child(track.fill(fill).child(knob))
            }
        };
        if let Some(key) = self.key {
            track = track.key(key);
        }
        let control = headless::Switch::new(on, track)
            .label(self.label)
            .aria_disabled(self.blocked.is_some())
            .on_toggle_tx(move |s: &mut S, tx| {
                if tx.press_point().is_none() {
                    tx.instant();
                }
                toggle(s);
            });
        match self.blocked {
            Some(why) => control.build().help(why),
            None => control.build(),
        }
    }
}

#[must_use]
pub struct Checkbox<'a> {
    t: &'a Theme,
    label: String,
    on: bool,
    key: Option<String>,
    disabled: bool,
}

pub fn checkbox(t: &Theme, label: impl Into<String>, on: bool) -> Checkbox<'_> {
    Checkbox {
        t,
        label: label.into(),
        on,
        key: None,
        disabled: false,
    }
}

impl Checkbox<'_> {
    pub fn key(mut self, key: impl Into<String>) -> Self {
        self.key = Some(key.into());
        self
    }

    pub fn disabled(mut self, disabled: bool) -> Self {
        self.disabled = disabled;
        self
    }

    pub fn on_toggle<S: 'static>(self, toggle: impl Fn(&mut S) + 'static) -> El {
        let Checkbox { t, on, .. } = self;
        let frame = row()
            .center()
            .size(16.0, 16.0)
            .radius(5.0)
            .instant_changes()
            .focus_ring(2.0, 2.0, t.accent);
        let frame = if on {
            pressable(frame, t.accent, Color::BLACK.alpha(0.2))
                .child(icon(&icons::TICK, 12.0).color(t.on_accent))
        } else {
            pressable(frame.border(1.0, t.faint), t.bg, t.press).press_border(t.body)
        };
        let frame = if self.disabled {
            frame.layer_opacity(0.4)
        } else {
            frame.group_press()
        };
        let mut body = row()
            .items_center()
            .gap(9.0)
            .press_group()
            .no_focus_ring()
            .child(frame)
            .child(prose(&*self.label, text::BODY, t.body).shrink());
        if let Some(key) = self.key {
            body = body.key(key);
        }
        headless::Checkbox::new(on, body)
            .label(self.label)
            .disabled(self.disabled)
            .on_toggle(toggle)
            .build()
    }
}

#[must_use]
pub struct Chip<'a> {
    t: &'a Theme,
    label: String,
    on: bool,
    key: Option<String>,
    count: Option<usize>,
}

pub fn chip(t: &Theme, label: impl Into<String>, on: bool) -> Chip<'_> {
    Chip {
        t,
        label: label.into(),
        on,
        key: None,
        count: None,
    }
}

impl Chip<'_> {
    pub fn key(mut self, key: impl Into<String>) -> Self {
        self.key = Some(key.into());
        self
    }

    pub fn count(mut self, count: usize) -> Self {
        self.count = Some(count);
        self
    }

    pub fn on_toggle<S: 'static>(self, toggle: impl Fn(&mut S) + 'static) -> El {
        let Chip { t, on, .. } = self;
        let count_ink = match t.scheme {
            Scheme::Hostwatch => t.accent,
            _ => t.accent.alpha(0.75),
        };
        let (fill, edge, ink, count_ink) = if on {
            (t.accent_soft, t.accent.alpha(0.4), t.accent, count_ink)
        } else {
            (Color::TRANSPARENT, t.line_2, t.muted, t.faint)
        };
        let word = say(&*self.label, text::SMALL_MEDIUM, ink).nowrap();
        let count = self.count.map(|n| {
            let count = say(n.to_string(), num(text::META_MEDIUM), count_ink);
            if on {
                count
            } else {
                count.group_press().press_color(t.body)
            }
        });
        let mut body = pressable(row(), fill, t.press)
            .items_center()
            .gap(6.0)
            .h(28.0)
            .px(11.0)
            .radius(14.0)
            .border(1.0, edge)
            .hover_group_pointer()
            .press_group()
            .child(if on {
                word
            } else {
                word.group_color(t.text).group_motion(HOVER, HOVER)
            })
            .children(count);
        if let Some(key) = self.key {
            body = body.key(key);
        }
        let name = match self.count {
            Some(count) => format!("{} {count}", self.label),
            None => self.label,
        };
        headless::Toggle::new(on, body)
            .label(name)
            .on_toggle(toggle)
            .build()
    }
}
