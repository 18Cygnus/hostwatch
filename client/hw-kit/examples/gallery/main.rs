mod blocks;
mod controls;
mod foundations;
mod parts;
mod states;

use hw_kit::blocks::Copied;
use hw_kit::text::{self, caps};
use hw_kit::{Mode, Scheme, Theme};
use rune::{AppSpec, Cx, El, ScrollSpec, TextEdit, col};
use rune_headless::table::SortDir;

pub struct Gallery {
    scheme: Scheme,
    mode: Mode,
    part: Option<String>,
    range: usize,
    tab: usize,
    filter: usize,
    on: bool,
    ticked: bool,
    busy: bool,
    copied: Copied,
    opened: Option<usize>,
    sort: (&'static str, SortDir),
    rows: usize,
    name: TextEdit,
    address: TextEdit,
    password: TextEdit,
    wrong: TextEdit,
    fixed: TextEdit,
}

impl Gallery {
    fn sort_by(&mut self, column: &'static str) {
        self.sort = match self.sort {
            (key, way) if key == column => (key, way.flip()),
            _ => (column, SortDir::Descending),
        };
    }
}

type Draw = fn(&Gallery, &Theme) -> El;

const PARTS: &[(&str, Draw)] = &[
    ("buttons", controls::buttons),
    ("pills", controls::pills),
    ("toggles", controls::toggles),
    ("small", controls::small),
    ("fields", controls::fields),
    ("heads", blocks::heads),
    ("cards", blocks::cards),
    ("strip", blocks::strip),
    ("list", blocks::lists),
    ("table", blocks::hosts),
    ("messages", blocks::messages),
    ("empty", blocks::empties),
    ("skeletons", blocks::skeletons),
    ("copy", blocks::copies),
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
        range: 1,
        tab: 0,
        filter: 0,
        on: true,
        ticked: true,
        busy: false,
        copied: Copied::No,
        opened: Some(0),
        sort: ("cpu", SortDir::Descending),
        rows: value_of("--rows").map_or(8, |rows| rows.parse().unwrap()),
        name: TextEdit::new("Ada Lovelace"),
        address: TextEdit::new(""),
        password: TextEdit::new("correct horse"),
        wrong: TextEdit::new("ada@example"),
        fixed: TextEdit::new("admin"),
    }
}

const USAGE: &str = "gallery [--part NAME] [--scheme ID] [--light] [--rows N]
gallery [--scheme ID] [--light] --states FILE
gallery --parts WEB_DIR --into APP_DIR";

fn understood() -> bool {
    let mut args = rune::extra_args().iter();
    while let Some(arg) = args.next() {
        let whole = match arg.as_str() {
            "--light" => true,
            "--part" | "--scheme" | "--rows" | "--states" | "--parts" | "--into" => {
                args.next().is_some()
            }
            _ => false,
        };
        if !whole {
            return false;
        }
    }
    value_of("--parts").is_some() == value_of("--into").is_some()
}

fn main() {
    if !understood() {
        eprintln!("{USAGE}");
        std::process::exit(2);
    }
    if let (Some(web), Some(out)) = (value_of("--parts"), value_of("--into")) {
        return parts::draw_all(web, out);
    }
    let app = || hw_kit::app(AppSpec::new("hw-kit", (1280.0, 800.0), start, view));
    match value_of("--states") {
        Some(file) => states::draw(app(), file),
        None => app().run(),
    }
}
