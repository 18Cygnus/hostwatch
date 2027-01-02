use rune::color::{srgb_decode, srgb_encode};
use rune::{Color, El, Shadow};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Hash)]
pub enum Scheme {
    #[default]
    Hostwatch,
    Github,
    Catppuccin,
    RosePine,
    TokyoNight,
    Gruvbox,
    Solarized,
}

impl Scheme {
    pub const ALL: [Scheme; 7] = [
        Scheme::Hostwatch,
        Scheme::Github,
        Scheme::Catppuccin,
        Scheme::RosePine,
        Scheme::TokyoNight,
        Scheme::Gruvbox,
        Scheme::Solarized,
    ];

    pub const fn id(self) -> &'static str {
        match self {
            Scheme::Hostwatch => "hostwatch",
            Scheme::Github => "github",
            Scheme::Catppuccin => "catppuccin",
            Scheme::RosePine => "rosepine",
            Scheme::TokyoNight => "tokyonight",
            Scheme::Gruvbox => "gruvbox",
            Scheme::Solarized => "solarized",
        }
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Hash)]
pub enum Mode {
    Light,
    #[default]
    Dark,
}

#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Theme {
    pub scheme: Scheme,
    pub mode: Mode,
    pub bg: Color,
    pub side: Color,
    pub panel: Color,
    pub text: Color,
    pub body: Color,
    pub muted: Color,
    pub faint: Color,
    pub accent: Color,
    pub on_accent: Color,
    pub warn: Color,
    pub warn_ink: Color,
    pub crit: Color,
    pub crit_ink: Color,
    pub ok: Color,
    pub seg_ok: Color,
    pub info: Color,
    pub panel_2: Color,
    pub hover: Color,
    pub raise: Color,
    pub line: Color,
    pub line_2: Color,
    pub accent_soft: Color,
    pub press: Color,
    pub warn_soft: Color,
    pub warn_edge: Color,
    pub crit_soft: Color,
    pub crit_edge: Color,
    pub hatch: Color,
    pub pill_bg: Color,
    pub neu_hi: Color,
    pub neu_lo: Color,
    pub neu_edge: Color,
}

impl Theme {
    pub fn new(scheme: Scheme, mode: Mode) -> Theme {
        let [
            bg,
            side,
            panel,
            text,
            body,
            muted,
            faint,
            accent,
            on_accent,
            warn,
            warn_ink,
            crit,
            crit_ink,
            ok,
            seg_ok,
            info,
        ] = palette(scheme, mode).map(Color::srgb);
        let (accent_soft, raise) = match (scheme, mode) {
            (Scheme::Hostwatch, Mode::Light) => (0.08, 0.06),
            (Scheme::Hostwatch, Mode::Dark) => (0.10, 0.07),
            _ => (0.12, 0.07),
        };
        let (neu_hi, neu_lo, neu_edge) = match mode {
            Mode::Dark => (
                Color::WHITE.alpha(0.05),
                Color::BLACK.alpha(0.55),
                Color::WHITE.alpha(0.035),
            ),
            Mode::Light => (
                Color::WHITE.alpha(0.95),
                text.alpha(0.13),
                Color::WHITE.alpha(0.7),
            ),
        };
        Theme {
            scheme,
            mode,
            bg,
            side,
            panel,
            text,
            body,
            muted,
            faint,
            accent,
            on_accent,
            warn,
            warn_ink,
            crit,
            crit_ink,
            ok,
            seg_ok,
            info,
            panel_2: mix(panel, 0.55, bg),
            hover: text.alpha(0.04),
            raise: text.alpha(raise),
            line: text.alpha(0.08),
            line_2: text.alpha(0.14),
            accent_soft: accent.alpha(accent_soft),
            press: text.alpha(0.09),
            warn_soft: warn.alpha(0.12),
            warn_edge: warn.alpha(0.26),
            crit_soft: crit.alpha(0.12),
            crit_edge: crit.alpha(0.30),
            hatch: crit.alpha(0.08),
            pill_bg: mix(crit, 0.08, bg),
            neu_hi,
            neu_lo,
            neu_edge,
        }
    }

