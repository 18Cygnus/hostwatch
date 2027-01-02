use rune::{
    AppHandle,
    tray::{Tray, TrayEvent, TrayIcon, TrayItem, TraySpec},
};

use super::{Device, ID, NAME};

#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Health {
    Ok,
    Warn,
    Crit,
    Offline,
}

impl Health {
    pub fn picture(self) -> &'static [u8] {
        match self {
            Health::Ok => include_bytes!("icons/ok.png"),
            Health::Warn => include_bytes!("icons/warn.png"),
            Health::Crit => include_bytes!("icons/crit.png"),
            Health::Offline => include_bytes!("icons/offline.png"),
        }
    }
}

#[derive(Debug, PartialEq)]
pub enum Wish {
    Open(Option<String>),
    Quit,
}

pub fn wish(event: TrayEvent) -> Option<Wish> {
    match event {
        TrayEvent::Activate { token } => Some(Wish::Open(token)),
        TrayEvent::Menu(id) if id == "open" => Some(Wish::Open(Tray::take_activation_token())),
        TrayEvent::Menu(id) if id == "quit" => Some(Wish::Quit),
        _ => None,
    }
}

pub fn summary(health: Health, open: u32) -> String {
    match (health, open) {
        (Health::Offline, _) => "Not connected".into(),
        (_, 1) => "1 open incident".into(),
        (_, many) => format!("{many} open incidents"),
    }
}

pub fn menu(health: Health, open: u32) -> Vec<TrayItem> {
    let item = |id: &str, label: String, enabled| TrayItem::Action {
        id: id.into(),
        label,
        enabled,
    };
    vec![
        item("summary", summary(health, open), false),
        TrayItem::Separator,
        item("open", "Open hostwatch".into(), true),
        item("quit", "Quit".into(), true),
    ]
}

fn icon(health: Health) -> TrayIcon {
    TrayIcon::from_png(health.picture()).expect("the tray pictures are built in")
}

fn tooltip(health: Health, open: u32) -> String {
    format!("{NAME}: {}", summary(health, open))
}

pub fn forward(handle: &AppHandle<Device>, token: Option<String>) {
    match token {
        Some(token) => handle.activate(token),
        None => handle.open(),
    }
}

pub fn start(handle: &AppHandle<Device>) -> Option<Tray> {
    let (health, open) = (Health::Offline, 0);
    let spec = TraySpec::new(ID, NAME, icon(health))
        .tooltip(tooltip(health, open))
        .menu(menu(health, open));
    let handle = handle.clone();
    Tray::new(spec, move |event| match wish(event) {
        Some(Wish::Open(token)) => forward(&handle, token),
        Some(Wish::Quit) => handle.request_quit(),
        None => {}
    })
    .inspect_err(|error| eprintln!("no tray icon: {error}"))
    .ok()
}

pub fn show(tray: &Tray, health: Health, open: u32) {
    tray.set_icon(icon(health))
        .inspect_err(|error| eprintln!("tray icon: {error}"))
        .ok();
    tray.set_tooltip(tooltip(health, open));
    tray.set_menu(menu(health, open));
}
