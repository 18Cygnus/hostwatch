use std::borrow::Cow;

use hw_kit::blocks::{
    Column, Copied, Row, Silent, Tone, banner, bone, card, copy_box, empty, list_row, meter,
    name_button, notice, table,
};
use hw_kit::controls::{
    Choice, button, checkbox, chip, field, icon_button, password, pill, switch, tabs,
};
use hw_kit::icons::Severity;
use hw_kit::text::{self, quiet, say};
use hw_kit::theme::composite;
use hw_kit::{Mode, Scheme, Theme, icons};
use rune::rune_json::Value;
use rune::runtime::PaintCommand;
use rune::{Color, Cx, El, Env, Key, KeyEvent, Mods, Runtime, TextEdit, col, row};
use rune_headless::table::SortDir;

const FRAME: f64 = 1.0 / 60.0;
const SIZE: (f32, f32) = (900.0, 1000.0);

#[derive(Default)]
struct State {
    light: bool,
    pressed: Vec<String>,
    range: usize,
    on: bool,
    ticked: bool,
    chosen: bool,
    copied: Copied,
    name: TextEdit,
    secret: TextEdit,
    sorted: Option<(&'static str, SortDir)>,
}

fn note(what: impl Into<String>) -> impl Fn(&mut State) + 'static {
    let what = what.into();
    move |s| s.pressed.push(what.clone())
}

const OFFLINE: Option<&str> = Some("Needs a connection. Reconnect first.");

fn theme(s: &State) -> Theme {
    let mode = if s.light { Mode::Light } else { Mode::Dark };
    Theme::new(Scheme::Hostwatch, mode)
}

fn controls(s: &State, cx: &mut Cx<State>) -> El {
    let t = &theme(s);
    let line = || row().items_center().gap(16.0);
    hw_kit::page(t, cx)
        .padding(20.0)
        .gap(16.0)
        .items_start()
        .children([
            line()
                .child(
                    button(t, "Acknowledge")
                        .primary()
                        .key("move:ack")
                        .on_press(note("ack")),
                )
                .child(
                    button(t, "Mute")
                        .icon(&icons::BELLOFF)
                        .key("mute")
                        .on_press(note("mute")),
                )
                .child(
                    button(t, "Delete")
                        .danger()
                        .compact()
                        .key("delete")
                        .on_press(note("delete")),
                )
                .child(
                    button(t, "Running…")
                        .busy(true)
                        .key("run")
                        .on_press(note("run")),
                )
                .child(
                    button(t, "Resolve")
                        .blocked(OFFLINE)
                        .key("move:resolve")
                        .on_press(note("resolve")),
                )
                .child(
                    icon_button(t, &icons::BACK, "Back")
                        .key("back")
                        .on_press(note("back")),
                )
                .child(
                    icon_button(t, &icons::X, "Close")
                        .close()
                        .key("close")
                        .on_press(note("close")),
                ),
            line()
                .child(
                    pill(t, "range", ["1h", "24h", "7d"], s.range)
                        .label("Range")
                        .on_pick(|s: &mut State, at| s.range = at),
                )
                .child(
                    row().w(360.0).child(
                        tabs(
                            t,
                            "itab",
                            [Choice::new("open", "Open").count(3), "Resolved".into()],
                            s.range.min(1),
                        )
                        .on_pick(|s: &mut State, at| s.range = at)
                        .grow(1.0),
                    ),
                ),
            line()
                .child(
                    switch(t, "Disk rule", s.on)
                        .key("atoggle")
                        .on_toggle(|s: &mut State| s.on = !s.on),
                )
                .child(
                    switch(t, "Held rule", false)
                        .blocked(OFFLINE)
                        .key("atoggle:held")
                        .on_toggle(note("held")),
                )
                .child(
                    checkbox(t, "Sign out my other devices", s.ticked)
                        .key("others")
                        .on_toggle(|s: &mut State| s.ticked = !s.ticked),
                )
                .child(
                    chip(t, "Firing", s.chosen)
                        .count(3)
                        .key("filter:firing")
                        .on_toggle(|s: &mut State| s.chosen = !s.chosen),
                ),
            line()
                .child(
                    col().w(240.0).child(
                        field(t, "Display name", &s.name)
                            .key("ac-name")
                            .on_edit(|s: &mut State| &mut s.name),
                    ),
                )
                .child(
                    col().w(240.0).child(
                        password(t, "Password", &s.secret)
                            .key("password")
                            .invalid(true)
                            .on_edit(|s: &mut State| &mut s.secret),
                    ),
                ),
            list_row(t, "CPU is busy", row())
                .key("row:cpu")
                .current(s.on)
                .on_press(note("cpu")),
            list_row(
                t,
                "Host offline",
                row().child(name_button(t, "Host offline", "rule:offline", note("rule"))),
            )
            .holds_controls()
            .key("row:offline")
            .on_press(note("row")),
            copy_box(t, "copy", "hw agent enroll --token hwe_TESTTESTTEST")
                .copied(s.copied)
                .on_copy(|s: &mut State, copied| s.copied = copied),
            banner(
                t,
                Tone::Crit,
                "Connection lost",
                "Read-only.",
                ("reconnect", "Reconnect"),
            )
            .on_press(note("reconnect")),
            notice(t, Tone::Crit, "Host unreachable", "Since 15:14."),
            empty(t, Some(&icons::SERVER), "No hosts yet", "Add one.", None),
        ])
}