    pub fn card_shadows(&self) -> Vec<Shadow> {
        match self.mode {
            Mode::Dark => vec![
                Shadow {
                    spread: 1.0,
                    ..inset_shadow(0.0, 0.0, 0.0, self.line)
                },
                inset_shadow(0.0, 1.0, 0.0, Color::WHITE.alpha(0.03)),
            ],
            Mode::Light => vec![
                ring(1.0, self.line),
                drop_shadow(0.0, 1.0, 2.0, 0.0, Color::BLACK.alpha(0.04)),
                drop_shadow(0.0, 8.0, 20.0, -12.0, Color::BLACK.alpha(0.14)),
            ],
        }
    }

    pub fn raised_shadows(&self) -> Vec<Shadow> {
        vec![
            drop_shadow(-3.0, -3.0, 8.0, 0.0, self.neu_hi),
            drop_shadow(4.0, 4.0, 10.0, 0.0, self.neu_lo),
            inset_shadow(1.0, 1.0, 0.0, self.neu_edge),
        ]
    }

    pub fn groove_shadows(&self) -> Vec<Shadow> {
        vec![
            inset_shadow(2.0, 2.0, 4.0, self.neu_lo),
            inset_shadow(-2.0, -2.0, 4.0, self.neu_hi),
        ]
    }

    pub fn popover_shadows(&self) -> Vec<Shadow> {
        match self.mode {
            Mode::Dark => vec![drop_shadow(0.0, 10.0, 30.0, -12.0, Color::BLACK.alpha(0.6))],
            Mode::Light => vec![
                ring(1.0, self.line),
                drop_shadow(0.0, 10.0, 30.0, -12.0, Color::BLACK.alpha(0.18)),
            ],
        }
    }
}

pub fn lift(el: El, shadows: Vec<Shadow>) -> El {
    shadows.into_iter().fold(el, El::box_shadow)
}

pub fn mix(over: Color, share: f32, under: Color) -> Color {
    let channel =
        |a: f32, b: f32| srgb_decode(srgb_encode(a) * share + srgb_encode(b) * (1.0 - share));
    Color {
        r: channel(over.r, under.r),
        g: channel(over.g, under.g),
        b: channel(over.b, under.b),
        a: 1.0,
    }
}

pub fn composite(over: Color, under: Color) -> Color {
    let a = over.a + under.a * (1.0 - over.a);
    let channel = |top: f32, bottom: f32| {
        let (top, bottom) = (srgb_encode(top), srgb_encode(bottom));
        srgb_decode((top * over.a + bottom * under.a * (1.0 - over.a)) / a)
    };
    if a == 0.0 {
        return Color::TRANSPARENT;
    }
    Color {
        r: channel(over.r, under.r),
        g: channel(over.g, under.g),
        b: channel(over.b, under.b),
        a,
    }
}

pub fn drop_shadow(x: f32, y: f32, blur: f32, spread: f32, color: Color) -> Shadow {
    Shadow {
        x,
        y,
        blur,
        spread,
        color,
        inset: false,
    }
}

pub fn ring(width: f32, color: Color) -> Shadow {
    drop_shadow(0.0, 0.0, 0.0, width, color)
}

pub fn inset_shadow(x: f32, y: f32, blur: f32, color: Color) -> Shadow {
    Shadow {
        inset: true,
        ..drop_shadow(x, y, blur, 0.0, color)
    }
}

