use std::f32::consts::FRAC_PI_2;

use rune::{Color, El, LoopSpec, col, el, row};

use super::card::{card, panel};
use crate::theme::{Theme, lift};

const SWEEP: f64 = 1.3;
const LONGEST: f32 = 200.0;

pub fn bone(t: &Theme, share: f32, height: f32) -> El {
    let clear = Color::TRANSPARENT;
    let shine = el()
        .absolute(-LONGEST, 0.0)
        .w_full()
        .h_full()
        .linear_gradient(
            FRAC_PI_2,
            [(0.0, clear), (0.5, t.text.alpha(0.07)), (1.0, clear)],
        )
        .looping(LoopSpec::slide(SWEEP, [0.0, 0.0], [2.0 * LONGEST, 0.0]));
    el().w_frac(share)
        .h(height)
        .radius(6.0)
        .fill(t.raise)
        .clip_rounded(6.0)
        .a11y_hidden()
        .child(shine)
}

fn waiting(content: El) -> El {
    content.role("progressbar").label("Loading").busy(true)
}

pub fn skeleton_strip(t: &Theme, cells: usize) -> El {
    let cell = |_| {
        col()
            .grow(1.0)
            .flex_basis(0.0)
            .h(86.0)
            .px(16.0)
            .py(14.0)
            .justify_between()
            .fill(t.panel)
            .child(bone(t, 0.48, 10.0))
            .child(bone(t, 0.62, 24.0))
    };
    let strip = row()
        .w_full()
        .gap(1.0)
        .clip_rounded(14.0)
        .children((0..cells).map(cell));
    let edge = lift(row().radius(14.0).fill(t.line), t.card_shadows());
    waiting(edge.child(strip))
}

pub fn skeleton_table(t: &Theme, rows: usize, columns: &[(f32, f32)]) -> El {
    let line = |at: usize| {
        let bones = columns
            .iter()
            .map(|&(room, share)| col().grow(room).flex_basis(0.0).child(bone(t, share, 14.0)));
        let line = row().gap(14.0).px(18.0).py(14.0).children(bones);
        if at + 1 == rows {
            line
        } else {
            line.pb(15.0).border_sides([0.0, 0.0, 1.0, 0.0], t.line)
        }
    };
    waiting(panel(t).radius(12.0).children((0..rows).map(line)))
}

pub fn skeleton_card(t: &Theme, height: f32) -> El {
    waiting(
        card(t)
            .h(height)
            .gap(12.0)
            .child(bone(t, 0.3, 10.0))
            .child(bone(t, 0.4, 24.0)),
    )
}
