use rune::{Color, El, Icon, Shadow, el, icon};

use crate::theme::{Theme, drop_shadow, inset_shadow, lift, mix};

macro_rules! icons {
    ($($name:ident, $id:literal, $width:literal, $body:literal;)*) => {
        $(pub static $name: Icon = Icon {
            name: $id,
            view: 24.0,
            body: concat!(
                "<g fill=\"none\" stroke=\"currentColor\" stroke-width=\"",
                $width,
                "\" stroke-linecap=\"round\" stroke-linejoin=\"round\">",
                $body,
                "</g>"
            ),
        };)*
        pub static ALL: &[&Icon] = &[$(&$name,)* &PAUSE];
    };
}

pub static PAUSE: Icon = Icon {
    name: "pause",
    view: 24.0,
    body: r#"<rect x="6" y="5" width="4" height="14" rx="1.2" fill="currentColor"/><rect x="14" y="5" width="4" height="14" rx="1.2" fill="currentColor"/>"#,
};

pub static TICK: Icon = Icon {
    name: "tick",
    view: 24.0,
    body: r#"<path d="M5 12.5 10 17.5 19 7.5" fill="none" stroke="currentColor" stroke-width="3.5" stroke-linecap="round" stroke-linejoin="round"/>"#,
};

#[rustfmt::skip]
icons! {
    COPY, "copy", "2", r#"<rect x="8" y="8" width="13" height="13" rx="2"/><path d="M4 16a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2"/>"#;
    TODO, "todo", "2", r#"<path d="m3 6 2 2 3-3M3 17l2 2 3-3M12 7h9M12 18h9"/>"#;
    GRID, "grid", "2", r#"<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>"#;
    SIREN, "siren", "2", r#"<path d="M7 18v-6a5 5 0 0 1 10 0v6"/><path d="M5 21h14v-3H5zM12 3v1M4.2 6.2l.8.8M19.8 6.2l-.8.8"/>"#;
    LOGS, "logs", "2", r#"<path d="M4 6h16M4 12h16M4 18h10"/>"#;
    PULSE, "pulse", "2", r#"<path d="M3 12h4l3-8 4 16 3-8h4"/>"#;
    BELLOFF, "belloff", "2", r#"<path d="M8.7 3.6A6 6 0 0 1 18 8c0 4 1 6.4 1.9 7.7M17 17H3s3-2 3-9c0-.5 0-1 .2-1.5"/><path d="M10.3 21a1.9 1.9 0 0 0 3.4 0"/><path d="m2 2 20 20"/>"#;
    BELL, "bell", "2", r#"<path d="M6 8a6 6 0 1 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.9 1.9 0 0 0 3.4 0"/>"#;
    GEAR, "gear", "2", r#"<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M4.9 4.9 7 7M17 17l2.1 2.1M2 12h3M19 12h3M4.9 19.1 7 17M17 7l2.1-2.1"/>"#;
    ARCHIVE, "archive", "2", r#"<path d="M3 4h18v5H3zM5 9v11h14V9M10 13h4"/>"#;
    SERVER, "server", "2", r#"<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.5h.01M7 16.5h.01"/>"#;
    SEARCH, "search", "2", r#"<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>"#;
    TERM, "term", "2", r#"<path d="m5 8 4 4-4 4M12 16h7"/>"#;
    CHEV, "chev", "2.25", r#"<path d="m9 6 6 6-6 6"/>"#;
    BACK, "back", "2.25", r#"<path d="m15 18-6-6 6-6"/>"#;
    DOWN_IN, "downIn", "2", r#"<path d="m15 10 5 5-5 5"/><path d="M4 4v7a4 4 0 0 0 4 4h12"/>"#;
    SLIDERS, "sliders", "2", r#"<path d="M4 6h9M17 6h3M4 12h3M11 12h9M4 18h11M19 18h1"/><circle cx="15" cy="6" r="2"/><circle cx="9" cy="12" r="2"/><circle cx="17" cy="18" r="2"/>"#;
    X, "x", "2", r#"<path d="M18 6 6 18M6 6l12 12"/>"#;
    GRIP, "grip", "2.5", r#"<circle cx="9" cy="6" r="1"/><circle cx="15" cy="6" r="1"/><circle cx="9" cy="12" r="1"/><circle cx="15" cy="12" r="1"/><circle cx="9" cy="18" r="1"/><circle cx="15" cy="18" r="1"/>"#;
    PANEL, "panel", "2", r#"<rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M9.5 4v16"/>"#;
    LAYERS, "layers", "2", r#"<path d="m12 3 9 5-9 5-9-5 9-5z"/><path d="m3 13 9 5 9-5"/>"#;
    UP_LEVEL, "upLevel", "2", r#"<path d="M9 14 4 9l5-5"/><path d="M20 20v-7a4 4 0 0 0-4-4H4"/>"#;
    ARROW, "arrow", "2.25", r#"<path d="M5 12h14M13 6l6 6-6 6"/>"#;
    UP, "up", "2.25", r#"<path d="M12 19V5M6 11l6-6 6 6"/>"#;
    PLAY, "play", "2", r#"<path d="M8 5.5v13l10-6.5z"/>"#;
    PLUS, "plus", "2.25", r#"<path d="M12 5v14M5 12h14"/>"#;
    SUN, "sun", "2", r#"<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/>"#;
    MOON, "moon", "2", r#"<path d="M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z"/>"#;
    CHECK, "check", "3.5", r#"<path d="m5 12 5 5 9-10"/>"#;
    CARET, "caret", "2.5", r#"<path d="m6 9 6 6 6-6"/>"#;
    CARET_UP, "caretUp", "2.5", r#"<path d="m6 15 6-6 6 6"/>"#;
    WARN, "warn", "2.25", r#"<path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z"/><path d="M12 9.5v4M12 17h.01"/>"#;
    CRIT, "crit", "2.25", r#"<circle cx="12" cy="12" r="9"/><path d="m15 9-6 6M9 9l6 6"/>"#;
    WAITING, "waiting", "2.25", r#"<circle cx="12" cy="12" r="9" stroke-dasharray="4 3.1"/>"#;
    UNSET, "unset", "2.25", r#"<circle cx="12" cy="12" r="9" stroke-dasharray="4 3.1"/><path d="M12 8v5M12 16h.01"/>"#;
    OK, "ok", "2.25", r#"<circle cx="12" cy="12" r="9"/><path d="m8.5 12 2.5 2.5 5-5"/>"#;
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum Severity {
    Ok,
    Warn,
    Crit,
}

impl Severity {
    pub const fn color(self, t: &Theme) -> Color {
        match self {
            Severity::Ok => t.ok,
            Severity::Warn => t.warn,
            Severity::Crit => t.crit,
        }
    }

    pub const fn icon(self) -> &'static Icon {
        match self {
            Severity::Ok => &OK,
            Severity::Warn => &WARN,
            Severity::Crit => &CRIT,
        }
    }
}

