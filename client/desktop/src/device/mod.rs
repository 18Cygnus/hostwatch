#[cfg(debug_assertions)]
mod feed;
mod hub;
mod link;
mod notice;
mod page;
mod settings;
mod tray;
mod wallet;

#[cfg(test)]
mod tests;

use std::{cell::Cell, env, ffi::OsString, sync::Arc, thread, time::Duration};

use hw_core::{Core, Secret};
use hw_state::{Picture, Write};
pub use page::view;
use rune::{
    App, AppHandle, AppSpec, ColorScheme, QuitReason, QuitResponse, Tx,
    credentials::Credentials,
    login_item::{self, LoginItemError, LoginItemOptions, LoginItemStatus},
    prefs::Prefs,
    task,
    tray::Tray,
};
use signal_hook::{
    consts::{SIGINT, SIGTERM},
    iterator::Signals,
};

use self::{
    notice::Notices,
    settings::{Settings, Theme},
    tray::Health,
    wallet::Wallet,
};

const ID: &str = "dev.hostwatch.Desktop";
const NAME: &str = "hostwatch";
const SCHEME: &str = "hostwatch";

pub struct Device {
    handle: AppHandle<Device>,
    settings: Settings,
    wallet: Wallet,
    tray: Option<Tray>,
    health: Health,
    open: u32,
    incident: Option<String>,
    core: Core,
    picture: Arc<Picture>,
    notices: Notices,
    session: Option<Secret>,
    sign_in_trouble: Option<String>,
    window: Cell<Option<((f32, f32), bool)>>,
    login_trouble: Option<String>,
    hold: Option<String>,
    asking: bool,
    agreed: bool,
}

impl Device {
    fn new(
        handle: AppHandle<Device>,
        settings: Settings,
        store: Credentials,
        tray: Option<Tray>,
        notices: Notices,
    ) -> Self {
        let core = hub::start(handle.clone()).expect("a thread for the hub");
        let mut device = Self {
            wallet: Wallet::new(store, handle.clone()),
            handle,
            settings,
            tray,
            health: Health::Offline,
            open: 0,
            incident: None,
            core,
            picture: Arc::default(),
            notices,
            session: None,
            sign_in_trouble: None,
            window: Cell::new(None),
            login_trouble: None,
            hold: None,
            asking: false,
            agreed: false,
        };
        device.set_theme(device.settings.theme());
        device.find_session();
        device
    }

    fn show(&mut self, (health, open): (Health, u32)) {
        if (self.health, self.open) == (health, open) {
            return;
        }
        (self.health, self.open) = (health, open);
        if let Some(tray) = &self.tray {
            tray::show(tray, health, open);
        }
    }

    fn clicked(&mut self, incident: String, action: Option<&str>) {
        if cfg!(debug_assertions) {
            eprintln!("clicked {action:?} {incident}");
        }
        if action == Some(notice::ACKNOWLEDGE) {
            self.core.act(Write::Acknowledge(incident));
        } else if ![notice::SUMMARY, notice::SESSION].contains(&incident.as_str()) {
            self.incident = Some(incident);
        }
    }

    fn open_link(&mut self, url: &str) {
        if let Some(incident) = link::incident(url) {
            if cfg!(debug_assertions) {
                eprintln!("link {incident}");
            }
            self.incident = Some(incident.to_owned());
        }
        self.handle.open();
    }

    fn set_theme(&mut self, theme: Theme) {
        self.settings.set_theme(theme);
        self.handle.set_color_scheme(match theme {
            Theme::System => ColorScheme::System,
            Theme::Dark => ColorScheme::Dark,
            Theme::Light => ColorScheme::Light,
        });
    }

    fn login(&self, wanted: Option<bool>) {
        let handle = self.handle.clone();
        task::spawn("login item", move || {
            let options = LoginItemOptions::new()
                .app_id(ID)
                .display_name(NAME)
                .arg("--tray");
            let outcome = match wanted {
                Some(on) => login_item::set_enabled_with(on, &options),
                None => Ok(login_item::status_with(&options)),
            };
            handle.update(move |device, _| device.login_answered(outcome));
        })
        .ok();
    }

