use rune::{Color, El, TextCase, TextStyle, TextWrap, text};

pub const SANS: &str = "Geist";
pub const MONO: &str = "JetBrains Mono";

const INHERITED: f32 = -0.005 * 13.0;

const fn style(size: f32, weight: f32) -> TextStyle {
    TextStyle::new(size, weight)
        .tracking(INHERITED)
        .lh(line(size, 1.005, 0.295))
}

const fn spaced(size: f32, weight: f32, em: f32) -> TextStyle {
    style(size, weight).tracking(em * size)
}

const fn line(size: f32, ascent: f32, descent: f32) -> f32 {
    (size * ascent).round() + (size * descent).round()
}

pub const fn mono(style: TextStyle) -> TextStyle {
    TextStyle {
        line_height: if style.line_height == line(style.size, 1.005, 0.295) {
            line(style.size, 1.02, 0.3)
        } else {
            style.line_height
        },
        ..num(style).mono()
    }
}

pub const fn num(style: TextStyle) -> TextStyle {
    style.features("'tnum' 1")
}

pub const fn control(style: TextStyle) -> TextStyle {
    style.tracking(0.0)
}

pub const CAPS: TextStyle = spaced(10.5, 500.0, 0.1);
pub const CAPS_STRONG: TextStyle = spaced(10.5, 600.0, 0.1);
pub const FIELD_CAPS: TextStyle = spaced(11.0, 600.0, 0.08);
pub const KEY: TextStyle = mono(style(10.5, 400.0));
pub const GROUP_CAPS: TextStyle = spaced(10.0, 600.0, 0.08);

pub const TINY: TextStyle = style(11.0, 400.0);
pub const TINY_MEDIUM: TextStyle = style(11.0, 500.0);
pub const TINY_STRONG: TextStyle = style(11.0, 600.0);
pub const META: TextStyle = style(11.5, 400.0);
pub const META_MEDIUM: TextStyle = style(11.5, 500.0);
pub const CODE: TextStyle = mono(style(11.5, 400.0).lh(11.5 * 1.55));
pub const SMALL: TextStyle = style(12.0, 400.0);
pub const SMALL_MEDIUM: TextStyle = style(12.0, 500.0);
pub const HINT: TextStyle = SMALL.lh(18.0);
pub const ALERT: TextStyle = SMALL.lh(12.0 * 1.45);
pub const CONTROL: TextStyle = style(12.5, 400.0);
pub const CONTROL_MEDIUM: TextStyle = style(12.5, 500.0);
pub const BODY: TextStyle = style(13.0, 400.0);
pub const BODY_MEDIUM: TextStyle = style(13.0, 500.0);
pub const BODY_STRONG: TextStyle = style(13.0, 600.0);
pub const ROW_NAME: TextStyle = spaced(13.0, 500.0, -0.01);

pub const LEAD: TextStyle = style(13.5, 400.0).lh(13.5 * 1.55);
pub const HEADING: TextStyle = spaced(13.5, 600.0, -0.015);
pub const SETTING: TextStyle = spaced(14.0, 500.0, -0.01);
pub const BRAND: TextStyle = spaced(14.5, 600.0, -0.025).lh(14.5 * 1.2);
pub const LARGE: TextStyle = style(15.0, 400.0);
pub const DIALOG_TITLE: TextStyle = spaced(17.0, 600.0, -0.02);
pub const SECTION_TITLE: TextStyle = spaced(18.0, 600.0, -0.02);
pub const EMPTY_TITLE: TextStyle = spaced(20.0, 600.0, -0.03);
pub const DETAIL_TITLE: TextStyle = spaced(24.0, 600.0, -0.03).lh(28.0);
pub const PAGE_TITLE: TextStyle = spaced(26.0, 600.0, -0.03);
pub const HOST_TITLE: TextStyle = spaced(28.0, 600.0, -0.035).lh(32.0);
pub const STAT: TextStyle = mono(spaced(28.0, 500.0, -0.04).lh(28.0));
pub const READING: TextStyle = mono(spaced(30.0, 500.0, -0.05).lh(30.0));

pub static ALL: &[(&str, TextStyle)] = &[
    ("CAPS", CAPS),
    ("CAPS_STRONG", CAPS_STRONG),
    ("FIELD_CAPS", FIELD_CAPS),
    ("KEY", KEY),
    ("GROUP_CAPS", GROUP_CAPS),
    ("TINY", TINY),
    ("TINY_MEDIUM", TINY_MEDIUM),
    ("TINY_STRONG", TINY_STRONG),
    ("META", META),
    ("META_MEDIUM", META_MEDIUM),
    ("CODE", CODE),
    ("SMALL", SMALL),
    ("SMALL_MEDIUM", SMALL_MEDIUM),
    ("HINT", HINT),
    ("ALERT", ALERT),
    ("CONTROL", CONTROL),
    ("CONTROL_MEDIUM", CONTROL_MEDIUM),
    ("BODY", BODY),
    ("BODY_MEDIUM", BODY_MEDIUM),
    ("BODY_STRONG", BODY_STRONG),
    ("ROW_NAME", ROW_NAME),
    ("LEAD", LEAD),
    ("HEADING", HEADING),
    ("SETTING", SETTING),
    ("BRAND", BRAND),
    ("LARGE", LARGE),
    ("DIALOG_TITLE", DIALOG_TITLE),
    ("SECTION_TITLE", SECTION_TITLE),
    ("EMPTY_TITLE", EMPTY_TITLE),
    ("DETAIL_TITLE", DETAIL_TITLE),
    ("PAGE_TITLE", PAGE_TITLE),
    ("HOST_TITLE", HOST_TITLE),
    ("STAT", STAT),
    ("READING", READING),
];

pub fn say(content: impl Into<String>, style: TextStyle, color: Color) -> El {
    text(content.into()).font(style).color(color)
}

pub fn prose(content: impl Into<String>, style: TextStyle, color: Color) -> El {
    say(content, style, color)
        .wrap_anywhere()
        .text_wrap(TextWrap::Pretty)
        .min_w(0.0)
}

pub fn caps(content: impl Into<String>, style: TextStyle, color: Color) -> El {
    say(content, style, color).text_case(TextCase::Uppercase)
}