pub fn severity(t: &Theme, severity: Severity, size: f32, says: &str) -> El {
    icon(severity.icon(), size)
        .color(severity.color(t))
        .role("img")
        .label(says)
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Hash)]
pub enum LogoColour {
    #[default]
    Accent,
    Colorway,
}

pub static MARK: Icon = Icon {
    name: "hostwatch",
    view: 256.0,
    body: r#"<path transform="translate(128 128) scale(.7027) translate(-128 -128)" fill="currentColor" d="M17.8 208.51C17.8 201.77 17.98 195.02 18.34 188.28C18.71 181.55 19.25 174.82 19.98 168.11C20.7 161.4 21.61 154.72 22.69 148.05C23.78 141.39 25.05 134.75 26.51 128.14C27.97 121.52 29.62 114.93 31.52 108.33C33.42 101.74 35.55 95.14 38.08 88.51C40.6 81.88 43.51 75.19 47.14 68.5C50.77 61.81 55.14 55.08 60.81 48.72C66.49 42.36 73.55 36.35 82.22 32.01C90.89 27.67 101.24 25.18 111.66 25.78C122.08 26.39 132.25 30.22 140.2 35.44C148.15 40.67 153.92 46.85 158.59 52.18C163.26 57.51 167.27 62.47 171.08 66.94C174.9 71.4 177.92 74.45 180.34 76.06C182.75 77.67 184.79 78.42 188.74 78.91C192.68 79.4 198.75 79.36 205.1 79.36L216.4 79.36A21.8 21.8 0 0 1 216.4 122.96L205.1 122.96C198.75 122.96 192.05 123.25 183.38 122.17C174.71 121.1 164.36 117.79 156.2 112.36C148.03 106.93 142.38 100.46 137.94 95.26C133.5 90.06 129.5 85.14 125.8 80.91C122.09 76.68 118.93 73.63 116.25 71.87C113.58 70.12 111.41 69.44 109.14 69.31C106.87 69.18 104.43 69.65 101.73 71C99.03 72.35 96.13 74.61 93.35 77.74C90.56 80.87 87.89 84.82 85.46 89.3C83.03 93.78 80.82 98.77 78.83 104.02C76.83 109.26 75.04 114.77 73.42 120.39C71.8 126.01 70.36 131.75 69.08 137.54C67.8 143.34 66.68 149.19 65.72 155.07C64.76 160.95 63.96 166.87 63.32 172.8C62.68 178.73 62.2 184.67 61.88 190.63C61.56 196.58 61.4 202.55 61.4 208.51A21.8 21.8 0 0 1 17.8 208.51Z"/>"#,
};

