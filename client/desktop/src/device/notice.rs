use std::{
    sync::mpsc::{self, RecvTimeoutError},
    thread,
    time::Duration,
};

use rune::AppHandle;
use rune_notify::{Notification, Urgency};

use super::{Device, tray};

pub const ACKNOWLEDGE: &str = "acknowledge";
pub const SUMMARY: &str = "summary";
pub const SESSION: &str = "session";
const TRY_AGAIN: Duration = Duration::from_secs(2);

#[derive(Clone, Debug, PartialEq)]
pub struct Notice {
    pub id: String,
    pub title: String,
    pub body: String,
    pub urgent: bool,
    pub can_acknowledge: bool,
}

pub enum Say {
    Post(Notice),
    Withdraw(String),
}

pub struct Notices(mpsc::Sender<Say>);

impl Notices {
    pub fn start(
        post: impl Fn(&Notice) -> bool + Send + 'static,
        withdraw: impl Fn(&str) + Send + 'static,
    ) -> Self {
        let (say, said) = mpsc::channel();
        let speak = move || {
            let mut unsent: Vec<Notice> = Vec::new();
            loop {
                let next = if unsent.is_empty() {
                    said.recv().map_err(|_| RecvTimeoutError::Disconnected)
                } else {
                    said.recv_timeout(TRY_AGAIN)
                };
                match next {
                    Ok(Say::Post(notice)) => {
                        unsent.retain(|other| other.id != notice.id);
                        unsent.push(notice);
                    }
                    Ok(Say::Withdraw(id)) => {
                        unsent.retain(|other| other.id != id);
                        withdraw(&id);
                    }
                    Err(RecvTimeoutError::Timeout) => {}
                    Err(RecvTimeoutError::Disconnected) => return,
                }
                unsent.retain(|notice| !post(notice));
            }
        };
        thread::Builder::new()
            .name("notices".into())
            .spawn(speak)
            .expect("a thread for the notices");
        Self(say)
    }

    pub fn system() -> Self {
        Self::start(
            |notice| rune_notify::post(&notification(notice)),
            |id| rune_notify::remove(&[id]),
        )
    }

    pub fn say(&self, what: Say) {
        self.0.send(what).ok();
    }
}

pub fn notification(notice: &Notice) -> Notification {
    let mut out = Notification::new(&notice.id, &notice.title).body(&notice.body);
    if notice.can_acknowledge {
        out = out.action(ACKNOWLEDGE, "Acknowledge");
    }
    out.action("open", "Open").urgency(if notice.urgent {
        Urgency::Critical
    } else {
        Urgency::Normal
    })
}

pub fn listen(handle: AppHandle<Device>) {
    rune_notify::on_click(move |click| {
        let action = click.action().map(str::to_owned);
        if action.as_deref() != Some(ACKNOWLEDGE) {
            tray::forward(&handle, click.activation_token().map(str::to_owned));
        }
        handle.update(move |device, _| device.clicked(click.id, action.as_deref()));
    });
}
