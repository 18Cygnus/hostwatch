use std::fs;
use std::path::Path;

use hw_kit::blocks::{
    Column, Copied, Reading, Row, Silent, Stat, Tone, banner, copy_box, empty, group_head,
    list_row, meter, name_button, notice, number_strip, page_head, raised, reading_card,
    section_head, skeleton_strip, skeleton_table, table,
};
use hw_kit::controls::{
    Choice, badge, button, checkbox, chip, field, icon_button, key_cap, password, pill, switch,
    tabs, tag,
};
use hw_kit::icons::{self, LogoColour, Severity, severity};
use hw_kit::text::{self, quiet, say};
use hw_kit::{Mode, Scheme, Theme};
use rune::rune_json::{Value, json};
use rune::runtime::{PaintCommand, PaintTextRun};
use rune::tooling::{HeadlessStepper, HeadlessStepperConfig};
use rune::{AppSpec, Color, Cx, El, TextEdit, col, el, row};
use rune_headless::table::SortDir;

use crate::states::Picture;

const MARGIN: f32 = 16.0;

struct Bench {
    mode: Mode,
    part: String,
    look: String,
    width: f32,
    height: f32,
    ground: Color,
    edit: TextEdit,
    secret: TextEdit,
}

fn view(s: &Bench, cx: &mut Cx<Bench>) -> El {
    let t = &Theme::new(Scheme::Hostwatch, s.mode);
    let part = col()
        .key("part")
        .items_start()
        .absolute(MARGIN, MARGIN)
        .min_w(s.width)
        .child(draw(s, t));
    hw_kit::page(t, cx).fill(s.ground).child(part)
}

fn nothing(_: &mut Bench) {}

const HOSTS: &[Column] = &[
    Column::new("name", "Host").wide(160.77),
    Column::new("group", "Group").wide(94.04),
    Column::new("region", "Region").plain().wide(90.07),
    Column::new("cpu", "CPU").end().wide(74.3),
    Column::new("mem", "Memory").end().wide(81.28),
    Column::new("disk", "Disk").end().wide(74.0),
    Column::new("load", "Load 15m").end().wide(88.9),
    Column::new("net", "Net").end().wide(95.1),
    Column::new("up", "Uptime").plain().end().wide(73.5),
    Column::new("trend", "CPU · 24h").plain().share(1.0),
];