const PRESSABLE: [&str; 15] = [
    "move:ack",
    "mute",
    "delete",
    "back",
    "close",
    "range:1h",
    "range:24h",
    "itab:open",
    "atoggle",
    "others",
    "filter:firing",
    "row:cpu",
    "row:offline",
    "copy",
    "reconnect",
];

const COLUMNS: &[Column] = &[
    Column::new("name", "Host").share(1.0),
    Column::new("cpu", "CPU").end().wide(90.0),
    Column::new("trend", "Last hour").plain().wide(150.0),
];

fn hosts(s: &State, cx: &mut Cx<State>) -> El {
    let t = &theme(s);
    let (key, way) = s.sorted.unwrap_or(("name", SortDir::Ascending));
    let list = table(t, "Hosts", "sort", COLUMNS).sorted(key, way).rows(
        1000,
        |_: &State, at| Cow::Owned(format!("host-{at}")),
        |_, t, at| {
            let name = format!("host-{at}");
            let word = |words: String| hw_kit::text::say(words, hw_kit::text::SMALL, t.text);
            let silent = (at == 2).then(|| Silent {
                columns: 1..3,
                words: "No heartbeat · 18 min".to_owned(),
                detail: "",
                time: String::new(),
            });
            Row {
                cells: vec![word(name.clone()), word(format!("{}%", at % 90)), row()],
                name,
                silent,
            }
        },
        |s: &mut State, key| s.sorted = Some((key, SortDir::Descending)),
        |s: &mut State, at| s.pressed.push(format!("host-{at}")),
    );
    hw_kit::page(t, cx).child(
        col()
            .key("view")
            .w_full()
            .h_full()
            .scroll(Default::default())
            .child(list),
    )
}

fn open(view: fn(&State, &mut Cx<State>) -> El) -> Runtime<State> {
    let mut rt = Runtime::new(State::default(), view, SIZE, Env::new(true, 1.0));
    rt.set_tab_visits_controls(true);
    rt.frame(0.0);
    rt.settle_all();
    rt.frame(FRAME);
    rt
}

fn rect(rt: &Runtime<State>, key: &str) -> [f32; 4] {
    rt.presented(key).unwrap_or_else(|| panic!("no {key}")).0
}

fn middle(rt: &Runtime<State>, key: &str) -> (f32, f32) {
    let [x, y, w, h] = rect(rt, key);
    (x + w / 2.0, y + h / 2.0)
}

fn click(rt: &mut Runtime<State>, key: &str) {
    let (x, y) = middle(rt, key);
    rt.pointer_move(x, y);
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(FRAME);
}

fn strike(rt: &mut Runtime<State>, key: Key) {
    let mods = Mods::default();
    rt.key(KeyEvent { key, mods });
    rt.frame(FRAME);
}

fn space() -> Key {
    Key::Text(" ".into())
}

fn wait(rt: &mut Runtime<State>, seconds: f64) {
    for _ in 0..(seconds / FRAME).round() as usize {
        rt.frame(FRAME);
    }
}

