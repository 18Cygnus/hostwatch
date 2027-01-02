use rune::{Color, Cx, El, TextStyle, Tx, col, el, row, text};

use super::{Device, settings::Theme, wallet::Job, wallet::SignIn};

struct Look {
    bg: Color,
    panel: Color,
    text: Color,
    muted: Color,
    accent: Color,
}

impl Look {
    fn of(dark: bool) -> Self {
        let [bg, panel, text, muted, accent] = if dark {
            [0x0b0d10, 0x111419, 0xedeef0, 0x9ba1a6, 0x2dd4bf]
        } else {
            [0xf6f6f7, 0xffffff, 0x111113, 0x60646c, 0x0f766e]
        }
        .map(Color::srgb);
        Self {
            bg,
            panel,
            text,
            muted,
            accent,
        }
    }

    fn words(&self, content: impl Into<String>, size: f32, weight: f32, color: Color) -> El {
        text(content.into())
            .font(TextStyle::new(size, weight))
            .color(color)
    }

    fn button(
        &self,
        key: &'static str,
        label: &'static str,
        primary: bool,
        press: impl Fn(&mut Device, &mut Tx) + 'static,
    ) -> El {
        let (fill, ink, shade) = if primary {
            (self.text, self.bg, self.bg.alpha(0.22))
        } else {
            (self.panel, self.text, self.text.alpha(0.09))
        };
        row()
            .key(key)
            .role("button")
            .label(label)
            .focusable(true)
            .h(32.0)
            .px(12.0)
            .center()
            .radius(9.0)
            .fill(fill)
            .border(1.0, self.text.alpha(0.14))
            .hover(shade.alpha(0.05))
            .press(shade)
            .on_press(press)
            .child(self.words(label, 12.5, 500.0, ink))
    }

    fn line(&self, name: &str, hint: String) -> El {
        row().w_full().py(16.0).gap(16.0).center_y().child(
            col()
                .grow(1.0)
                .gap(3.0)
                .child(self.words(name, 14.0, 500.0, self.text))
                .child(self.words(hint, 13.0, 400.0, self.muted)),
        )
    }

    fn rule(&self) -> El {
        el().w_full().h(1.0).fill(self.text.alpha(0.08))
    }

    fn themes(&self, chosen: Theme) -> El {
        let mut group = row()
            .role("radiogroup")
            .label("Theme")
            .px(3.0)
            .py(3.0)
            .radius(10.0)
            .fill(self.text.alpha(0.07));
        for theme in Theme::ALL {
            let on = theme == chosen;
            group = group.child(
                row()
                    .key(theme.name())
                    .role("radio")
                    .label(theme.name())
                    .checked(on)
                    .focusable(true)
                    .h(28.0)
                    .px(12.0)
                    .center()
                    .radius(7.0)
                    .fill(if on {
                        self.panel
                    } else {
                        self.panel.alpha(0.0)
                    })
                    .border(1.0, self.text.alpha(if on { 0.08 } else { 0.0 }))
                    .press(self.text.alpha(0.09))
                    .on_press(move |device: &mut Device, _: &mut Tx| device.set_theme(theme))
                    .child(self.words(
                        theme.name(),
                        12.5,
                        500.0,
                        if on { self.text } else { self.muted },
                    )),
            );
        }
        group
    }

    fn switch(&self, on: bool) -> El {
        row()
            .key("login")
            .role("switch")
            .label("Start at login")
            .checked(on)
            .focusable(true)
            .w(36.0)
            .h(20.0)
            .px(2.0)
            .py(2.0)
            .radius(10.0)
            .fill(if on {
                self.accent
            } else {
                self.text.alpha(0.14)
            })
            .press(self.text.alpha(0.09))
            .on_press(move |device: &mut Device, _: &mut Tx| device.login(Some(!on)))
            .child(el().w(if on { 16.0 } else { 0.0 }).h(16.0))
            .child(el().w(16.0).h(16.0).radius(8.0).fill(Color::srgb(0xffffff)))
    }

    fn sign_in(&self, sign_in: &SignIn) -> El {
        let line = self.line("Sign-in", sign_in.says());
        match sign_in {
            SignIn::Asking { .. } | SignIn::Absent => line,
            SignIn::Kept => line.child(self.button("forget", "Forget sign-in", false, |d, _| {
                d.wallet.ask(Job::Delete)
            })),
            SignIn::Missing | SignIn::Locked | SignIn::Refused | SignIn::Failed(_) => {
                line.child(self.button("retry", "Try again", false, |d, _| d.wallet.ask(Job::Read)))
            }
        }
    }

    fn question(&self, held: &str) -> El {
        col()
            .key("question")
            .role("alertdialog")
            .label("Quit hostwatch?")
            .w_full()
            .px(16.0)
            .py(16.0)
            .gap(12.0)
            .radius(14.0)
            .fill(self.panel)
            .border(1.0, self.text.alpha(0.14))
            .child(self.words("Quit hostwatch?", 14.0, 600.0, self.text))
            .child(self.words(held, 13.0, 400.0, self.muted))
            .child(
                row()
                    .gap(8.0)
                    .child(self.button("leave", "Quit anyway", true, Device::agree))
                    .child(self.button("stay", "Stay", false, Device::stay)),
            )
    }
}

pub fn view(device: &Device, cx: &mut Cx<Device>) -> El {
    let size = cx.window_size();
    if size.0 > 0.0 {
        device.window.set(Some((size, cx.is_maximized())));
    }
    let dark = match device.settings.theme() {
        Theme::System => cx.system_dark(),
        theme => theme == Theme::Dark,
    };
    let look = Look::of(dark);
    let mut page = col()
        .w_full()
        .max_w(560.0)
        .child(look.words("This device", 20.0, 600.0, look.text))
        .child(el().h(12.0));
    if device.asking
        && let Some(held) = &device.hold
    {
        page = page.child(look.question(held));
    }
    if let Some(incident) = &device.incident {
        page = page.child(look.line("Incident", incident.clone()));
    }
    let login = device
        .login_trouble
        .clone()
        .unwrap_or_else(|| "Opens in the tray when you sign in.".into());
    let rows = col()
        .key("rows")
        .w_full()
        .child(
            look.line("Theme", "Follows the system unless you pick one.".into())
                .child(look.themes(device.settings.theme())),
        )
        .child(look.rule())
        .child(
            look.line("Start at login", login)
                .child(look.switch(device.settings.start_at_login())),
        )
        .child(look.rule())
        .child(look.sign_in(&device.wallet.sign_in))
        .child(look.rule())
        .child(
            look.line(
                "Quit",
                "Closing the window keeps hostwatch in the tray.".into(),
            )
            .child(look.button("quit", "Quit hostwatch", false, |_, tx| tx.request_quit())),
        );
    let page = page.child(rows);
    col()
        .w_full()
        .h_full()
        .px(28.0)
        .py(28.0)
        .fill(look.bg)
        .child(page)
}
