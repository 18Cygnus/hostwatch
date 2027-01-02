use std::f32::consts::FRAC_PI_2;

use rune::{Color, El, LoopSpec, col, el, row};

use super::card::card;
use crate::theme::Theme;

const SWEEP: f64 = 1.3;

pub fn bone(t: &Theme, width: f32, height: f32) -> El {
    let clear = Color::TRANSPARENT;
    el().size(width, height)
        .radius(6.0)
        .fill(t.raise)
        .clip_rounded(6.0)
        .a11y_hidden()
        .child(
            el().absolute(0.0, 0.0)
                .size(width, height)
                .linear_gradient(
                    FRAC_PI_2,
                    [(0.0, clear), (0.5, t.text.alpha(0.07)), (1.0, clear)],
                )
                .looping(LoopSpec::slide(SWEEP, [-width, 0.0], [width, 0.0])),
        )
}

fn waiting(content: El) -> El {
    content.role("progressbar").label("Loading").busy(true)
}

pub fn skeleton_strip(t: &Theme, cells: usize) -> El {
    let cell = |at: usize| {
        let cell = col()
            .grow(1.0)
            .flex_basis(0.0)
            .h(86.0)
            .px(16.0)
            .py(14.0)
            .justify_between()
            .child(bone(t, 70.0, 10.0))
            .child(bone(t, 90.0, 24.0));
        if at == 0 {
            cell
        } else {
            cell.border_sides([0.0, 0.0, 0.0, 1.0], t.line)
        }
    };
    waiting(
        t.card(row().radius(14.0).fill(t.panel))
            .children((0..cells).map(cell)),
    )
}

pub fn skeleton_table(t: &Theme, rows: usize, widths: &[f32]) -> El {
    let line = |at: usize| {
        let bones = widths
            .iter()
            .map(|&width| row().grow(1.0).flex_basis(0.0).child(bone(t, width, 14.0)));
        let line = row().gap(14.0).px(18.0).py(14.0).children(bones);
        if at == 0 {
            line
        } else {
            line.border_sides([1.0, 0.0, 0.0, 0.0], t.line)
        }
    };
    waiting(
        t.card(col().radius(12.0).fill(t.panel))
            .children((0..rows).map(line)),
    )
}

pub fn skeleton_card(t: &Theme, height: f32) -> El {
    waiting(
        card(t)
            .h(height)
            .gap(12.0)
            .child(bone(t, 60.0, 10.0))
            .child(bone(t, 90.0, 24.0)),
    )
}
