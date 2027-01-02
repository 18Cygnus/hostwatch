mod foundations;

use hw_kit::text::{self, caps};
use hw_kit::{Mode, Scheme, Theme};
use rune::{AppSpec, Cx, El, ScrollSpec, col};

pub struct Gallery {
    scheme: Scheme,
    mode: Mode,
    part: Option<String>,
}

type Draw = fn(&Gallery, &Theme) -> El;

const PARTS: &[(&str, Draw)] = &[
    ("colours", foundations::colours),
    ("text", foundations::text_styles),
    ("icons", foundations::icon_set),
    ("logo", foundations::logos),
];

fn view(s: &Gallery, cx: &mut Cx<Gallery>) -> El {
    let t = &Theme::new(s.scheme, s.mode);
    let chosen = |name: &str| s.part.as_deref().is_none_or(|part| part == name);
    let parts = PARTS.iter().filter(|(name, _)| chosen(name));
    let sections = parts.map(|(name, draw)| {
        col()
            .gap(14.0)
            .child(caps(*name, text::CAPS, t.faint))
            .child(draw(s, t))
    });
    let content = col()
        .w_full()
        .px(28.0)
        .py(24.0)
        .gap(32.0)
        .children(sections);
    hw_kit::page(t, cx).child(
        col()
            .key("gallery")
            .w_full()
            .h_full()
            .scroll(ScrollSpec::default())
            .child(content),
    )
}

fn value_of(flag: &str) -> Option<&'static str> {
    let mut args = rune::extra_args().iter();
    args.find(|arg| *arg == flag)?;
    args.next().map(String::as_str)
}

fn start() -> Gallery {
    let scheme = value_of("--scheme").map_or(Scheme::default(), |id| {
        let known = Scheme::ALL.into_iter().find(|scheme| scheme.id() == id);
        known.unwrap_or_else(|| panic!("no colourway {id}"))
    });
    let part = value_of("--part").map(|name| {
        assert!(
            PARTS.iter().any(|(part, _)| *part == name),
            "no part {name}"
        );
        name.to_owned()
    });
    let light = rune::extra_args().iter().any(|arg| arg == "--light");
    Gallery {
        scheme,
        mode: if light { Mode::Light } else { Mode::Dark },
        part,
    }
}

fn main() {
    hw_kit::app(AppSpec::new("hw-kit", (1280.0, 800.0), start, view)).run();
}
