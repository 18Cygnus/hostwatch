use std::{io, sync::Arc};

use hw_core::{Address, Core, News, Secret};
use hw_state::{
    Connection, Incident, Notice as Rung, Outcome, Picture, Severity, Status, Subject, Urgency,
    Write,
};
use rune::AppHandle;

use super::{
    Device,
    notice::{Notice, SESSION, SUMMARY, Say},
    tray::Health,
    wallet::{Job, SignIn},
};

const NAMED: usize = 3;

pub fn start(handle: AppHandle<Device>) -> io::Result<Core> {
    Core::start(move |news| handle.update(move |device: &mut Device, _| device.hear(news)))
}

pub fn health(picture: &Picture) -> (Health, u32) {
    let (Connection::Live | Connection::Polling, Some(data)) = (picture.connection, &picture.data)
    else {
        return (Health::Offline, 0);
    };
    let open = || data.open.items.iter().map(|incident| &incident.severity);
    let hosts = || data.hosts.iter().map(|host| &host.status);
    let hub_holds_back =
        data.hub.heartbeat.skipped_reason.is_some() || data.hub.offline_since.is_some();
    let health = if open().any(|severity| *severity == Severity::Crit)
        || hosts().any(|status| *status == Status::Crit)
    {
        Health::Crit
    } else if open().next().is_some()
        || hosts().any(|status| matches!(status, Status::Warn | Status::Unknown(_)))
        || hub_holds_back
    {
        Health::Warn
    } else {
        Health::Ok
    };
    (health, data.counts.open.try_into().unwrap_or(0))
}

fn one(incident: &Incident, can_acknowledge: bool) -> Notice {
    Notice {
        id: incident.id.clone(),
        title: incident.title.clone(),
        body: incident.lede.clone(),
        urgent: incident.urgency == Urgency::Wake,
        can_acknowledge,
    }
}

fn summary(incidents: &[Arc<Incident>]) -> Notice {
    let named = incidents.iter().take(NAMED);
    let mut names: Vec<_> = named.map(|incident| incident.title.clone()).collect();
    if incidents.len() > NAMED {
        names.push(format!("and {} more", incidents.len() - NAMED));
    }
    Notice {
        id: SUMMARY.into(),
        title: format!("{} incidents are open", incidents.len()),
        body: names.join("\n"),
        urgent: incidents
            .iter()
            .any(|incident| incident.urgency == Urgency::Wake),
        can_acknowledge: false,
    }
}

fn session_ended() -> Notice {
    Notice {
        id: SESSION.into(),
        title: "Your hostwatch session ended".into(),
        body: "You hear about no incident until you sign in again.".into(),
        urgent: true,
        can_acknowledge: false,
    }
}

impl Device {
    pub fn find_session(&mut self) {
        match (self.settings.hub(), self.session.clone()) {
            (Some(hub), Some(session)) => {
                self.wallet.ask(Job::Write(hub.to_string(), session));
            }
            (Some(hub), None) => self.wallet.ask(Job::Read(hub.to_string())),
            (None, _) => self.wallet.sign_in = SignIn::Absent,
        }
    }

    pub fn wallet_answered(&mut self, sign_in: SignIn, found: Option<Secret>) {
        if cfg!(debug_assertions) {
            eprintln!("wallet: {}", sign_in.says());
        }
        self.wallet.sign_in = sign_in;
        if let (Some(hub), Some(session), None) = (self.settings.hub(), found, &self.session) {
            self.session = Some(session.clone());
            self.core.resume(hub, session);
        }
    }

    pub fn sign_out(&mut self) {
        if let Some(hub) = self.settings.hub() {
            self.forget(&hub);
        }
        self.core.sign_out();
    }

    fn forget(&mut self, hub: &Address) {
        self.session = None;
        self.settings.set_hub(None);
        self.wallet.ask(Job::Delete(hub.to_string()));
    }

    pub fn sign_in_says(&self) -> String {
        if let Some(trouble) = &self.sign_in_trouble {
            return trouble.clone();
        }
        let wallet = self.wallet.sign_in.says();
        match (self.settings.hub(), &self.session) {
            (Some(hub), Some(_)) if self.picture.connection == Connection::SessionEnded => {
                format!("Your session at {hub} ended. Sign in to continue.")
            }
            (Some(hub), Some(_)) if self.wallet.sign_in.is_trouble() => {
                format!("Signed in to {hub} until hostwatch quits. {wallet}")
            }
            (Some(hub), Some(_)) => format!("Signed in to {hub}. {wallet}"),
            _ => wallet,
        }
    }

    pub fn hear(&mut self, news: News) {
        match news {
            News::Picture(picture) => {
                self.show(health(&picture));
                self.picture = picture;
            }
            News::SignedIn => self.sign_in_trouble = None,
            News::SignInFailed { address, fault } => {
                self.sign_in_trouble = Some(fault.says(&address));
            }
            News::Keep { address, session } => {
                self.settings.set_hub(Some(&address));
                self.session = Some(session);
                self.find_session();
            }
            News::Forget { address } => {
                if self.settings.hub().as_ref() == Some(&address) {
                    self.forget(&address);
                }
            }
            News::SignedOut { hub_knows } => {
                self.sign_in_trouble = (!hub_knows).then(|| {
                    "Signed out here, but the hub did not hear it. End this session in Settings, Account, on another device.".into()
                });
            }
            News::Notify(Rung::Incident(incident)) => {
                let can_write = |data: &hw_state::Data| data.me.permissions.can_write;
                let can_write = self.picture.data.as_ref().is_none_or(can_write);
                self.notices.say(Say::Post(one(&incident, can_write)));
            }
            News::Notify(Rung::Summary { incidents }) => {
                self.notices.say(Say::Post(summary(&incidents)));
            }
            News::Notify(Rung::SessionEnded) => self.notices.say(Say::Post(session_ended())),
            News::Withdraw(Subject::SessionEnded) => {
                self.notices.say(Say::Withdraw(SESSION.into()));
            }
            News::Withdraw(Subject::Incident(id)) => self.notices.say(Say::Withdraw(id)),
            News::Withdraw(Subject::Summary) => self.notices.say(Say::Withdraw(SUMMARY.into())),
            News::Acted { write, outcome } => self.acted(write, outcome),
        }
    }

    fn acted(&self, write: Write, outcome: Outcome) {
        let why = match outcome {
            Outcome::Done(_) => return,
            Outcome::Refused(failure) => failure.message,
            Outcome::Unknown => {
                "The hub did not answer. Open the incident to see if it was acknowledged.".into()
            }
        };
        let Write::Acknowledge(id) = write else {
            return;
        };
        let open = self.picture.data.iter().flat_map(|data| &data.open.items);
        let title = open.into_iter().find(|incident| incident.id == id);
        self.notices.say(Say::Post(Notice {
            title: title.map_or("Not acknowledged".into(), |incident| {
                format!("Not acknowledged: {}", incident.title)
            }),
            id,
            body: why,
            urgent: true,
            can_acknowledge: true,
        }));
    }
}
