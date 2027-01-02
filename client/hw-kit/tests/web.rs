use std::collections::BTreeMap;

use hw_kit::text::{self, MONO, SANS};
use hw_kit::theme::mix;
use hw_kit::{Mode, Scheme, Theme, icons};
use rune::{Color, TextStyle};

const SCHEMES: &str = include_str!("../../../web/static/css/schemes.css");
const CSS: &str = include_str!("../../../web/static/css/app.css");
const HELPERS: &str = include_str!("../../../web/static/js/02-helpers.js");
const LOGO: &str = include_str!("../../../web/static/js/05-theme.js");

type Variables = BTreeMap<String, String>;

fn rule<'a>(css: &'a str, selector: &str) -> &'a str {
    let start = css
        .split('\n')
        .scan(0, |at, line| {
            let here = *at;
            *at += line.len() + 1;
            Some((here, line))
        })
        .flat_map(|(at, line)| line.match_indices(selector).map(move |(i, _)| at + i))
        .find(|&at| {
            css[at + selector.len()..].starts_with('{')
                && (at == 0 || matches!(css.as_bytes()[at - 1], b'\n' | b'}'))
        })
        .unwrap_or_else(|| panic!("no rule {selector}"));
    let body = start + selector.len() + 1;
    &css[body..body + css[body..].find('}').unwrap()]
}

fn declarations(body: &str) -> impl Iterator<Item = (&str, &str)> {
    body.split(';')
        .filter_map(|declaration| declaration.split_once(':'))
        .map(|(name, value)| (name.trim(), value.trim()))
}

fn variables(css: &str, selector: &str, into: &mut Variables) {
    for (name, value) in declarations(rule(css, selector)) {
        if let Some(name) = name.strip_prefix("--") {
            into.insert(name.to_owned(), value.to_owned());
        }
    }
}

fn split_arguments(list: &str) -> Vec<&str> {
    let (mut depth, mut from, mut parts) = (0, 0, Vec::new());
    for (at, character) in list.char_indices() {
        match character {
            '(' => depth += 1,
            ')' => depth -= 1,
            ',' if depth == 0 => {
                parts.push(list[from..at].trim());
                from = at + 1;
            }
            _ => {}
        }
    }
    parts.push(list[from..].trim());
    parts
}

fn evaluate(value: &str, variables: &Variables) -> Color {
    let inside = |function: &str| {
        value
            .strip_prefix(function)
            .and_then(|rest| rest.strip_suffix(')'))
    };
    if let Some(hex) = value.strip_prefix('#') {
        return Color::srgb(u32::from_str_radix(hex, 16).unwrap());
    }
    if let Some(name) = inside("var(--") {
        return evaluate(&variables[name], variables);
    }
    if let Some(list) = inside("rgba(") {
        let channels: Vec<f32> = list.split(',').map(|x| x.trim().parse().unwrap()).collect();
        let byte = |i: usize| channels[i] as u8;
        return Color::srgb_u8(byte(0), byte(1), byte(2)).alpha(channels[3]);
    }
    let list = split_arguments(inside("color-mix(").unwrap_or_else(|| panic!("{value}")));
    assert_eq!(list[0], "in srgb");
    let (over, share) = list[1].rsplit_once(' ').unwrap();
    let over = evaluate(over, variables);
    let share = share.strip_suffix('%').unwrap().parse::<f32>().unwrap() / 100.0;
    match list[2] {
        "transparent" => over.alpha(share),
        under => mix(over, share, evaluate(under, variables)),
    }
}

fn named(t: &Theme) -> [(&'static str, Color); 32] {
    [
        ("bg", t.bg),
        ("side", t.side),
        ("panel", t.panel),
        ("text", t.text),
        ("body", t.body),
        ("muted", t.muted),
        ("faint", t.faint),
        ("accent", t.accent),
        ("on-accent", t.on_accent),
        ("warn", t.warn),
        ("warn-ink", t.warn_ink),
        ("crit", t.crit),
        ("crit-ink", t.crit_ink),
        ("ok", t.ok),
        ("seg-ok", t.seg_ok),
        ("info", t.info),
        ("panel-2", t.panel_2),
        ("hover", t.hover),
        ("raise", t.raise),
        ("line", t.line),
        ("line-2", t.line_2),
        ("accent-soft", t.accent_soft),
        ("press", t.press),
        ("warn-soft", t.warn_soft),
        ("warn-edge", t.warn_edge),
        ("crit-soft", t.crit_soft),
        ("crit-edge", t.crit_edge),
        ("hatch", t.hatch),
        ("pill-bg", t.pill_bg),
        ("neu-hi", t.neu_hi),
        ("neu-lo", t.neu_lo),
        ("neu-edge", t.neu_edge),
    ]
}

fn mode_id(mode: Mode) -> &'static str {
    match mode {
        Mode::Light => "light",
        Mode::Dark => "dark",
    }
}