fn draw(s: &Bench, t: &Theme) -> El {
    let w = s.width;
    let is = |look: &str| s.look == look;
    let wide = |part: El| part.w(w);
    let blocked = is("disabled").then_some("Needs a connection. Reconnect first.");
    match s.part.as_str() {
        "button-primary" => button(t, "Add host")
            .primary()
            .icon(&icons::PLUS)
            .disabled(is("disabled"))
            .key("at")
            .on_press(nothing),
        "button" => button(t, "Sign out").blocked(blocked).key("at").on_press(nothing),
        "button-danger" => button(t, "Revoke session").danger().key("at").on_press(nothing),
        "button-busy" => button(t, if is("busy") { "Running…" } else { "Run now" })
            .room_for("Running…")
            .busy(is("busy"))
            .key("at")
            .on_press(nothing),
        "icon-back" => icon_button(t, &icons::BACK, "Back").key("at").on_press(nothing),
        "icon-tool" => icon_button(t, &icons::SLIDERS, "Customize")
            .tool()
            .key("at")
            .on_press(nothing),
        "icon-close" => icon_button(t, &icons::X, "Close")
            .close()
            .key("at")
            .on_press(nothing),
        "pill" | "pill-chosen" => {
            pill(t, "range", ["1h", "24h", "7d"], 1).on_pick(|_: &mut Bench, _| {})
        }
        "tabs" => wide(
            tabs(
                t,
                "itab",
                [
                    Choice::new("open", "Open").count(1),
                    Choice::new("acked", "Acknowledged").count(0),
                    Choice::new("resolved", "Resolved").count(0),
                ],
                0,
            )
            .snug()
            .on_pick(|_: &mut Bench, _| {}),
        ),
        "chip" => chip(t, "Firing", false).count(3).key("at").on_toggle(nothing),
        "chip-on" => chip(t, "All", true).count(8).key("at").on_toggle(nothing),
        "switch-on" | "switch-off" => switch(t, "Rule", s.part == "switch-on")
            .blocked(blocked)
            .key("at")
            .on_toggle(nothing),
        "checkbox-on" | "checkbox-off" => checkbox(t, "db", s.part == "checkbox-on")
            .disabled(is("disabled"))
            .key("at")
            .on_toggle(nothing),
        "badge" => badge(t, 2),
        "tag" => tag(t, "Soon"),
        "key-cap" => key_cap(t, "↑"),
        "field" => wide(
            field(t, "Display name", &s.edit)
                .key("at")
                .invalid(is("error"))
                .on_edit(|s: &mut Bench| &mut s.edit),
        ),
        "password" => wide(
            password(t, "Password", &s.secret)
                .key("at")
                .on_edit(|s: &mut Bench| &mut s.secret),
        ),
        "card" => wide(
            reading_card(
                t,
                Reading {
                    label: "CPU",
                    value: "23".to_owned(),
                    unit: "%",
                    hint: "load 0.62 on 4 cores".to_owned(),
                    warns: false,
                },
            )
            .child(el().h(40.0)),
        ),
        "raised" => wide(raised(t)).h(s.height),
        "number-strip" => {
            let stat = |label, value: &str, unit, severity| Stat {
                label,
                value: value.to_owned(),
                unit,
                severity,
            };
            wide(number_strip(
                t,
                [
                    stat("Hosts", "7", "", Severity::Ok),
                    stat("Healthy", "5", "", Severity::Ok),
                    stat("Warning", "1", "", Severity::Warn),
                    stat("Down", "1", "", Severity::Crit),
                    stat("Avg CPU", "31", "%", Severity::Ok),
                    stat("Egress", "103", "Mb/s", Severity::Ok),
                ],
            ))
        }
        "table" => wide(hosts(t, 7)),
        "table-head" => wide(table_head(t)),
        "list-row" | "list-row-current" => wide(rule(s, t)),
        "section-head" => wide(section_head(t, "Observe")),
        "group-head" => wide(group_head(
            t,
            "Wake me up",
            "Phone · pushes day or night, quiet hours too",
        )),
        "page-head" => wide(page_head(t, "Account", "Your sign-in on this hub.", None)),
        "empty" => wide(empty(
            t,
            Some(&icons::SERVER),
            "No hosts yet",
            "Install the lightweight agent on a VPS or home server with one command. It reports here by itself.",
            Some(
                button(t, "Add host")
                    .primary()
                    .icon(&icons::PLUS)
                    .on_press(nothing),
            ),
        )),
        "notice-crit" => wide(notice(
            t,
            Tone::Crit,
            "Host unreachable",
            "· The agent last reported at 15:12.",
        )),
        "notice-warn" => wide(notice(
            t,
            Tone::Warn,
            "Runbook empty:",
            "Adding a short first step helps.",
        )),
        "notice-info" => wide(notice(t, Tone::Info, "Preview:", "Affects all 12 rules.")),
        "banner-stale" => wide(
            banner(
                t,
                Tone::Warn,
                "Data last updated 48s ago",
                "· Read-only until then.",
                ("retryconn", "Retry now"),
            )
            .on_press(nothing),
        ),
        "banner-offline" => wide(
            banner(
                t,
                Tone::Crit,
                "Connection lost",
                "· Read-only until reconnected.",
                ("reconnect", "Reconnect"),
            )
            .on_press(nothing),
        ),
        "skeleton-strip" => wide(skeleton_strip(t, 6)),
        "skeleton-table" => wide(skeleton_table(
            t,
            7,
            &[
                (1.5, 0.72),
                (1.0, 0.54),
                (1.0, 0.6),
                (0.8, 0.44),
                (0.8, 0.44),
                (1.2, 0.88),
            ],
        )),
        "copy-box" => wide(
            copy_box(
                t,
                "at",
                "curl -fsSL 'https://hub.example.net/install.sh' | sudo sh -s -- --token hwe_TESTTESTTEST1",
            )
            .copied(Copied::No)
            .on_copy(|_: &mut Bench, _| {}),
        ),
        "meter" => meter(t, "CPU", 23.0, Severity::Ok),
        "logo" => icons::logo(t, LogoColour::Accent),
        other => panic!("no part {other}"),
    }
}