fn node(rt: &Runtime<State>, key: &str) -> Value {
    fn find<'a>(node: &'a Value, key: &str) -> Option<&'a Value> {
        if node["key"] == key {
            return Some(node);
        }
        node["children"]
            .as_array()?
            .iter()
            .find_map(|c| find(c, key))
    }
    let tree = rt.accessibility_json();
    find(&tree, key)
        .unwrap_or_else(|| panic!("{key} is not in {tree}"))
        .clone()
}

fn painted(rt: &mut Runtime<State>) -> String {
    format!("{:?}", rt.frame_snapshot(FRAME).snapshot.commands)
}

#[test]
fn a_held_press_changes_colour_and_never_size() {
    for key in PRESSABLE {
        let mut rt = open(controls);
        let (x, y) = middle(&rt, key);
        rt.pointer_move(x, y);
        wait(&mut rt, 0.5);
        let (before, hovered) = (rect(&rt, key), painted(&mut rt));
        rt.pointer_down(x, y);
        let held = painted(&mut rt);
        assert_ne!(hovered, held, "{key} does not answer the press at once");
        for _ in 0..20 {
            rt.frame(FRAME);
            assert_eq!(before, rect(&rt, key), "{key} moved or changed size");
            assert_eq!(rt.presented_pose(key).unwrap().scale(), 1.0, "{key}");
        }
        rt.pointer_leave();
        rt.pointer_up(-10.0, -10.0);
        wait(&mut rt, 0.5);
        assert_eq!(before, rect(&rt, key), "{key}");
    }
}

fn fills(rt: &mut Runtime<State>, key: &str) -> Vec<Color> {
    let whole = rect(rt, key);
    let covers = |seen: [f32; 4]| seen.iter().zip(whole).all(|(a, b)| (a - b).abs() <= 1.0);
    let frame = rt.frame_snapshot(FRAME).snapshot;
    let inside = frame.commands.iter().filter_map(|command| match command {
        PaintCommand::Fill { shape, color, .. } if covers(shape.rect) => Some(*color),
        _ => None,
    });
    inside.collect()
}

#[test]
fn a_press_on_the_chosen_option_shows_over_the_pill() {
    let mut rt = open(controls);
    let t = theme(&rt.state);
    let (x, y) = middle(&rt, "range:1h");
    rt.pointer_move(x, y);
    rt.pointer_down(x, y);
    let seen = fills(&mut rt, "range:1h");
    let order = seen.iter().map(|color| color.hex()).collect::<Vec<_>>();
    assert_eq!(order, [t.panel.hex(), t.press.hex()]);
}

#[test]
fn a_press_paints_the_colour_the_browser_paints() {
    for (light, browser) in [(false, [187, 189, 191]), (true, [67, 67, 69])] {
        let mut rt = open(controls);
        rt.update(move |s, _| s.light = light);
        rt.settle_all();
        rt.frame(FRAME);
        let (x, y) = middle(&rt, "move:ack");
        rt.pointer_move(x, y);
        rt.pointer_down(x, y);
        let held = *fills(&mut rt, "move:ack").last().unwrap();
        for (ours, browser) in [held.r, held.g, held.b].into_iter().zip(browser) {
            let ours = rune::color::srgb_encode(ours) * 255.0;
            assert!(
                (ours - browser as f32).abs() <= 1.0,
                "{ours} is not {browser}"
            );
        }
    }
    let t = Theme::new(Scheme::Hostwatch, Mode::Dark);
    let on_tint = composite(t.press, t.accent_soft);
    assert!((on_tint.a - 0.181).abs() < 1e-3, "{on_tint:?}");
}

#[test]
fn a_pressed_row_darkens_its_grey_text_and_leaves_its_name() {
    fn view(s: &State, cx: &mut Cx<State>) -> El {
        let t = &theme(s);
        let words = row()
            .child(say("name", text::BODY_MEDIUM, t.text))
            .child(quiet(t, "grey", text::SMALL, t.muted));
        let line = list_row(t, "name", words).key("row").on_press(note("row"));
        hw_kit::page(t, cx).child(line)
    }
    let inks = |rt: &mut Runtime<State>| {
        let frame = rt.frame_snapshot(FRAME).snapshot;
        let runs = frame
            .commands
            .into_iter()
            .filter_map(|command| match command {
                PaintCommand::Text(run) => Some(run.color.hex()),
                _ => None,
            });
        runs.collect::<Vec<_>>()
    };
    let mut rt = open(view);
    let t = theme(&rt.state);
    assert_eq!(inks(&mut rt), [t.text.hex(), t.muted.hex()]);
    let (x, y) = middle(&rt, "row");
    rt.pointer_move(x, y);
    rt.pointer_down(x, y);
    wait(&mut rt, 0.3);
    assert_eq!(inks(&mut rt), [t.text.hex(), t.body.hex()]);
}

