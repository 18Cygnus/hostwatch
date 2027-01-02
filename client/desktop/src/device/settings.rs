use hw_core::Address;
use rune::{WindowPlacement, prefs::Prefs};

const VERSION: u32 = 1;

#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Theme {
    System,
    Dark,
    Light,
}

impl Theme {
    pub const ALL: [Theme; 3] = [Theme::System, Theme::Dark, Theme::Light];

    pub fn name(self) -> &'static str {
        match self {
            Theme::System => "System",
            Theme::Dark => "Dark",
            Theme::Light => "Light",
        }
    }
}

pub struct Settings(Prefs);

impl Settings {
    pub fn new(mut prefs: Prefs) -> Self {
        if !prefs.contains("version") {
            prefs.set("version", &VERSION).ok();
        }
        Self(prefs)
    }

    pub fn theme(&self) -> Theme {
        let stored = self.0.get::<String>("theme");
        Theme::ALL
            .into_iter()
            .find(|theme| stored.as_deref() == Some(theme.name()))
            .unwrap_or(Theme::System)
    }

    pub fn set_theme(&mut self, theme: Theme) {
        if theme != self.theme() {
            self.0.set("theme", theme.name()).ok();
        }
    }

    pub fn start_at_login(&self) -> bool {
        self.0.get("start_at_login").unwrap_or(false)
    }

    pub fn set_start_at_login(&mut self, on: bool) {
        self.0.set("start_at_login", &on).ok();
    }

    pub fn hub(&self) -> Option<Address> {
        self.0.get::<String>("hub")?.parse().ok()
    }

    pub fn set_hub(&mut self, hub: Option<&Address>) {
        match hub {
            Some(hub) => self.0.set("hub", &hub.to_string()).ok(),
            None => self.0.remove("hub").ok(),
        };
    }

    pub fn window(&self) -> Option<WindowPlacement> {
        let width = self.0.get("window.width")?;
        let height = self.0.get("window.height")?;
        Some(WindowPlacement {
            content_size: (width, height),
            maximized: self.0.get("window.maximized").unwrap_or(false),
            ..Default::default()
        })
    }

    pub fn set_window(&mut self, (width, height): (f32, f32), maximized: bool) {
        if !maximized {
            self.0.set("window.width", &(width as u32)).ok();
            self.0.set("window.height", &(height as u32)).ok();
        }
        self.0.set("window.maximized", &maximized).ok();
    }
}