fn hosts(t: &Theme, rows: usize) -> El {
    table(t, "Hosts", "sort", HOSTS).rows(
        rows,
        |_: &Bench, at| format!("row-{at}").into(),
        |_, _, at| {
            let name = format!("row-{at}");
            let silent = (at == 0).then(|| Silent {
                columns: 3..9,
                words: "No heartbeat · 18 min".to_owned(),
                detail: "last report",
                time: "15:12:00".to_owned(),
            });
            let cells = HOSTS.iter().map(|_| row()).collect();
            Row {
                name,
                cells,
                silent,
            }
        },
        |_, _| {},
        |_, _| {},
    )
}

fn table_head(t: &Theme) -> El {
    const CPU: &[Column] = &[Column::new("cpu", "CPU").end().share(1.0)];
    table(t, "Hosts", "sort", CPU)
        .sorted("name", SortDir::Ascending)
        .rows(
            0,
            |_: &Bench, _| "".into(),
            |_, _, _| unreachable!(),
            |_, _| {},
            |_, _| {},
        )
}

fn rule(s: &Bench, t: &Theme) -> El {
    let current = s.part == "list-row-current";
    let (name, sentence, last) = if current {
        (
            "Disk almost full",
            "Any disk above 90%",
            "Firing · db-1 · 40 min",
        )
    } else {
        (
            "Host offline",
            "Any disk above 90%",
            "Firing · edge-jk-1 · 15 min",
        )
    };
    let mark = if current {
        severity(t, Severity::Warn, 14.0, "Warning")
    } else {
        severity(t, Severity::Crit, 14.0, "Down")
    };
    let words = col()
        .gap(2.0)
        .grow(1.0)
        .flex_basis(0.0)
        .min_w(0.0)
        .child(name_button(t, name, "name", nothing))
        .child(quiet(t, sentence, text::SMALL, t.faint).truncate());
    let content = row()
        .items_center()
        .gap(14.0)
        .child(
            row()
                .items_center()
                .gap(10.0)
                .w(211.0)
                .child(mark)
                .child(words),
        )
        .child(quiet(t, "All hosts", text::SMALL, t.muted).w(108.0))
        .child(
            say(last, text::flowing(text::SMALL_MEDIUM), t.text)
                .w(150.0)
                .truncate(),
        )
        .child(row().grow(1.0))
        .child(switch(t, name, true).on_toggle(nothing));
    list_row(t, name, content)
        .holds_controls()
        .current(current)
        .key("at")
        .on_press(nothing)
}

fn target(part: &str) -> &'static str {
    match part {
        "pill" => "range:1h",
        "pill-chosen" => "range:24h",
        "tabs" => "itab:acked",
        "table" => "row-2",
        "table-head" => "sort:cpu",
        _ => "at",
    }
}

fn line(run: &PaintTextRun, opacity: f32) -> Option<Value> {
    let words = run.display[run.bytes.clone()].trim();
    let last = run.clusters.last()?;
    let size = run.style.size;
    let (ascent, descent) = if run.style.family == rune::Family::Mono {
        (1.02, 0.3)
    } else {
        (1.005, 0.295)
    };
    let (ascent, descent) = ((size * ascent).round(), (size * descent).round());
    let encode = rune::color::srgb_encode;
    let ink = [
        encode(run.color.r),
        encode(run.color.g),
        encode(run.color.b),
        run.color.a * opacity,
    ];
    let hex: String = ink
        .iter()
        .map(|level| format!("{:02x}", (level * 255.0).round() as u8))
        .collect();
    (!words.is_empty()).then(|| {
        json!({
            "text": words,
            "x": run.baseline_origin[0],
            "y": run.baseline_origin[1] - ascent,
            "w": last.x + last.advance,
            "h": ascent + descent,
            "looks": [{ "color": format!("#{hex}"), "weight": run.style.weight, "size": size }],
        })
    })
}

