use std::{sync::mpsc, thread};

use hw_core::Secret;
use rune::{
    AppHandle, QuitCleanup,
    credentials::{CredentialError, Credentials},
};

use super::{Device, ID};

#[derive(Debug)]
pub enum SignIn {
    Asking { locked: bool },
    Absent,
    Kept,
    Missing,
    Locked,
    Refused,
    Failed(String),
}

impl SignIn {
    pub fn says(&self) -> String {
        match self {
            SignIn::Asking { locked: false } => "Asking the wallet.".into(),
            SignIn::Asking { locked: true } => {
                "The wallet is locked. Answer its password window.".into()
            }
            SignIn::Absent => "You are not signed in.".into(),
            SignIn::Kept => "The wallet keeps your sign-in.".into(),
            SignIn::Missing => "No wallet answers. Turn on KWallet or GNOME Keyring.".into(),
            SignIn::Locked => "The wallet stayed locked, so the sign-in is out of reach.".into(),
            SignIn::Refused => "The wallet refused. Allow hostwatch when it asks.".into(),
            SignIn::Failed(why) => format!("The wallet failed: {why}"),
        }
    }

    pub fn is_trouble(&self) -> bool {
        matches!(
            self,
            SignIn::Missing | SignIn::Locked | SignIn::Refused | SignIn::Failed(_)
        )
    }

    pub fn trouble(error: CredentialError, locked: bool) -> Self {
        match error {
            CredentialError::Unsupported => SignIn::Missing,
            CredentialError::Denied if locked => SignIn::Locked,
            CredentialError::Denied => SignIn::Refused,
            other => SignIn::Failed(other.to_string()),
        }
    }
}

pub enum Job {
    Read(String),
    Write(String, Secret),
    Delete(String),
    Finish(QuitCleanup),
}

pub fn account(hub: &str) -> String {
    format!("session at {hub}")
}

pub struct Wallet {
    jobs: mpsc::Sender<Job>,
    pub sign_in: SignIn,
}

impl Wallet {
    pub fn new(store: Credentials, handle: AppHandle<Device>) -> Self {
        let (jobs, queue) = mpsc::channel();
        thread::Builder::new()
            .name("wallet".into())
            .spawn(move || {
                for job in queue {
                    if let Job::Finish(cleanup) = job {
                        return cleanup.finish();
                    }
                    let locked = store.is_persistent() && locked();
                    if locked {
                        handle.update(move |device: &mut Device, _| {
                            device.wallet.sign_in = SignIn::Asking { locked };
                        });
                    }
                    let (sign_in, found) = done(&store, job)
                        .unwrap_or_else(|error| (SignIn::trouble(error, locked), None));
                    handle.update(move |device, _| device.wallet_answered(sign_in, found));
                }
            })
            .expect("a thread for the wallet");
        Self {
            jobs,
            sign_in: SignIn::Absent,
        }
    }

    pub fn ask(&mut self, job: Job) {
        self.sign_in = SignIn::Asking { locked: false };
        self.jobs.send(job).ok();
    }

    pub fn finisher(&self, cleanup: QuitCleanup) -> impl FnOnce() + Send + 'static {
        let jobs = self.jobs.clone();
        move || drop(jobs.send(Job::Finish(cleanup)))
    }
}

fn done(store: &Credentials, job: Job) -> Result<(SignIn, Option<Secret>), CredentialError> {
    match job {
        Job::Read(hub) => {
            let found = store.read_account(ID, &account(&hub))?;
            let text = found.and_then(|found| String::from_utf8(found.secret().into()).ok());
            return Ok(match text {
                Some(text) => (SignIn::Kept, Some(text.into())),
                None => (SignIn::Absent, None),
            });
        }
        Job::Write(hub, session) => {
            store.write_account(ID, &account(&hub), session.reveal().as_bytes())?;
            return Ok((SignIn::Kept, None));
        }
        Job::Delete(hub) => store.delete_account(ID, &account(&hub)).map(drop)?,
        Job::Finish(_) => {}
    }
    Ok((SignIn::Absent, None))
}

#[cfg(target_os = "linux")]
fn locked() -> bool {
    use std::time::Duration;

    use rune_dbus::{Connection, ObjectPath, Value};

    const SECRETS: Option<&str> = Some("org.freedesktop.secrets");
    let wait = Duration::from_millis(500);
    let ask = || -> rune_dbus::Result<bool> {
        let bus = Connection::session_timeout(wait)?;
        let collection: ObjectPath = bus.call(
            SECRETS,
            "/org/freedesktop/secrets",
            Some("org.freedesktop.Secret.Service"),
            "ReadAlias",
            &("default",),
            wait,
        )?;
        let locked: Value = bus.call(
            SECRETS,
            collection.as_str(),
            Some("org.freedesktop.DBus.Properties"),
            "Get",
            &("org.freedesktop.Secret.Collection", "Locked"),
            wait,
        )?;
        bus.close();
        Ok(matches!(locked.into_unwrapped(), Value::Bool(true)))
    };
    ask().unwrap_or(false)
}

#[cfg(not(target_os = "linux"))]
fn locked() -> bool {
    false
}