    fn login_answered(&mut self, outcome: Result<LoginItemStatus, LoginItemError>) {
        match outcome {
            Ok(status) => {
                self.settings.set_start_at_login(status.is_enabled());
                self.login_trouble = None;
            }
            Err(error) => {
                self.login_trouble = Some(format!("Start at login did not change: {error}"));
            }
        }
    }

    fn leave(&mut self, reason: QuitReason) -> QuitResponse {
        let agreed = std::mem::take(&mut self.agreed);
        if reason == QuitReason::SessionEnd || agreed || self.hold.is_none() {
            return QuitResponse::Quit;
        }
        self.asking = true;
        self.handle.open();
        QuitResponse::Defer
    }

    fn agree(&mut self, tx: &mut Tx) {
        (self.asking, self.agreed) = (false, true);
        tx.quit();
    }

    fn stay(&mut self, tx: &mut Tx) {
        self.asking = false;
        tx.cancel_quit();
    }

    fn closed(&mut self, tx: &mut Tx) {
        if self.asking {
            self.stay(tx);
        }
        self.save_window();
    }

    fn save_window(&mut self) {
        if let Some((size, maximized)) = self.window.get() {
            self.settings.set_window(size, maximized);
        }
    }
}

fn app(spec: AppSpec<Device>) -> App<Device> {
    App::new(spec)
        .keep_running()
        .tab_visits_controls(true)
        .on_close(Device::closed)
        .on_quit(|device, _| device.save_window())
        .on_quit_cleanup(Duration::from_secs(5), |device, cleanup, _| {
            device.core.finish(device.wallet.finisher(cleanup))
        })
        .on_quit_request_with_reason(|device, reason, _| device.leave(reason))
        .on_open_url(|device, url, _| device.open_link(url))
        .on_open_args(|device, launch, _| {
            if !stays_in_the_tray(launch.args) {
                device.handle.open();
            }
        })
}

fn stays_in_the_tray(args: impl IntoIterator<Item = OsString>) -> bool {
    args.into_iter().any(|arg| arg == "--tray")
}

fn on_signal(act: impl Fn() + Send + 'static) {
    match Signals::new([SIGTERM, SIGINT]) {
        Ok(mut signals) => drop(thread::spawn(move || signals.forever().for_each(|_| act()))),
        Err(error) => eprintln!("signals end the app at once: {error}"),
    }
}

fn end_session(handle: &AppHandle<Device>) {
    let app = handle.clone();
    handle.request_quit_then(QuitReason::SessionEnd, move |agreed| {
        if agreed {
            app.quit();
        }
    });
}

pub fn run(spec: AppSpec<Device>) {
    let real = !rune::is_headless();
    rune::set_app_id(ID);
    rune::url_schemes([SCHEME]);
    if real {
        if !rune::single_instance(ID) {
            return;
        }
        rune_notify::register(&rune_notify::Identity::new(ID, NAME)).ok();
        rune_notify::prepare();
    }
    let settings = Settings::new(if real {
        Prefs::open(ID)
    } else {
        Prefs::memory()
    });
    let mut app = app(spec);
    let handle = app.handle();
    if let Some(window) = settings.window() {
        app = app.window_placement(window);
    }
    if stays_in_the_tray(env::args_os()) {
        app = app.windowless();
    }
    let tray = real.then(|| tray::start(&handle)).flatten();
    if real {
        notice::listen(handle.clone());
        let ending = handle.clone();
        on_signal(move || end_session(&ending));
        drop(handle.register_url_scheme(SCHEME));
    }
    app.init(move || {
        let device = Device::new(
            handle,
            settings,
            Credentials::system(),
            tray,
            Notices::system(),
        );
        device.login(None);
        #[cfg(debug_assertions)]
        feed::start(device.handle.clone());
        device
    })
    .run();
}
