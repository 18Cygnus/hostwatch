use crate::theme::Theme;
use rune::{Color, El, TextCase, TextStyle, TextWrap, text};

pub const SANS: &str = "Geist";
pub const MONO: &str = "JetBrains Mono";

const FLOWING: f32 = -0.065;

const fn sans(size: f32, weight: f32) -> TextStyle {
    TextStyle::new(size, weight).lh((size * 1.005).round() + (size * 0.295).round())
}

const fn flow(size: f32, weight: f32) -> TextStyle {
    flowing(sans(size, weight))
}

const fn spaced(size: f32, weight: f32, em: f32) -> TextStyle {
    sans(size, weight).tracking(em * size)
}

const fn figures(size: f32, em: f32) -> TextStyle {
    mono(spaced(size, 500.0, em))
}

pub const fn flowing(style: TextStyle) -> TextStyle {
    style.tracking(FLOWING)
}

pub const fn control(style: TextStyle) -> TextStyle {
    style.tracking(0.0)
}

pub const fn num(style: TextStyle) -> TextStyle {
    style.features("'tnum' 1")
}

pub const fn mono(style: TextStyle) -> TextStyle {
    num(style).mono()
}

pub const fn code(style: TextStyle) -> TextStyle {
    TextStyle {
        size: style.size * 0.92,
        ..mono(style)
    }
}

macro_rules! styles {
    ($($name:ident = $style:expr;)*) => {
        $(pub const $name: TextStyle = $style;)*
        pub static ALL: &[(&str, TextStyle)] = &[$((stringify!($name), $name),)*];
    };
}

styles! {
    CAPS = spaced(10.5, 500.0, 0.1);
    CAPS_STRONG = spaced(10.5, 600.0, 0.1);
    FIELD_CAPS = spaced(11.0, 600.0, 0.08);
    GROUP_CAPS = spaced(10.0, 600.0, 0.08);
    KEY = mono(flow(10.5, 400.0));
    TINY = flow(11.0, 400.0);
    TINY_MEDIUM = sans(11.0, 500.0);
    TINY_STRONG = flow(11.0, 600.0);
    META = flow(11.5, 400.0);
    META_MEDIUM = sans(11.5, 500.0);
    CODE = mono(META.lh(17.825));
    SMALL = flow(12.0, 400.0);
    SMALL_MEDIUM = sans(12.0, 500.0);
    SMALL_STRONG = flow(12.0, 600.0);
    HINT = SMALL.lh(18.0);
    ALERT = SMALL.lh(17.4);
    CONTROL = sans(12.5, 400.0);
    CONTROL_MEDIUM = sans(12.5, 500.0);
    CONTROL_STRONG = flow(12.5, 600.0);
    BODY = flow(13.0, 400.0);
    BODY_MEDIUM = sans(13.0, 500.0);
    BODY_STRONG = flow(13.0, 600.0);
    ROW_NAME = spaced(13.0, 500.0, -0.01);
    LEAD = flow(13.5, 400.0).lh(20.925);
    LEAD_MEDIUM = sans(13.5, 500.0);
    HEADING = spaced(13.5, 600.0, -0.015);
    SENTENCE = flow(14.0, 400.0).lh(24.0);
    SETTING = spaced(14.0, 500.0, -0.01);
    INCIDENT = spaced(14.0, 500.0, -0.015).lh(18.9);
    BRAND = spaced(14.5, 600.0, -0.025).lh(17.4);
    LARGE = flow(15.0, 400.0).lh(24.0);
    LARGE_MEDIUM = flow(15.0, 500.0).lh(22.5);
    LARGE_STRONG = num(flow(15.0, 600.0)).lh(24.0);
    DIALOG_TITLE = spaced(17.0, 600.0, -0.02);
    SECTION_TITLE = num(spaced(18.0, 600.0, -0.02));
    EMPTY_TITLE = spaced(20.0, 600.0, -0.03);
    DETAIL_TITLE = spaced(24.0, 600.0, -0.03).lh(28.0);
    PAGE_TITLE = spaced(26.0, 600.0, -0.03);
    HOST_TITLE = spaced(28.0, 600.0, -0.035).lh(32.0);
    RULE_TITLE = spaced(30.0, 600.0, -0.035).lh(34.0);
    PERCENT = figures(26.0, 0.0).lh(30.0);
    STAT = figures(28.0, -0.04).lh(28.0);
    READING = figures(30.0, -0.05).lh(30.0);
}

pub fn say(content: impl Into<String>, style: TextStyle, color: Color) -> El {
    text(content.into()).font(style).color(color)
}

pub fn prose(content: impl Into<String>, style: TextStyle, color: Color) -> El {
    say(content, style, color)
        .wrap_anywhere()
        .text_wrap(TextWrap::Pretty)
        .min_w(0.0)
}

pub fn quiet(t: &Theme, content: impl Into<String>, style: TextStyle, color: Color) -> El {
    say(content, style, color).group_press().press_color(t.body)
}

pub fn caps(content: impl Into<String>, style: TextStyle, color: Color) -> El {
    say(content, style, color).text_case(TextCase::Uppercase)
}
