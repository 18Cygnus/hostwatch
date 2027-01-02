pub mod blocks;
pub mod controls;
pub mod icons;
pub mod motion;
pub mod text;
pub mod theme;

use rune::{App, AppSpec, Cursor, Cx, El, FontSmoothing, col};

pub use theme::{Mode, Scheme, Theme};

pub static FONTS: &[&[u8]] = &[
    include_bytes!("../fonts/Geist.ttf"),
    include_bytes!("../fonts/JetBrainsMono.ttf"),
];

pub fn app<S: 'static>(spec: AppSpec<S>) -> App<S> {
    App::new(AppSpec {
        fonts: FONTS,
        families: (text::SANS, text::MONO),
        ..spec
    })
    .font_smoothing(FontSmoothing::Hinted)
    .tab_visits_controls(true)
}

pub fn page<S: 'static>(t: &Theme, cx: &mut Cx<S>) -> El {
    cx.foreground(t.text);
    cx.focus_ring(2.0, 2.0, t.accent);
    cx.press_cursor(Cursor::Pointer);
    cx.disabled_cursor(Cursor::NotAllowed);
    cx.help_look(controls::tooltip(t));
    cx.press_on_return();
    cx.tab_into_view();
    col().w_full().h_full().fill(t.bg)
}
