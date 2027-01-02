use std::collections::BTreeMap;

use hw_kit::icons::Severity;
use hw_kit::text::{self, MONO, SANS};
use hw_kit::theme::mix;
use hw_kit::{Mode, Scheme, Theme, icons};
use rune::{Color, Family, TextStyle};

const SCHEMES: &str = include_str!("../../../web/static/css/schemes.css");
const CSS: &str = include_str!("../../../web/static/css/app.css");
const HELPERS: &str = include_str!("../../../web/static/js/02-helpers.js");
const BACKUPS: &str = include_str!("../../../web/static/js/31-backups.js");
const UPTIME: &str = include_str!("../../../web/static/js/29-uptime-hub.js");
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

const TEXT: &str = include_str!("browser/text.txt");
const SIZES: &str = include_str!("browser/sizes.txt");
const THEMES: &str = include_str!("browser/themes.txt");

fn near(ours: f32, browser: f32, within: f32, what: &str) {
    assert!(
        (ours - browser).abs() <= within,
        "{what}: {ours} is not {browser}"
    );
}

fn style(name: &str) -> TextStyle {
    let found = text::ALL.iter().find(|(known, _)| *known == name);
    found.unwrap_or_else(|| panic!("no style {name}")).1
}

#[test]
fn every_text_style_equals_what_the_browser_computes() {
    let mut seen = Vec::new();
    for line in TEXT.lines() {
        let [name, selector, values] = *line.split('|').collect::<Vec<_>>() else {
            panic!("{line}");
        };
        let ours = match name.split_once(' ') {
            Some(("control", name)) => text::control(style(name)),
            Some(("flowing", name)) => text::flowing(style(name)),
            Some(("code", name)) => text::code(style(name)),
            Some(_) => panic!("{line}"),
            None => {
                seen.push(name);
                style(name)
            }
        };
        let values: Vec<&str> = values.split(' ').collect();
        let number = |at: usize| values[at].parse::<f32>().unwrap();
        let what = |part: &str| format!("{name}, {selector}, {part}");
        near(ours.size, number(1), 1e-3, &what("size"));
        near(ours.weight, number(2), 0.0, &what("weight"));
        near(ours.tracking, number(3), 1e-3, &what("letter spacing"));
        if !name.starts_with("code ") {
            near(ours.line_height, number(4), 1e-3, &what("line height"));
        }
        assert_eq!(ours.family == Family::Mono, values[0] == "mono", "{line}");
        if values[5] == "tnum" && !name.contains(' ') && name != "META_MEDIUM" {
            assert!(ours.features.contains("tnum"), "{line}");
        }
    }
    let all: Vec<&str> = text::ALL.iter().map(|(name, _)| *name).collect();
    assert_eq!(seen, all);
    assert_eq!(text::num(text::BODY).features, "'tnum' 1");
}

#[test]
fn every_size_and_weight_on_a_desktop_screen_has_a_name() {
    let heaviest = 600.0;
    const WHEEL_DIGITS: [&str; 3] = ["mono 19 500", "mono 20 500", "sans 19 500"];
    for line in SIZES.lines() {
        if WHEEL_DIGITS.iter().any(|wheel| line.starts_with(wheel)) {
            continue;
        }
        let values: Vec<&str> = line.split(' ').collect();
        let size: f32 = values[1].parse().unwrap();
        let weight = values[2].parse::<f32>().unwrap().min(heaviest);
        let named = text::ALL.iter().any(|(_, style)| {
            let is = |ours: f32| (ours - size).abs() < 1e-3;
            style.weight == weight && (is(style.size) || is(text::code(*style).size))
        });
        assert!(named, "no name for {line}");
    }
}

fn numbers(words: &[&str]) -> Vec<f32> {
    words.iter().map(|word| word.parse().unwrap()).collect()
}

fn same_colour(ours: Color, browser: &[f32], what: &str) {
    let encode = rune::color::srgb_encode;
    let ours = [encode(ours.r), encode(ours.g), encode(ours.b), ours.a];
    for (ours, browser) in ours.iter().zip(browser) {
        near(*ours, *browser, 2e-4, what);
    }
}

