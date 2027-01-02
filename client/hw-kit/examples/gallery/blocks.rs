use std::borrow::Cow;

use hw_kit::blocks::{
    Column, Reading, Row, Silent, Stat, Tone, banner, card, copy_box, empty, group_head, list_row,
    meter, name_button, notice, number_strip, page_head, raised, reading_card, section_head,
    skeleton_card, skeleton_strip, skeleton_table, table,
};
use hw_kit::controls::{button, switch};
use hw_kit::icons::{Severity, severity};
use hw_kit::text::{self, mono, quiet, say};
use hw_kit::{Theme, icons};
use rune::{El, col, row};

use crate::Gallery;

fn nothing(_: &mut Gallery) {}

pub fn cards(_: &Gallery, t: &Theme) -> El {
    let reading = |label, value: &str, unit, hint: &str, warns| {
        let reading = Reading {
            label,
            value: value.to_owned(),
            unit,
            hint: hint.to_owned(),
            warns,
        };
        reading_card(t, reading).w(190.0).pb(4.0)
    };
    let fleet = raised(t).w(307.0).px(16.0).py(14.0).child(
        row()
            .justify_between()
            .child(say("Fleet health", text::CONTROL, t.muted))
            .child(say("6 of 7 healthy", text::CONTROL_MEDIUM, t.text)),
    );
    row()
        .flex_wrap()
        .items_start()
        .gap(12.0)
        .child(reading("CPU", "23", "%", "load 0.62 on 4 cores", false))
        .child(reading("Disk", "92", "%", "/ · 12.8 GB free", true))
        .child(reading(
            "Network",
            "14.2",
            "Mb/s",
            "3.1 in, 11.1 out",
            false,
        ))
        .child(fleet)
        .child(
            card(t)
                .w(190.0)
                .child(say("A plain card", text::BODY, t.body)),
        )
}

pub fn strip(_: &Gallery, t: &Theme) -> El {
    let stat = |label, value: &str, unit, severity| Stat {
        label,
        value: value.to_owned(),
        unit,
        severity,
    };
    number_strip(
        t,
        [
            stat("Hosts", "7", "", Severity::Ok),
            stat("Healthy", "5", "", Severity::Ok),
            stat("Warning", "1", "", Severity::Warn),
            stat("Down", "1", "", Severity::Crit),
            stat("Avg CPU", "31", "%", Severity::Ok),
            stat("Egress", "18.4", "Mb/s", Severity::Ok),
        ],
    )
}

const COLUMNS: &[Column] = &[
    Column::new("name", "Host").share(1.6),
    Column::new("cpu", "CPU").end().wide(110.0),
    Column::new("mem", "Memory").end().wide(110.0),
    Column::new("net", "Network").end().wide(130.0),
    Column::new("seen", "Last seen").share(1.0),
    Column::new("trend", "Last hour").plain().wide(184.0),
];

pub fn host_name(at: usize) -> String {
    format!(
        "{}-{}",
        ["web", "db", "edge-jk", "cache"][at % 4],
        at / 4 + 1
    )
}

pub fn hosts(s: &Gallery, t: &Theme) -> El {
    let (key, way) = s.sort;
    table(t, "Hosts", "sort", COLUMNS).sorted(key, way).rows(
        s.rows,
        |_: &Gallery, at| Cow::Owned(host_name(at)),
        |_, t, at| {
            let name = host_name(at);
            let mark = if at % 4 == 1 {
                severity(t, Severity::Warn, 14.0, "Warning")
            } else {
                row().size(14.0, 14.0)
            };
            let first = row()
                .items_center()
                .gap(10.0)
                .child(mark)
                .child(say(&*name, text::ROW_NAME, t.text).truncate());
            let silent = (at == 2).then(|| Silent {
                columns: 1..5,
                words: "No heartbeat · 18 min".to_owned(),
                detail: "last report",
                time: "15:12:00".to_owned(),
            });
            let number = |words: String| say(words, mono(text::SMALL), t.body);
            let cells = vec![
                first,
                number(format!("{}%", at * 7 % 90 + 3)),
                number(format!("{}%", at * 11 % 80 + 12)),
                number(format!("{} Mb/s", at * 5 % 40)),
                quiet(t, "3 s ago", text::SMALL, t.muted),
                meter(t, "Disk", (at * 7 % 90 + 3) as f64, Severity::Ok),
            ];
            Row {
                name,
                cells,
                silent,
            }
        },
        Gallery::sort_by,
        |s: &mut Gallery, at| s.opened = Some(at),
    )
}