#[test]
fn every_colour_equals_the_web_in_all_colourways_and_both_modes() {
    assert_eq!(SCHEMES.matches(":root[").count(), Scheme::ALL.len() * 2);
    for scheme in Scheme::ALL {
        for mode in [Mode::Light, Mode::Dark] {
            let theme = format!("[data-theme={}]", mode_id(mode));
            let both = format!(":root[data-scheme={}]{theme}", scheme.id());
            let mut web = Variables::new();
            variables(SCHEMES, &both, &mut web);
            assert_eq!(web.len(), 16);
            let mixed = CSS
                .lines()
                .find(|line| line.starts_with(":root{--panel-2"))
                .unwrap();
            variables(mixed, ":root", &mut web);
            let neu = CSS
                .lines()
                .find(|line| line.starts_with(&format!(":root{theme}{{--neu-hi")))
                .unwrap();
            variables(neu, &format!(":root{theme}"), &mut web);
            if CSS.contains(&format!("{both}{{")) {
                variables(CSS, &both, &mut web);
            }
            web.remove("c-cpu");
            web.remove("c-mem");
            let ours = named(&Theme::new(scheme, mode));
            assert_eq!(web.len(), ours.len(), "{web:?}");
            for (name, colour) in ours {
                let wanted = evaluate(&web[name], &web);
                let apart = [
                    colour.r - wanted.r,
                    colour.g - wanted.g,
                    colour.b - wanted.b,
                    colour.a - wanted.a,
                ];
                assert!(
                    apart.iter().all(|by| by.abs() < 1e-4),
                    "{both} --{name}: {colour:?} is not {wanted:?}"
                );
            }
        }
    }
}

struct Written {
    size: f32,
    weight: f32,
    tracking: f32,
    line_height: f32,
    mono: bool,
}

fn em(value: &str, size: f32) -> f32 {
    match value.strip_suffix("em") {
        Some(share) => share.parse::<f32>().unwrap() * size,
        None => value.parse().unwrap(),
    }
}

fn written(selector: &str, mono: bool) -> Written {
    let found: BTreeMap<&str, &str> = declarations(rule(CSS, selector)).collect();
    let pixels = |value: &str| value.strip_suffix("px").map(|n| n.parse::<f32>().unwrap());
    let size = found.get("font-size").map_or(13.0, |v| pixels(v).unwrap());
    let (ascent, descent) = if mono { (1.02, 0.3) } else { (1.005, 0.295) };
    Written {
        size,
        weight: found
            .get("font-weight")
            .map_or(400.0, |v| v.parse().unwrap()),
        tracking: found.get("letter-spacing").map_or(-0.065, |v| em(v, size)),
        line_height: found
            .get("line-height")
            .map_or((size * ascent).round() + (size * descent).round(), |v| {
                pixels(v).unwrap_or_else(|| v.parse::<f32>().unwrap() * size)
            }),
        mono,
    }
}