fn between(stops: &[(f32, Color)], at: f32) -> [f32; 3] {
    let after = stops.iter().position(|(stop, _)| *stop >= at).unwrap();
    let ((from, a), (to, b)) = (stops[after - 1], stops[after]);
    let share = (at - from) / (to - from);
    let encode = rune::color::srgb_encode;
    let lane = |a: f32, b: f32| (encode(a) + (encode(b) - encode(a)) * share) * 255.0;
    [lane(a.r, b.r), lane(a.g, b.g), lane(a.b, b.b)]
}

#[test]
fn every_theme_paints_what_the_browser_paints() {
    let themes: Vec<&str> = THEMES.split("theme ").skip(1).collect();
    assert_eq!(themes.len(), Scheme::ALL.len() * 2);
    for theme in themes {
        let mut lines = theme.lines();
        let id = lines.next().unwrap();
        let (scheme, mode) = id.split_once(' ').unwrap();
        let scheme = Scheme::ALL.into_iter().find(|s| s.id() == scheme).unwrap();
        let mode = [Mode::Light, Mode::Dark]
            .into_iter()
            .find(|m| mode_id(*m) == mode)
            .unwrap();
        let t = Theme::new(scheme, mode);
        let (colours, stops) = (named(&t), icons::logo_stops(&t));
        let mut shadows = Vec::new();
        for line in lines {
            let what = format!("{id}: {line}");
            let words: Vec<&str> = line.split(' ').collect();
            match words[0] {
                "colour" => {
                    let found = colours.iter().find(|(name, _)| *name == words[1]);
                    same_colour(found.unwrap().1, &numbers(&words[2..]), &what);
                }
                "severity" => {
                    let severity = match words[1] {
                        "ok" => Severity::Ok,
                        "warn" => Severity::Warn,
                        _ => Severity::Crit,
                    };
                    assert_eq!(severity.icon().name, words[1]);
                    same_colour(severity.color(&t), &numbers(&words[2..]), &what);
                }
                "shadow" => shadows.push((words, what)),
                "logo" if words[1] == "angle" => {
                    near(icons::LOGO_ANGLE, numbers(&words[2..])[0], 0.0, &what);
                }
                _ => {
                    let at = (numbers(&words[1..2])[0] + 0.5) / 101.0;
                    let browser = numbers(&words[2..]);
                    for (ours, browser) in between(&stops, at).iter().zip(browser) {
                        near(*ours, browser, 1.5, &what);
                    }
                }
            }
        }
        for (name, ours) in [
            ("card", t.card_shadows()),
            ("raised", t.raised_shadows()),
            ("groove", t.groove_shadows()),
            ("popover", t.popover_shadows()),
            ("logo", icons::logo_shadows(&t)),
        ] {
            let layers: Vec<_> = shadows.iter().filter(|(w, _)| w[1] == name).collect();
            assert_eq!(layers.len(), ours.len(), "{id} {name}");
            for (ours, (words, what)) in ours.iter().zip(layers) {
                let browser = numbers(&words[2..6]);
                let shape = [ours.x, ours.y, ours.blur, ours.spread];
                assert_eq!(shape.as_slice(), browser, "{what}");
                assert_eq!(ours.inset, words[6] == "inset", "{what}");
                same_colour(ours.color, &numbers(&words[7..]), what);
            }
        }
    }
}

#[test]
fn every_icon_equals_the_drawing_of_the_web() {
    let drawing = |name: &str| {
        let key = match name {
            "warn" | "crit" | "ok" => format!("\n  {name}:html`<svg class"),
            "waiting" => return BACKUPS.to_owned(),
            "unset" => return UPTIME.to_owned(),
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
    let dashed = 2;
    assert_eq!(
        set.lines().count() - 1 - small_copies + severities + dashed,
        icons::ALL.len()
    );
    let scale = LOGO.split("const LOGO = {k:").nth(1).unwrap();
    let scale = &scale[..scale.find(',').unwrap()];
    assert!(icons::MARK.body.contains(&format!("scale({scale})")));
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
