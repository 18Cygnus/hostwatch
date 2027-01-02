use rune::{El, HelpLook, Side, el, row};

use crate::text::{self, control, flowing, num, say};
use crate::theme::{Mode, Theme};

pub fn badge(t: &Theme, count: usize) -> El {
    row()
        .center()
        .min_w(20.0)
        .h(18.0)
        .px(6.0)
        .radius(9.0)
        .fill(t.crit_soft)
        .child(say(
            count.to_string(),
            control(num(text::TINY_STRONG)),
            t.crit_ink,
        ))
}

pub fn tag(t: &Theme, word: impl Into<String>) -> El {
    row()
        .px(6.0)
        .py(2.0)
        .radius(6.0)
        .fill(t.raise)
        .child(say(word, text::TINY_MEDIUM, t.muted).nowrap())
}

pub fn key_cap(t: &Theme, key: impl Into<String>) -> El {
    row()
        .px(5.0)
        .py(1.0)
        .radius(4.0)
        .border(1.0, t.line_2)
        .child(say(key, text::KEY, t.faint))
}

pub fn divider(t: &Theme) -> El {
    el().w_full().h(1.0).fill(t.line).a11y_hidden()
}

pub fn vertical_divider(t: &Theme) -> El {
    el().w(1.0).h_full().fill(t.line).a11y_hidden()
}

pub fn tooltip(t: &Theme) -> HelpLook {
    HelpLook::system(t.mode == Mode::Dark)
        .fill(t.text)
        .ink(t.bg)
        .ring(0.0, t.text)
        .radius(8.0)
        .padding(9.0, 6.0)
        .font(flowing(text::SMALL_MEDIUM).lh(12.0 * 1.3))
        .gap(8.0)
        .delay(0.5)
        .skip_delay(0.4)
        .on_focus(true)
        .fade(0.125, 0.125, 0.97)
        .side(Side::Right)
}