#[test]
fn every_named_text_style_equals_the_web_rule_it_stands_for() {
    let rules: &[(TextStyle, &str, bool)] = &[
        (text::CAPS, ".sec", false),
        (text::CAPS_STRONG, ".apre-h", false),
        (text::KEY, ".kbd", true),
        (text::GROUP_CAPS, ".msel-grp", false),
        (text::TINY, ".brand small", false),
        (text::TINY_MEDIUM, ".hostchip", false),
        (text::TINY_STRONG, ".nav-i .badge", false),
        (text::META, ".tabs .c", false),
        (text::CODE, ".m-code", true),
        (text::SMALL, ".m-note", false),
        (text::SMALL_MEDIUM, ".chip", false),
        (text::HINT, ".card .hint", false),
        (text::ALERT, ".m-warn", false),
        (text::CONTROL_MEDIUM, ".seg button", false),
        (text::HEADING, "h3", false),
        (text::LEAD, ".empty-card p", false),
        (text::BRAND, ".brand b", false),
        (text::DIALOG_TITLE, ".m-head h2", false),
        (text::EMPTY_TITLE, ".empty-card h2", false),
        (text::DETAIL_TITLE, ".udet h2", false),
        (text::PAGE_TITLE, ".set-head h1", false),
        (text::HOST_TITLE, ".title h1", false),
        (text::STAT, ".stat .v", true),
        (text::READING, ".card .val", true),
    ];
    for (style, selector, mono) in rules {
        let web = written(selector, *mono);
        let near = |ours: f32, theirs: f32, what: &str| {
            assert!(
                (ours - theirs).abs() < 1e-3,
                "{selector} {what}: {ours} is not {theirs}"
            );
        };
        near(style.size, web.size, "size");
        near(style.weight, web.weight, "weight");
        near(style.tracking, web.tracking, "letter spacing");
        if *selector != ".m-note" {
            near(style.line_height, web.line_height, "line height");
        }
        assert_eq!(style.family == rune::Family::Mono, web.mono, "{selector}");
    }
}

#[test]
fn every_text_size_of_the_desktop_web_has_a_name() {
    const PHONE_OR_TOUCH: [&str; 3] = ["16", "22", "9.5"];
    let sizes: Vec<String> = text::ALL.iter().map(|(_, s)| s.size.to_string()).collect();
    for (at, _) in CSS.match_indices("font-size:") {
        let value = &CSS[at + 10..];
        let Some(value) = value[..value.find([';', '}', '!']).unwrap()].strip_suffix("px") else {
            continue;
        };
        assert!(
            PHONE_OR_TOUCH.contains(&value) || sizes.iter().any(|size| size == value),
            "no name for {value}px"
        );
    }
}

#[test]
fn every_icon_equals_the_drawing_of_the_web() {
    let drawing = |name: &str| {
        let key = match name {
            "warn" | "crit" | "ok" => format!("\n  {name}:html`<svg class"),
            _ => format!("\n  {name}: "),
        };
        let entry = &HELPERS[HELPERS.find(&key).unwrap_or_else(|| panic!("{name}")) + 1..];
        entry[..entry.find('\n').unwrap()].to_owned()
    };
    for icon in icons::ALL {
        let web = drawing(icon.name);
        let inner = match icon.body.split_once('>') {
            Some((open, rest)) if open.starts_with("<g") => {
                let width = open.split("stroke-width=\"").nth(1).unwrap();
                let width = &width[..width.find('"').unwrap()];
                let plain = format!("`, {width})") == "`, 2)" && !web.contains("`, ");
                assert!(
                    plain
                        || web.contains(&format!("`, {width})"))
                        || web.contains(&format!("stroke-width=\"{width}\"")),
                    "{}: {web}",
                    icon.name
                );
                rest.strip_suffix("</g>").unwrap()
            }
            _ => icon.body,
        };
        assert!(web.contains(inner), "{}: {web}", icon.name);
    }
    let set =
        &HELPERS[HELPERS.find("const I = {").unwrap()..HELPERS.find("\n};\nconst ICON").unwrap()];
    let small_copies = 2;
    let severities = 3;
    assert_eq!(
        set.lines().count() - 1 - small_copies + severities,
        icons::ALL.len()
    );
    for mark in [icons::MARK.body, icons::MARK_SMALL.body] {
        let path = mark.split(" d=\"").nth(1).unwrap();
        assert!(LOGO.contains(&path[..path.find('"').unwrap()]));
    }
}

#[test]
fn the_fonts_are_the_families_the_styles_ask_for() {
    for (font, family) in hw_kit::FONTS.iter().zip([SANS, MONO]) {
        let wide: Vec<u8> = family.encode_utf16().flat_map(u16::to_be_bytes).collect();
        assert!(font.windows(wide.len()).any(|window| window == wide));
    }
}
