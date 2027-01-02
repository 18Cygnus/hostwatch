use rune::{El, col, row};

use crate::icons::{Severity, severity};
use crate::text::{self, caps, mono, prose, say};
use crate::theme::Theme;

pub fn card(t: &Theme) -> El {
    t.card(col().padding(16.0).radius(14.0).fill(t.panel))
}

pub fn raised(t: &Theme) -> El {
    t.raised(col().radius(14.0).fill(t.bg))
}

pub struct Stat {
    pub label: &'static str,
    pub value: String,
    pub unit: &'static str,
    pub severity: Severity,
}

pub fn number_strip(t: &Theme, stats: impl IntoIterator<Item = Stat>) -> El {
    let cells = stats.into_iter().enumerate().map(|(at, stat)| {
        let marked = stat.severity != Severity::Ok;
        let ink = if marked && stat.value != "0" {
            stat.severity.color(t)
        } else {
            t.text
        };
        let head = row()
            .items_center()
            .gap(6.0)
            .h(14.0)
            .children(marked.then(|| severity(t, stat.severity, 12.0)))
            .child(caps(stat.label, text::CAPS, t.faint).nowrap());
        let mut value = row()
            .items_baseline()
            .gap(5.0)
            .child(say(stat.value, text::STAT, ink).nowrap());
        if !stat.unit.is_empty() {
            value = value.child(say(stat.unit, unit_font(), t.faint).nowrap());
        }
        let cell = col()
            .grow(1.0)
            .flex_basis(0.0)
            .min_w(0.0)
            .gap(10.0)
            .pt(16.0)
            .px(20.0)
            .pb(18.0)
            .child(head)
            .child(value);
        if at == 0 {
            cell
        } else {
            cell.border_sides([0.0, 0.0, 0.0, 1.0], t.line)
        }
    });
    raised(t).child(row().children(cells))
}

const fn unit_font() -> rune::TextStyle {
    text::SMALL_MEDIUM.tracking(0.0)
}

pub struct Reading {
    pub label: &'static str,
    pub value: String,
    pub unit: &'static str,
    pub hint: String,
    pub warns: bool,
}

pub fn reading_card(t: &Theme, reading: Reading) -> El {
    let (ink, quiet) = if reading.warns {
        (t.warn_ink, t.warn_ink)
    } else {
        (t.text, t.muted)
    };
    let value = row()
        .items_baseline()
        .h(30.0)
        .mt(12.0)
        .mb(6.0)
        .child(say(reading.value, text::READING, ink).nowrap());
    let value = match reading.unit {
        "" => value,
        "%" => {
            let percent = mono(text::READING.tracking(0.0));
            let percent = rune::TextStyle {
                size: 26.0,
                ..percent
            };
            value.child(say("%", percent, ink).ml(1.0))
        }
        unit => value.child(
            say(unit, text::BODY_MEDIUM.tracking(0.0), t.faint)
                .nowrap()
                .ml(6.0),
        ),
    };
    card(t)
        .child(caps(reading.label, text::CAPS.lh(15.0), t.faint).nowrap())
        .child(value)
        .child(prose(reading.hint, text::HINT, quiet))
}