fn lines(commands: &[PaintCommand]) -> Vec<Value> {
    let mut opacity = vec![1.0];
    let mut lines = Vec::new();
    for command in commands {
        let here = opacity.last().copied().unwrap_or(1.0);
        match command {
            PaintCommand::PushOpacityGroup(share) => opacity.push(here * share),
            PaintCommand::PushTransform(_) | PaintCommand::PushClip(_) => opacity.push(here),
            PaintCommand::Pop => {
                opacity.pop();
            }
            PaintCommand::Text(run) => lines.extend(line(run, here)),
            _ => {}
        }
    }
    lines
}

fn ground(web: &Value) -> Color {
    let words = web["colour"].as_str().unwrap();
    let channels: Vec<u8> = words
        .trim_start_matches("rgb(")
        .trim_end_matches(')')
        .split(", ")
        .map(|channel| channel.parse().unwrap())
        .collect();
    Color::srgb_u8(channels[0], channels[1], channels[2])
}

pub fn draw_all(web: &str, out: &str) {
    fs::create_dir_all(out).unwrap();
    let mut names: Vec<String> = fs::read_dir(web)
        .unwrap()
        .filter_map(|file| {
            let name = file.unwrap().file_name().into_string().unwrap();
            name.strip_suffix(".json").map(str::to_owned)
        })
        .collect();
    names.sort();
    let mut gpu = None;
    for name in names {
        println!("{name}");
        let page = fs::read_to_string(Path::new(web).join(format!("{name}.json"))).unwrap();
        let page: Value = rune::rune_json::parse_owned(&page).unwrap();
        let (rest, theme) = name.split_once('@').unwrap();
        let (part, look) = rest.split_once('.').unwrap();
        let number = |value: &Value| value.as_f64().unwrap() as f32;
        let size = (number(&page["width"]), number(&page["height"]));
        let (ground, web_box) = (ground(&page), &page["boxes"][0]);
        let bench = Bench {
            mode: if theme == "dark" {
                Mode::Dark
            } else {
                Mode::Light
            },
            part: part.to_owned(),
            look: look.to_owned(),
            width: number(&web_box["w"]),
            height: number(&web_box["h"]),
            ground,
            edit: TextEdit::new("Ada Lovelace"),
            secret: TextEdit::new("correct horse battery"),
        };
        let app = hw_kit::app(AppSpec::without_init("part", size, view)).with_state(bench);
        let config = HeadlessStepperConfig::default()
            .size(size.0, size.1)
            .scale(1.0);
        let mut window = match &gpu {
            None => HeadlessStepper::new(app, config),
            Some(gpu) => HeadlessStepper::with_gpu(app, std::sync::Arc::clone(gpu), config),
        }
        .unwrap();
        gpu.get_or_insert_with(|| std::sync::Arc::clone(window.gpu()));
        window.runtime_mut().set_system_reduced_motion(true);
        window.step_frames(2).unwrap();
        let key = target(part);
        if let "hover" | "press" = look {
            let [x, y, w, h] = window.runtime().presented(key).unwrap().0;
            let (x, y) = (x + (w / 2.0).min(140.0), y + h / 2.0);
            window.runtime_mut().pointer_move(x, y);
            if look == "press" {
                window.runtime_mut().pointer_down(x, y);
            }
        }
        if look == "focus" {
            window.update(|_, tx| tx.focus(key, true));
        }
        window.step_frames(30).unwrap();
        let snapshot = window.runtime_mut().frame_snapshot(0.0).snapshot;
        let frame = window.read_rgba_buffer().unwrap();
        let file = |kind: &str| format!("{out}/{name}.{kind}");
        Picture::from(frame).save(&file("png"));
        let lines = lines(&snapshot.commands);
        let [x, y, w, h] = window.runtime().presented("part").unwrap().0;
        let page = json!({
            "width": size.0,
            "height": size.1,
            "scale": 1,
            "lines": lines,
            "boxes": [{ "key": part, "x": x, "y": y, "w": w, "h": h }],
        });
        fs::write(file("json"), page.to_string()).unwrap();
    }
}