#[test]
fn a_card_casts_every_shadow_of_the_theme() {
    fn view(s: &State, cx: &mut Cx<State>) -> El {
        let t = &theme(s);
        hw_kit::page(t, cx).child(card(t).key("card"))
    }
    let rt = open(view);
    let cast = rt.presented_pose("card").unwrap();
    assert_eq!(cast.shadows(), theme(&rt.state).card_shadows());
}

#[test]
fn keyboard_focus_on_a_row_does_not_look_like_hover() {
    let mut rt = open(hosts);
    rt.update(|_, tx| tx.focus("host-1", true));
    wait(&mut rt, 0.5);
    assert!(fills(&mut rt, "host-1").is_empty());
    let (x, y) = middle(&rt, "host-1");
    rt.pointer_move(x, y);
    wait(&mut rt, 0.5);
    assert!(!fills(&mut rt, "host-1").is_empty());
}

#[test]
fn controls_that_cannot_be_used_look_still_and_do_nothing() {
    for key in ["run", "move:resolve", "atoggle:held"] {
        let mut rt = open(controls);
        let (x, y) = middle(&rt, key);
        rt.pointer_move(x, y);
        wait(&mut rt, 0.1);
        let before = painted(&mut rt);
        rt.pointer_down(x, y);
        assert_eq!(before, painted(&mut rt), "{key}");
        rt.pointer_up(x, y);
        rt.frame(FRAME);
        assert!(rt.state.pressed.is_empty(), "{key}");
    }
}

#[test]
fn tab_reaches_every_control_in_reading_order_and_keys_work_them() {
    let mut rt = open(controls);
    let mut reached = Vec::new();
    for _ in 0..40 {
        strike(&mut rt, Key::Tab);
        let Some(key) = rt.presented_focus_key().map(str::to_owned) else {
            continue;
        };
        if reached.contains(&key) {
            break;
        }
        reached.push(key);
    }
    let wanted = [
        "move:ack",
        "mute",
        "delete",
        "run",
        "move:resolve",
        "back",
        "close",
        "range:1h",
        "range:24h",
        "range:7d",
        "itab:open",
        "itab:Resolved",
        "atoggle",
        "atoggle:held",
        "others",
        "filter:firing",
        "ac-name",
        "password",
        "row:cpu",
        "rule:offline",
        "copy",
        "reconnect",
    ];
    assert_eq!(reached, wanted);

    for (key, said) in [
        ("move:ack", "ack"),
        ("back", "back"),
        ("row:cpu", "cpu"),
        ("rule:offline", "rule"),
        ("reconnect", "reconnect"),
    ] {
        for press in [Key::Enter, space()] {
            let mut rt = open(controls);
            rt.update(|_, tx| tx.focus(key, true));
            rt.frame(FRAME);
            strike(&mut rt, press);
            assert_eq!(rt.state.pressed, [said], "{key}");
        }
    }
    let mut rt = open(controls);
    for key in ["range:7d", "atoggle", "others", "filter:firing"] {
        rt.update(|_, tx| tx.focus(key, true));
        rt.frame(FRAME);
        strike(&mut rt, space());
    }
    let s = &rt.state;
    assert_eq!((s.range, s.on, s.ticked, s.chosen), (2, true, true, true));
}

