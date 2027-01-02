use std::{
    sync::{Arc, mpsc},
    time::{Duration, Instant},
};

use hw_core::{Core, Fault, News, Secret};
use hw_state::{Connection, Outcome, Picture};

pub const SOON: Duration = Duration::from_secs(5);

pub struct App {
    pub core: Core,
    news: mpsc::Receiver<News>,
    pub picture: Arc<Picture>,
}

impl App {
    pub fn new() -> Self {
        let (tell, news) = mpsc::channel();
        let core = Core::start(move |one| drop(tell.send(one))).unwrap();
        Self {
            core,
            news,
            picture: Arc::default(),
        }
    }

    pub async fn hear<T>(
        &mut self,
        within: Duration,
        wanted: impl Fn(&Self, &News) -> Option<T>,
    ) -> T {
        let start = Instant::now();
        loop {
            while let Ok(news) = self.news.try_recv() {
                if let News::Picture(picture) = &news {
                    self.picture = picture.clone();
                }
                if let Some(found) = wanted(self, &news) {
                    return found;
                }
            }
            assert!(
                start.elapsed() < within,
                "it never happened: {:?} {:?}",
                self.picture.connection,
                self.picture.error
            );
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
    }

    pub async fn until(&mut self, within: Duration, connection: Connection) -> Duration {
        let start = Instant::now();
        if self.picture.connection != connection {
            self.hear(within, |app, _| {
                (app.picture.connection == connection).then_some(())
            })
            .await;
        }
        start.elapsed()
    }

    pub fn sign_in(&self, origin: &str, password: &str) {
        self.sign_in_as(origin, "ada@example.test", password);
    }

    pub fn sign_in_as(&self, origin: &str, email: &str, password: &str) {
        let (address, email) = (origin.parse().unwrap(), email.to_owned());
        self.core
            .sign_in(address, email, Secret::from(password.to_owned()));
    }

    pub async fn fault(&mut self) -> Fault {
        self.hear(SOON, |_, news| match news {
            News::SignInFailed { fault, .. } => Some(fault.clone()),
            News::SignedIn => panic!("signed in"),
            _ => None,
        })
        .await
    }

    pub async fn outcome(&mut self, within: Duration) -> Outcome {
        self.hear(within, |_, news| match news {
            News::Acted { outcome, .. } => Some(outcome.clone()),
            _ => None,
        })
        .await
    }

    pub fn open_incident(&self) -> String {
        self.picture.data.as_ref().unwrap().open.items[0].id.clone()
    }
}
