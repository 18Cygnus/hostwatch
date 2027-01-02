use hw_kit::controls::{
    Choice, badge, button, checkbox, chip, divider, field, icon_button, key_cap, password, pill,
    switch, tabs, tag, vertical_divider,
};
use hw_kit::text::{self, say};
use hw_kit::{Theme, icons};
use rune::{El, col, row};

use crate::Gallery;

fn line() -> El {
    row().flex_wrap().items_center().gap(12.0)
}

fn nothing(_: &mut Gallery) {}

pub fn buttons(s: &Gallery, t: &Theme) -> El {
    let busy = if s.busy { "Running…" } else { "Run now" };
    col()
        .gap(14.0)
        .child(
            line()
                .child(
                    button(t, "Add host")
                        .primary()
                        .icon(&icons::PLUS)
                        .key("addhost")
                        .on_press(nothing),
                )
                .child(button(t, "Sign out").key("signout").on_press(nothing))
                .child(
                    button(t, "Mute")
                        .icon(&icons::BELLOFF)
                        .key("mute")
                        .on_press(nothing),
                )
                .child(
                    button(t, "Delete server")
                        .danger()
                        .key("delete")
                        .on_press(nothing),
                )
                .child(
                    button(t, busy)
                        .busy(s.busy)
                        .key("run")
                        .on_press(|s: &mut Gallery| s.busy = true),
                )
                .child(
                    button(t, "Retry now")
                        .compact()
                        .key("retry")
                        .on_press(nothing),
                ),
        )
        .child(
            line()
                .child(
                    button(t, "Save name")
                        .primary()
                        .disabled(true)
                        .key("save")
                        .on_press(nothing),
                )
                .child(
                    button(t, "Acknowledge")
                        .blocked(Some("Needs a connection. Reconnect first."))
                        .key("move:ack")
                        .on_press(nothing),
                )
                .child(
                    icon_button(t, &icons::BACK, "Back")
                        .key("back")
                        .on_press(nothing),
                )
                .child(
                    icon_button(t, &icons::SUN, "Switch theme")
                        .tool()
                        .key("theme")
                        .on_press(nothing),
                )
                .child(
                    icon_button(t, &icons::X, "Close")
                        .close()
                        .key("close")
                        .on_press(nothing),
                )
                .child(
                    icon_button(t, &icons::X, "Close, not now")
                        .close()
                        .disabled(true)
                        .key("closed")
                        .on_press(nothing),
                ),
        )
}

pub fn pills(s: &Gallery, t: &Theme) -> El {
    let states = [
        Choice::new("open", "Open").count(1),
        Choice::new("acked", "Acknowledged").count(0),
        Choice::new("resolved", "Resolved").count(12),
    ];
    line()
        .gap(24.0)
        .child(
            pill(t, "range", ["1h", "24h", "7d"], s.range)
                .label("Range")
                .on_pick(|s: &mut Gallery, at| s.range = at),
        )
        .child(
            row().w(307.0).child(
                tabs(t, "itab", states, s.tab)
                    .label("Incidents")
                    .on_pick(|s: &mut Gallery, at| s.tab = at)
                    .grow(1.0),
            ),
        )
}

pub fn toggles(s: &Gallery, t: &Theme) -> El {
    let chips = ["All", "Firing", "Muted"].into_iter().enumerate();
    let chips = chips.map(|(at, word)| {
        chip(t, word, s.filter == at)
            .count(8 - at * 3)
            .key(format!("filter:{at}"))
            .on_toggle(move |s: &mut Gallery| s.filter = at)
    });
    line()
        .gap(24.0)
        .child(row().gap(6.0).children(chips))
        .child(
            switch(t, "Disk is almost full", s.on)
                .key("atoggle")
                .on_toggle(|s: &mut Gallery| s.on = !s.on),
        )
        .child(
            switch(t, "Needs a connection", true)
                .blocked(Some("Needs a connection. Reconnect first."))
                .key("atoggle:off")
                .on_toggle(nothing),
        )
        .child(
            checkbox(t, "Also sign out my other devices", s.ticked)
                .key("others")
                .on_toggle(|s: &mut Gallery| s.ticked = !s.ticked),
        )
        .child(
            checkbox(t, "Not for you", true)
                .disabled(true)
                .key("never")
                .on_toggle(nothing),
        )
}

pub fn small(_: &Gallery, t: &Theme) -> El {
    line()
        .child(badge(t, 2))
        .child(badge(t, 128))
        .child(tag(t, "Soon"))
        .child(key_cap(t, "↑"))
        .child(key_cap(t, "↓"))
        .child(key_cap(t, "Esc"))
        .child(say("to switch", text::META, t.faint))
        .child(row().h(18.0).child(vertical_divider(t)))
        .child(col().w(180.0).child(divider(t)))
}

pub fn fields(s: &Gallery, t: &Theme) -> El {
    let boxed = |field: El| col().w(290.0).child(field);
    line()
        .child(boxed(
            field(t, "Display name", &s.name)
                .key("ac-name")
                .on_edit(|s: &mut Gallery| &mut s.name),
        ))
        .child(boxed(
            field(t, "Hub address", &s.address)
                .key("address")
                .placeholder("https://hub.example.com")
                .mono()
                .on_edit(|s: &mut Gallery| &mut s.address),
        ))
        .child(boxed(
            password(t, "Password", &s.password)
                .key("password")
                .on_edit(|s: &mut Gallery| &mut s.password),
        ))
        .child(boxed(
            field(t, "Email", &s.wrong)
                .key("email")
                .invalid(true)
                .on_edit(|s: &mut Gallery| &mut s.wrong),
        ))
        .child(boxed(
            field(t, "Role", &s.fixed)
                .key("role")
                .disabled(true)
                .on_edit(|s: &mut Gallery| &mut s.fixed),
        ))
}
