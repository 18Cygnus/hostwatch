use rune::{Align, Color, El, Icon, IntoPressHandler, LiveRegion, Span, col, icon, row};

use super::card::panel;
use crate::controls::button;
use crate::icons::{Severity, severity};
use crate::text::{self, prose, say};
use crate::theme::{Theme, mix};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum Tone {
    Info,
    Warn,
    Crit,
}

pub fn empty(
    t: &Theme,
    drawing: Option<&'static Icon>,
    title: &str,
    words: &str,
    action: Option<El>,
) -> El {
    let tile = drawing.map(|drawing| {
        panel(t)
            .center()
            .size(48.0, 48.0)
            .mb(16.0)
            .child(icon(drawing, 22.0).color(t.accent))
    });
    col()
        .items_center()
        .max_w(440.0)
        .children(tile)
        .child(
            say(title, text::EMPTY_TITLE, t.text)
                .role("heading")
                .level(2),
        )
        .child(
            prose(words, text::LEAD, t.muted)
                .mt(8.0)
                .w_full()
                .align(Align::Center),
        )
        .children(action.map(|action| action.mt(16.0)))
}

fn sentence(lead: &str, rest: &str, lead_ink: Color, weight: f32) -> (String, Span) {
    let gap = if lead.is_empty() || rest.is_empty() {
        ""
    } else {
        " "
    };
    let words = format!("{lead}{gap}{rest}");
    (
        words,
        Span::new(0, lead.len()).weight(weight).color(lead_ink),
    )
}

pub fn notice(t: &Theme, tone: Tone, lead: &str, words: &str) -> El {
    let (fill, edge, ink, lead_ink, weight) = match tone {
        Tone::Info => (t.raise, t.line, t.body, t.text, 500.0),
        Tone::Warn => (t.warn_soft, t.warn_edge, t.warn_ink, t.warn_ink, 600.0),
        Tone::Crit => (t.crit_soft, t.crit_edge, t.crit_ink, t.crit_ink, 600.0),
    };
    let (radius, font) = match tone {
        Tone::Info => (10.0, text::HINT),
        Tone::Warn | Tone::Crit => (9.0, text::ALERT),
    };
    let (words, span) = sentence(lead, words, lead_ink, weight);
    let notice = row()
        .w_full()
        .px(12.0)
        .py(10.0)
        .radius(radius)
        .fill(fill)
        .border(1.0, edge)
        .child(prose(words, font, ink).spans(vec![span]).w_full());
    match tone {
        Tone::Crit => notice.role("alert"),
        _ => notice,
    }
}

#[must_use]
pub struct Banner<'a> {
    t: &'a Theme,
    tone: Tone,
    lead: &'a str,
    words: &'a str,
    action: &'a str,
    key: &'static str,
}

pub fn banner<'a>(
    t: &'a Theme,
    tone: Tone,
    lead: &'a str,
    words: &'a str,
    (key, action): (&'static str, &'a str),
) -> Banner<'a> {
    Banner {
        t,
        tone,
        lead,
        words,
        action,
        key,
    }
}

impl Banner<'_> {
    pub fn on_press<M>(self, handler: impl IntoPressHandler<M>) -> El {
        let t = self.t;
        let (fill, edge, mark) = match self.tone {
            Tone::Info => (t.panel_2, t.line, None),
            Tone::Warn => (mix(t.warn, 0.11, t.bg), t.warn_edge, Some(Severity::Warn)),
            Tone::Crit => (mix(t.crit, 0.11, t.bg), t.crit_edge, Some(Severity::Crit)),
        };
        let button = button(t, self.action).key(self.key).compact().ink(t.body);
        let font = match self.tone {
            Tone::Crit => text::CONTROL_MEDIUM,
            _ => text::CONTROL,
        };
        let button = match self.tone {
            Tone::Crit => button.primary(),
            _ => button,
        };
        let (words, span) = sentence(self.lead, self.words, t.text, 600.0);
        row()
            .role("status")
            .live_region(LiveRegion::Polite)
            .w_full()
            .items_center()
            .gap(8.0)
            .px(24.0)
            .py(8.0)
            .fill(fill)
            .border_sides([1.0, 0.0, 0.0, 0.0], edge)
            .border_layout()
            .children(mark.map(|mark| {
                severity(
                    t,
                    mark,
                    14.0,
                    if mark == Severity::Crit {
                        "Down"
                    } else {
                        "Warning"
                    },
                )
            }))
            .child(
                prose(words, text::flowing(font), t.body)
                    .spans(vec![span])
                    .grow(1.0)
                    .flex_basis(0.0),
            )
            .child(button.on_press(handler))
    }
}
