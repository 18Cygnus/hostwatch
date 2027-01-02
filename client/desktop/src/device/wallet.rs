use std::{sync::mpsc, thread};

use rune::{
    AppHandle, QuitCleanup,
    credentials::{CredentialError, Credentials},
};

use super::{Device, ID};

const ACCOUNT: &str = "sign-in";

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
            SignIn::Absent => "This device holds no sign-in.".into(),
            SignIn::Kept => "The sign-in is kept in the wallet.".into(),
            SignIn::Missing => "No wallet answers. Turn on KWallet or GNOME Keyring.".into(),
            SignIn::Locked => "The wallet stayed locked, so the sign-in is out of reach.".into(),
            SignIn::Refused => "The wallet refused. Allow hostwatch when it asks.".into(),
            SignIn::Failed(why) => format!("The wallet failed: {why}"),
        }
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
    Read,
    Write(Vec<u8>),
    Delete,
    Finish(QuitCleanup),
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
                    let sign_in = done(&store, job).unwrap_or_else(|e| SignIn::trouble(e, locked));
                    handle.update(move |device, _| device.wallet.answered(sign_in));
                }
            })
            .expect("a thread for the wallet");
        let mut wallet = Self {
            jobs,
            sign_in: SignIn::Absent,
        };
        wallet.ask(Job::Read);
        wallet
    }

    pub fn ask(&mut self, job: Job) {
        self.sign_in = SignIn::Asking { locked: false };
        self.jobs.send(job).ok();
    }

    pub fn finish(&self, cleanup: QuitCleanup) {
        self.jobs.send(Job::Finish(cleanup)).ok();
    }

    fn answered(&mut self, sign_in: SignIn) {
        if cfg!(debug_assertions) {
            eprintln!("wallet: {}", sign_in.says());
        }
        self.sign_in = sign_in;
    }
}

fn done(store: &Credentials, job: Job) -> Result<SignIn, CredentialError> {
    match job {
        Job::Read | Job::Finish(_) => {}
        Job::Write(secret) => store.write_account(ID, ACCOUNT, &secret)?,
        Job::Delete => {
            store.delete_account(ID, ACCOUNT)?;
        }
    }
    Ok(store
        .read_account(ID, ACCOUNT)?
        .map_or(SignIn::Absent, |_| SignIn::Kept))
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
