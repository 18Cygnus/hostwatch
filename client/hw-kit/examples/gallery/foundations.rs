use hw_kit::icons::{self, LogoColour};
use hw_kit::text::{self, say};
use hw_kit::{Mode, Scheme, Theme};
use rune::{Color, El, col, el, icon, row};

use crate::Gallery;

fn wrap() -> El {
    row().flex_wrap().gap(12.0)
}

pub fn colours(_: &Gallery, t: &Theme) -> El {
    let own = swatches(t);
    let others = Scheme::ALL.into_iter().map(|scheme| {
        let strip = |mode| {
            let t = Theme::new(scheme, mode);
            let inks = [t.text, t.muted, t.accent, t.warn, t.crit, t.ok, t.info];
            let dots = inks.map(|ink| el().size(12.0, 12.0).radius(6.0).fill(ink));
            row()
                .items_center()
                .gap(5.0)
                .px(10.0)
                .h(32.0)
                .radius(9.0)
                .fill(t.bg)
                .children(dots)
        };
        col()
            .gap(6.0)
            .child(say(scheme.id(), text::META, t.muted))
            .child(strip(Mode::Dark))
            .child(strip(Mode::Light))
    });
    col().gap(20.0).child(own).child(wrap().children(others))
}

fn swatches(t: &Theme) -> El {
    let all: [(&str, Color); 29] = [
        ("bg", t.bg),
        ("side", t.side),
        ("panel", t.panel),
        ("panel-2", t.panel_2),
        ("text", t.text),
        ("body", t.body),
        ("muted", t.muted),
        ("faint", t.faint),
        ("accent", t.accent),
        ("on-accent", t.on_accent),
        ("accent-soft", t.accent_soft),
        ("warn", t.warn),
        ("warn-ink", t.warn_ink),
        ("warn-soft", t.warn_soft),
        ("warn-edge", t.warn_edge),
        ("crit", t.crit),
        ("crit-ink", t.crit_ink),
        ("crit-soft", t.crit_soft),
        ("crit-edge", t.crit_edge),
        ("ok", t.ok),
        ("seg-ok", t.seg_ok),
        ("info", t.info),
        ("hover", t.hover),
        ("raise", t.raise),
        ("press", t.press),
        ("line", t.line),
        ("line-2", t.line_2),
        ("hatch", t.hatch),
        ("pill-bg", t.pill_bg),
    ];
    wrap().children(all.map(|(name, colour)| {
        col()
            .w(72.0)
            .gap(5.0)
            .child(
                el().w_full()
                    .h(36.0)
                    .radius(8.0)
                    .fill(colour)
                    .border(1.0, t.line),
            )
            .child(say(name, text::TINY, t.muted))
    }))
}

pub fn text_styles(_: &Gallery, t: &Theme) -> El {
    wrap().children(text::ALL.iter().map(|(name, style)| {
        let sample = match *name {
            "STAT" | "READING" | "PERCENT" | "RULE_TITLE" | "HOST_TITLE" => "84.2%",
            _ => "web-1 · 84.2% in 3 min",
        };
        col()
            .w(290.0)
            .gap(4.0)
            .child(say(*name, text::TINY, t.faint))
            .child(say(sample, *style, t.text))
    }))
}

pub fn icon_set(_: &Gallery, t: &Theme) -> El {
    wrap().children(icons::ALL.iter().map(|drawing| {
        col()
            .w(64.0)
            .items_center()
            .gap(6.0)
            .child(
                row()
                    .items_center()
                    .gap(8.0)
                    .child(icon(*drawing, 14.0).color(t.muted))
                    .child(icon(*drawing, 16.0).color(t.text))
                    .child(icon(*drawing, 22.0).color(t.accent)),
            )
            .child(say(drawing.name, text::TINY, t.muted))
    }))
}

pub fn logos(_: &Gallery, t: &Theme) -> El {
    wrap().items_center().children(
        [LogoColour::Accent, LogoColour::Colorway]
            .into_iter()
            .flat_map(|colour| [icons::logo(t, colour), icons::logo_small(t, colour)]),
    )
}