#[rustfmt::skip]
const fn palette(scheme: Scheme, mode: Mode) -> [u32; 16] {
    match (scheme, mode) {
        (Scheme::Hostwatch, Mode::Light) => [0xf6f6f7, 0xffffff, 0xffffff, 0x111113, 0x3c3f45, 0x60646c, 0x666872, 0x0f766e, 0xffffff, 0xe8760f, 0xa94c09, 0xe5484d, 0xc4262c, 0x0f766e, 0xd4d5da, 0x2563eb],
        (Scheme::Hostwatch, Mode::Dark) => [0x0b0d10, 0x0e1014, 0x111419, 0xedeef0, 0xc4c8cc, 0x9ba1a6, 0x848b95, 0x2dd4bf, 0x032420, 0xffb224, 0xffca16, 0xff6369, 0xff9592, 0x2dd4bf, 0x3a4049, 0x70b8ff],
        (Scheme::Github, Mode::Light) => [0xf6f8fa, 0xffffff, 0xffffff, 0x1f2328, 0x424a53, 0x656d76, 0x8c959f, 0x0969da, 0xffffff, 0xbf8700, 0x9a6700, 0xcf222e, 0xa40e26, 0x1a7f37, 0xd0d7de, 0x0969da],
        (Scheme::Github, Mode::Dark) => [0x0d1117, 0x010409, 0x161b22, 0xe6edf3, 0xc9d1d9, 0x8d96a0, 0x6e7681, 0x2f81f7, 0xffffff, 0xd29922, 0xe3b341, 0xf85149, 0xff7b72, 0x3fb950, 0x30363d, 0x58a6ff],
        (Scheme::Catppuccin, Mode::Light) => [0xeff1f5, 0xe6e9ef, 0xfbfbfd, 0x4c4f69, 0x5c5f77, 0x6c6f85, 0x8c8fa1, 0x8839ef, 0xffffff, 0xfe640b, 0xc94f08, 0xd20f39, 0xd20f39, 0x40a02b, 0xccd0da, 0x1e66f5],
        (Scheme::Catppuccin, Mode::Dark) => [0x1e1e2e, 0x181825, 0x24243a, 0xcdd6f4, 0xbac2de, 0xa6adc8, 0x7f849c, 0xcba6f7, 0x1e1e2e, 0xfab387, 0xf9e2af, 0xf38ba8, 0xf38ba8, 0xa6e3a1, 0x45475a, 0x89b4fa],
        (Scheme::RosePine, Mode::Light) => [0xfaf4ed, 0xfffaf3, 0xfffaf3, 0x575279, 0x625d80, 0x797593, 0x9893a5, 0xd7827e, 0xffffff, 0xea9d34, 0xb87a1f, 0xb4637a, 0xb4637a, 0x286983, 0xdfdad9, 0x907aa9],
        (Scheme::RosePine, Mode::Dark) => [0x191724, 0x1f1d2e, 0x1f1d2e, 0xe0def4, 0xcfcbe6, 0x908caa, 0x6e6a86, 0xebbcba, 0x191724, 0xf6c177, 0xf6c177, 0xeb6f92, 0xeb6f92, 0x9ccfd8, 0x403d52, 0xc4a7e7],
        (Scheme::TokyoNight, Mode::Light) => [0xe1e2e7, 0xd8d9df, 0xf0f0f4, 0x343b58, 0x4c5375, 0x6172b0, 0x848cb5, 0x2e7de9, 0xffffff, 0xb15c00, 0x965027, 0xf52a65, 0xd1194c, 0x587539, 0xc4c8da, 0x007197],
        (Scheme::TokyoNight, Mode::Dark) => [0x1a1b26, 0x16161e, 0x1f2335, 0xc0caf5, 0xa9b1d6, 0x737aa2, 0x565f89, 0x7aa2f7, 0x16161e, 0xe0af68, 0xe0af68, 0xf7768e, 0xf7768e, 0x9ece6a, 0x3b4261, 0x7dcfff],
        (Scheme::Gruvbox, Mode::Light) => [0xfbf1c7, 0xf2e5bc, 0xf9f5d7, 0x3c3836, 0x504945, 0x665c54, 0x928374, 0x427b58, 0xfbf1c7, 0xb57614, 0xaf3a03, 0x9d0006, 0x9d0006, 0x79740e, 0xd5c4a1, 0x076678],
        (Scheme::Gruvbox, Mode::Dark) => [0x282828, 0x1d2021, 0x32302f, 0xebdbb2, 0xd5c4a1, 0xa89984, 0x7c6f64, 0x8ec07c, 0x1d2021, 0xfe8019, 0xfabd2f, 0xfb4934, 0xfb4934, 0xb8bb26, 0x504945, 0x83a598],
        (Scheme::Solarized, Mode::Light) => [0xfdf6e3, 0xeee8d5, 0xfffbef, 0x073642, 0x566c73, 0x657b83, 0x93a1a1, 0x1f8a82, 0xfdf6e3, 0xb58900, 0x9a7400, 0xdc322f, 0xc0281f, 0x859900, 0xe3dcc6, 0x268bd2],
        (Scheme::Solarized, Mode::Dark) => [0x002b36, 0x00252e, 0x073642, 0xeee8d5, 0x93a1a1, 0x839496, 0x586e75, 0x2aa198, 0x002b36, 0xb58900, 0xd3a62c, 0xdc322f, 0xf0675f, 0x859900, 0x0e4351, 0x268bd2],
    }
}