pub fn lists(s: &Gallery, t: &Theme) -> El {
    let words = |title: El, note: &str| {
        col()
            .gap(2.0)
            .child(title)
            .child(quiet(t, note, text::SMALL, t.muted).truncate())
    };
    let plain = |at: usize, name: &str, note: &str| {
        let title = say(name, text::BODY_MEDIUM, t.text).truncate();
        list_row(t, name, words(title, note))
            .key(format!("row:{at}"))
            .current(s.opened == Some(at))
            .on_press(move |s: &mut Gallery| s.opened = Some(at))
    };
    let rule = row()
        .items_center()
        .gap(14.0)
        .child(severity(t, Severity::Crit, 14.0, "Down"))
        .child(
            words(
                name_button(t, "Host offline", "rule:offline", nothing),
                "No data from the agent for 3 min on any host",
            )
            .grow(1.0),
        )
        .child(
            switch(t, "Host offline", s.on)
                .key("atoggle:offline")
                .on_toggle(|s: &mut Gallery| s.on = !s.on),
        );
    col()
        .w_full()
        .child(col().px(28.0).pb(6.0).child(group_head(
            t,
            "Wake me up",
            "Day and night, on every channel",
        )))
        .child(
            list_row(t, "Host offline", rule)
                .holds_controls()
                .key("row:offline")
                .on_press(nothing),
        )
        .child(plain(
            0,
            "Disk is almost full",
            "Any disk above 90% for 5 min",
        ))
        .child(plain(1, "CPU is busy", "Above 95% for 10 min on any host"))
}

pub fn heads(_: &Gallery, t: &Theme) -> El {
    let back_up = button(t, "Back up now").key("bkrun").on_press(nothing);
    col()
        .gap(18.0)
        .child(page_head(
            t,
            "Backups",
            "Last backup finished 3 hours ago.",
            Some(back_up),
        ))
        .child(section_head(t, "Observe"))
}

pub fn messages(_: &Gallery, t: &Theme) -> El {
    col()
        .gap(12.0)
        .child(notice(
            t,
            Tone::Crit,
            "Host unreachable",
            "· The agent last reported at 15:14. Showing the last known values.",
        ))
        .child(notice(
            t,
            Tone::Warn,
            "Runbook empty:",
            "Adding a short first step helps when waking up at 3 AM.",
        ))
        .child(notice(
            t,
            Tone::Info,
            "One device",
            "is signed in with this account.",
        ))
        .child(
            banner(
                t,
                Tone::Warn,
                "Data last updated 48s ago",
                "· Reconnecting in 5s (attempt 2)… Read-only until then.",
                ("retryconn", "Retry now"),
            )
            .on_press(nothing),
        )
        .child(
            banner(
                t,
                Tone::Crit,
                "Connection lost",
                "· Cached snapshot from 15:14:02. Read-only until reconnected.",
                ("reconnect", "Reconnect"),
            )
            .on_press(nothing),
        )
}

pub fn empties(_: &Gallery, t: &Theme) -> El {
    let add = button(t, "Add host")
        .primary()
        .icon(&icons::PLUS)
        .key("empty:addhost")
        .on_press(nothing);
    row()
        .items_start()
        .gap(60.0)
        .child(empty(
            t,
            Some(&icons::SERVER),
            "No hosts yet",
            "Install the lightweight agent on a VPS or home server with one command. It reports here by itself.",
            Some(add),
        ))
        .child(empty(
            t,
            None,
            "Nothing here right now",
            "7 hosts are reporting. Pick another tab to see the rest.",
            None,
        ))
}

pub fn skeletons(_: &Gallery, t: &Theme) -> El {
    col().gap(16.0).child(skeleton_strip(t, 6)).child(
        row()
            .gap(16.0)
            .child(
                skeleton_table(t, 3, &[(1.5, 0.72), (1.0, 0.54), (1.0, 0.6), (0.8, 0.44)])
                    .grow(1.0),
            )
            .child(skeleton_card(t, 132.0).w(300.0)),
    )
}

pub fn copies(s: &Gallery, t: &Theme) -> El {
    col().w(520.0).child(
        copy_box(
            t,
            "copy",
            "curl -fsSL https://hub.example.com/install.sh | sudo sh -s -- --token hwe_TESTTESTTEST",
        )
        .copied(s.copied)
        .on_copy(|s: &mut Gallery, copied| s.copied = copied),
    )
}