pub static MARK_SMALL: Icon = Icon {
    name: "hostwatch-16",
    view: 256.0,
    body: r#"<path fill="currentColor" d="M32 200C32 194.01 32.18 188 32.52 182.02C32.86 176.04 33.39 170.06 34.09 164.1C34.78 158.13 35.65 152.19 36.69 146.27C37.73 140.36 38.94 134.45 40.34 128.57C41.74 122.31 43.32 116.04 45.15 109.75C46.97 103.45 49.02 97.15 51.45 90.8C53.89 84.45 56.69 78.14 60.22 72.09C63.74 66.03 68 59.89 73.57 54.06C79.15 48.22 85.17 42.66 92.45 38.61C99.73 34.57 108.47 32.21 117.29 32.77C126.11 33.31 134.73 36.9 141.41 41.75C148.09 46.6 152.88 52.29 156.66 57.09C160.45 61.87 163.63 66.25 166.63 70.14C169.62 74.04 171.85 76.48 173.39 77.63C174.93 78.76 175.97 79.23 178.78 79.62C181.59 80.01 186.37 80 191.41 80L200 80A24 24 0 0 1 200 128L191.41 128C186.37 128 180.99 128.27 173.78 127.23C166.56 126.17 157.77 122.82 150.91 117.38C144.04 111.95 139.4 105.58 135.84 100.64C132.27 95.69 129.1 91.05 126.22 87.16C123.35 83.28 121.01 80.68 119.25 79.35C117.48 78.06 116.28 77.7 115.01 77.62C113.75 77.54 112.33 77.81 110.57 78.79C108.82 79.76 106.79 81.59 104.76 84.28C102.73 86.96 100.72 90.48 98.86 94.52C97 98.56 95.29 103.13 93.73 107.95C92.18 112.78 90.76 117.88 89.49 123.09C88.22 128.29 87.08 133.27 86.06 138.3C85.06 143.34 84.17 148.42 83.42 153.54C82.66 158.65 82.02 163.79 81.51 168.94C81.01 174.1 80.63 179.27 80.38 184.45C80.13 189.63 80 194.81 80 200A24 24 0 0 1 32 200Z"/>"#,
};

pub const LOGO_ANGLE: f32 = 160.0;

pub fn logo_stops(t: &Theme) -> [(f32, Color); 9] {
    let (from, to) = (
        mix(t.accent, 0.6, Color::WHITE).to_oklab(),
        t.accent.to_oklab(),
    );
    std::array::from_fn(|step| {
        let at = step as f32 / 8.0;
        let lane = |i: usize| from[i] + (to[i] - from[i]) * at;
        (at, Color::from_oklab([lane(0), lane(1), lane(2), 1.0]))
    })
}

pub fn logo_shadows(t: &Theme) -> Vec<Shadow> {
    vec![
        inset_shadow(0.0, 1.0, 0.0, Color::WHITE.alpha(0.35)),
        drop_shadow(0.0, 4.0, 12.0, -4.0, t.accent.alpha(0.6)),
    ]
}

pub fn logo(t: &Theme, colour: LogoColour) -> El {
    tile(t, colour, &MARK, 28.0, 8.0)
}

pub fn logo_small(t: &Theme, colour: LogoColour) -> El {
    tile(t, colour, &MARK_SMALL, 16.0, 4.0)
}

fn tile(t: &Theme, colour: LogoColour, mark: &'static Icon, size: f32, radius: f32) -> El {
    let tile = el().size(size, size).radius(radius);
    match colour {
        LogoColour::Accent => lift(tile, logo_shadows(t))
            .linear_gradient(LOGO_ANGLE.to_radians(), logo_stops(t))
            .child(icon(mark, size).color(t.on_accent)),
        LogoColour::Colorway => tile
            .fill(t.panel)
            .border(1.0, t.line_2)
            .child(icon(mark, size).color(t.accent)),
    }
}