#[test]
fn every_control_says_its_name_role_and_state() {
    let mut rt = open(controls);
    rt.state.ticked = true;
    rt.update(|_, _| {});
    rt.frame(FRAME);
    for (key, role, name) in [
        ("move:ack", "button", "Acknowledge"),
        ("back", "button", "Back"),
        ("range:24h", "button", "24h"),
        ("itab:open", "button", "Open 3"),
        ("atoggle", "switch", "Disk rule"),
        ("others", "check-box", "Sign out my other devices"),
        ("filter:firing", "button", "Firing 3"),
        ("ac-name", "text-input", "Display name"),
        ("password", "password-input", "Password"),
        ("row:cpu", "button", "CPU is busy"),
        ("copy", "button", "Copy"),
    ] {
        let found = node(&rt, key);
        assert_eq!(found["role"], role, "{key}: {found}");
        assert_eq!(found["name"], name, "{key}: {found}");
    }
    let says = |key: &str, word: &str| node(&rt, key).to_string().contains(word);
    assert!(says("range:1h", "\"checked\""), "{}", node(&rt, "range:1h"));
    assert!(!says("range:24h", "\"checked\""));
    assert!(says("others", "\"checked\""));
    assert!(!says("atoggle", "\"checked\""));
    assert!(says("move:resolve", "disabled"));
    assert!(says("move:resolve", OFFLINE.unwrap()));
    assert!(says("run", "busy"), "{}", node(&rt, "run"));
    assert!(says("password", "invalid"), "{}", node(&rt, "password"));
}

fn pill_path(rt: &mut Runtime<State>, frames: usize) -> Vec<f32> {
    let thumb = |rt: &Runtime<State>| rect(rt, "range-pill")[0];
    (0..frames)
        .map(|_| {
            rt.frame(FRAME);
            thumb(rt)
        })
        .collect()
}

#[test]
fn the_pill_slides_on_the_curve_of_the_web_and_turns_round_where_it_is() {
    let mut rt = open(controls);
    let (from, to) = (rect(&rt, "range:1h")[0], rect(&rt, "range:7d")[0]);
    assert!((rect(&rt, "range-pill")[0] - from).abs() < 0.01);
    let (x, y) = middle(&rt, "range:7d");
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    let path = pill_path(&mut rt, 16);
    let curve = hw_kit::motion::EASE_IN_OUT;
    for (at, x) in path.iter().enumerate().take(13) {
        let near = [at, at + 1].map(|frame| {
            let share = curve.eval((frame as f64 * FRAME / 0.22).min(1.0) as f32);
            (from + (to - from) * share - x).abs()
        });
        assert!(near[0].min(near[1]) < 2.0, "frame {at}: {path:?}");
    }
    assert!((path[15] - to).abs() < 0.01, "{path:?}");

    click(&mut rt, "range:1h");
    let back = pill_path(&mut rt, 6);
    let turned = *back.last().unwrap();
    assert!(turned < to && turned > from, "{back:?}");
    let (x, y) = middle(&rt, "range:7d");
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    let again = pill_path(&mut rt, 20);
    assert!(
        (again[0] - turned).abs() < 20.0,
        "jumped: {turned} {again:?}"
    );
    assert!((again[19] - to).abs() < 0.01);
}

#[test]
fn keys_and_reduced_motion_land_the_pill_at_once() {
    let mut rt = open(controls);
    rt.update(|_, tx| tx.focus("range:7d", true));
    rt.frame(FRAME);
    strike(&mut rt, space());
    rt.frame(FRAME);
    assert_eq!(rect(&rt, "range-pill")[0], rect(&rt, "range:7d")[0]);

    let mut rt = open(controls);
    rt.set_system_reduced_motion(true);
    rt.frame(FRAME);
    click(&mut rt, "range:7d");
    rt.frame(FRAME);
    assert_eq!(rect(&rt, "range-pill")[0], rect(&rt, "range:7d")[0]);
    let knob = rect(&rt, "knob")[0];
    click(&mut rt, "atoggle");
    rt.frame(FRAME);
    assert_eq!(rect(&rt, "knob")[0], knob + 12.0);
}

#[test]
fn a_key_lands_the_switch_at_once() {
    let mut rt = open(controls);
    let knob = rect(&rt, "knob")[0];
    rt.update(|_, tx| tx.focus("atoggle", true));
    rt.frame(FRAME);
    strike(&mut rt, space());
    assert_eq!(rect(&rt, "knob")[0], knob + 12.0);
}

#[test]
fn a_meter_says_and_shows_its_share() {
    fn view(s: &State, cx: &mut Cx<State>) -> El {
        let t = &theme(s);
        hw_kit::page(t, cx)
            .items_start()
            .child(meter(t, "Disk", 75.0, Severity::Warn).key("disk"))
    }
    let rt = open(view);
    assert_eq!(rect(&rt, "disk")[2], 44.0);
    assert_eq!(rect(&rt, "share")[2], 33.0);
    let said = node(&rt, "disk").to_string();
    assert!(said.contains("Disk") && said.contains("75"), "{said}");
}

