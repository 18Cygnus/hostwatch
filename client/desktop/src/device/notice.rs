use rune::AppHandle;
use rune_notify::{Notification, Urgency};

use super::{Device, tray};

pub const ACKNOWLEDGE: &str = "acknowledge";

pub struct Notice {
    pub incident: String,
    pub title: String,
    pub body: String,
    pub urgent: bool,
}

pub fn notification(notice: &Notice) -> Notification {
    Notification::new(&notice.incident, &notice.title)
        .body(&notice.body)
        .action(ACKNOWLEDGE, "Acknowledge")
        .action("open", "Open")
        .urgency(if notice.urgent {
            Urgency::Critical
        } else {
            Urgency::Normal
        })
}

pub fn post(notice: &Notice) {
    if !rune_notify::post(&notification(notice)) {
        eprintln!("the notification was not sent: {}", notice.incident);
    }
}

pub fn withdraw(incident: &str) {
    rune_notify::remove(&[incident]);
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