#[test]
fn the_switch_moves_its_knob_and_keeps_its_place() {
    let mut rt = open(controls);
    let (track, knob) = (rect(&rt, "atoggle"), rect(&rt, "knob"));
    assert_eq!(&track[2..], [30.0, 18.0]);
    click(&mut rt, "atoggle");
    wait(&mut rt, 0.06);
    let way = rect(&rt, "knob")[0] - knob[0];
    assert!(way > 3.0 && way < 12.0, "{way}");
    wait(&mut rt, 0.2);
    assert!((rect(&rt, "knob")[0] - knob[0] - 12.0).abs() < 0.01);
    assert_eq!(rect(&rt, "atoggle"), track);
}

#[test]
fn a_field_takes_typing_and_a_password_never_shows_it() {
    let mut rt = open(controls);
    for key in ["ac-name", "password"] {
        click(&mut rt, key);
        for letter in ["a", "d", "q"] {
            strike(&mut rt, Key::Text(letter.into()));
        }
    }
    assert_eq!(rt.state.name.text, "adq");
    assert_eq!(rt.state.secret.text, "adq");
    let tree = rt.accessibility_json().to_string();
    assert_eq!(tree.matches("adq").count(), 1, "{tree}");
    assert!(rect(&rt, "ac-name")[2] > 200.0);
}

#[test]
fn a_row_that_holds_controls_leaves_their_presses_to_them() {
    let mut rt = open(controls);
    click(&mut rt, "rule:offline");
    assert_eq!(rt.state.pressed, ["rule"]);
    let [x, y, w, h] = rect(&rt, "row:offline");
    rt.pointer_down(x + w - 20.0, y + h / 2.0);
    rt.pointer_up(x + w - 20.0, y + h / 2.0);
    rt.frame(FRAME);
    assert_eq!(rt.state.pressed, ["rule", "row"]);
}

#[test]
fn copy_writes_the_whole_command() {
    let mut rt = open(controls);
    click(&mut rt, "copy");
    let copied = rt.take_copy_request().unwrap();
    assert_eq!(
        copied.content().text(),
        "hw agent enroll --token hwe_TESTTESTTEST"
    );
}

#[test]
fn a_skeleton_holds_still_under_reduced_motion() {
    fn view(s: &State, cx: &mut Cx<State>) -> El {
        let t = &theme(s);
        hw_kit::page(t, cx).child(bone(t, 0.5, 24.0))
    }
    let mut rt = open(view);
    wait(&mut rt, 0.3);
    assert!(rt.frame(FRAME), "the sweep runs");
    rt.set_system_reduced_motion(true);
    wait(&mut rt, 0.1);
    assert!(!rt.frame(FRAME), "the sweep stops");
}

#[test]
fn a_table_draws_only_the_rows_in_view_and_keeps_its_columns_in_line() {
    let mut rt = open(hosts);
    let rows = |rt: &Runtime<State>| {
        let keys = rt.elements().into_iter().filter_map(|e| e.key);
        keys.filter(|key| key.starts_with("host-")).count()
    };
    assert!((27..120).contains(&rows(&rt)), "{}", rows(&rt));
    let table = rt.accessibility_json().to_string();
    for word in ["\"table\"", "column-header", "\"Hosts\"", "row-header"] {
        assert!(table.contains(word), "{word}");
    }
    assert!(table.contains("No heartbeat"));
    let (first, second) = (rect(&rt, "host-0"), rect(&rt, "host-1"));
    assert_eq!((first[3], second[1] - first[1]), (38.0, 38.0));

    click(&mut rt, "host-1");
    assert_eq!(rt.state.pressed, ["host-1"]);
    click(&mut rt, "sort:cpu");
    assert_eq!(rt.state.sorted, Some(("cpu", SortDir::Descending)));
    rt.update(|_, tx| tx.focus("sort:name", true));
    rt.frame(FRAME);
    strike(&mut rt, Key::Enter);
    assert_eq!(rt.state.sorted, Some(("name", SortDir::Descending)));

    rt.update(|_, tx| tx.scroll_to_instant("view", 0.0, 20_000.0));
    wait(&mut rt, 0.1);
    assert!(rt.presented("host-530").is_some());
    assert!(rt.presented("host-1").is_none());
}
