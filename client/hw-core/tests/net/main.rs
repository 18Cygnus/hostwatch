mod fake;
#[path = "../../../hw-state/tests/worlds/hub.rs"]
#[allow(dead_code)]
mod hub;
mod tls;

use std::{
    sync::{Arc, mpsc},
    thread,
    time::{Duration, Instant},
};

use fake::{Fake, Mode, PASSWORD};
use hw_core::{Address, Core, Fault, News, Secret};
use hw_state::{Connection, Notice, Outcome, Picture, Write};

const SOON: Duration = Duration::from_secs(5);

struct App {
    core: Core,
    news: mpsc::Receiver<News>,
    picture: Arc<Picture>,
}

impl App {
    fn new() -> Self {
        let (tell, news) = mpsc::channel();
        let core = Core::start(move |one| drop(tell.send(one))).unwrap();
        Self {
            core,
            news,
            picture: Arc::default(),
        }
    }

    async fn hear<T>(&mut self, within: Duration, wanted: impl Fn(&Self, &News) -> Option<T>) -> T {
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

    async fn until(&mut self, within: Duration, connection: Connection) -> Duration {
        let start = Instant::now();
        if self.picture.connection != connection {
            self.hear(within, |app, _| {
                (app.picture.connection == connection).then_some(())
            })
            .await;
        }
        start.elapsed()
    }

    fn sign_in(&self, origin: &str, password: &str) {
        let (address, email) = (origin.parse().unwrap(), "ada@example.test".into());
        self.core
            .sign_in(address, email, Secret::from(password.to_owned()));
    }

    async fn fault(&mut self) -> Fault {
        self.hear(SOON, |_, news| match news {
            News::SignInFailed { fault, .. } => Some(fault.clone()),
            News::SignedIn => panic!("signed in"),
            _ => None,
        })
        .await
    }

    async fn live(fake: &Fake) -> Self {
        let mut app = Self::new();
        app.core.resume(
            fake.origin.parse().unwrap(),
            Secret::from("hw_session=TESTONE".to_owned()),
        );
        app.until(SOON, Connection::Live).await;
        app
    }

    async fn outcome(&mut self, within: Duration) -> Outcome {
        self.hear(within, |_, news| match news {
            News::Acted { outcome, .. } => Some(outcome.clone()),
            _ => None,
        })
        .await
    }

    fn open_incident(&self) -> String {
        self.picture.data.as_ref().unwrap().open.items[0].id.clone()
    }
}

#[tokio::test]
async fn signing_in_asks_what_a_browser_asks_and_hands_over_the_session() {
    let fake = Fake::start().await;
    let mut app = App::new();
    app.sign_in(&fake.origin, PASSWORD);
    let kept = app
        .hear(SOON, |_, news| match news {
            News::Keep { address, session } => Some((address.to_string(), session.clone())),
            _ => None,
        })
        .await;
    assert_eq!(
        (kept.0.as_str(), kept.1.reveal()),
        (fake.origin.as_str(), "hw_session=TESTONE")
    );
    app.until(SOON, Connection::Live).await;

    let first = fake.with(|world| world.seen[0].clone());
    assert_eq!(
        (first.method.as_str(), first.path.as_str()),
        ("GET", "/api/v1/setup/status")
    );
    let login = &fake.requests("POST", "/auth/login")[0];
    assert_eq!(login.headers["origin"], fake.origin);
    assert_eq!(login.headers["content-type"], "application/json");
    assert!(login.headers["user-agent"].starts_with("hostwatch-desktop/"));
    assert!(!login.headers.contains_key("cookie"));
    assert_eq!(
        login.body,
        format!(r#"{{"email":"ada@example.test","password":"{PASSWORD}"}}"#)
    );
    for read in fake.requests("GET", "/api/v1/").iter().skip(1) {
        assert_eq!(read.headers["cookie"], "hw_session=TESTONE", "{read:?}");
        assert!(!read.headers.contains_key("x-csrf-token"), "{read:?}");
        assert!(!read.headers.contains_key("origin"), "{read:?}");
    }

    let incident = app.open_incident();
    app.core.act(Write::Acknowledge(incident.clone()));
    assert!(matches!(app.outcome(SOON).await, Outcome::Done(Some(_))));
    let write = &fake.requests("POST", "/acknowledge")[0];
    assert_eq!(
        write.path,
        format!("/api/v1/incidents/{incident}/acknowledge")
    );
    assert_eq!(write.headers["origin"], fake.origin);
    assert_eq!(write.headers["x-csrf-token"], "csrf-of-me");
    assert_eq!(write.headers["cookie"], "hw_session=TESTONE");
}

#[tokio::test]
async fn a_wrong_password_and_a_wait_are_told_apart() {
    let fake = Fake::start().await;
    let mut app = App::new();
    app.sign_in(&fake.origin, "wrong");
    assert_eq!(app.fault().await, Fault::WrongPassword);
    fake.become_(Mode::TooMany { seconds: 90 });
    app.sign_in(&fake.origin, PASSWORD);
    assert_eq!(app.fault().await, Fault::Wait { seconds: 90 });
    fake.become_(Mode::Starting);
    app.sign_in(&fake.origin, PASSWORD);
    assert!(matches!(app.fault().await, Fault::Said(words) if words.contains("busy")));
}

#[tokio::test]
async fn nothing_but_a_hub_is_ever_sent_the_password() {
    let (fake, other) = (Fake::start().await, Fake::start().await);
    let mut app = App::new();
    for (mode, fault) in [
        (Mode::Portal { status: 200 }, Fault::NotAHub),
        (Mode::Portal { status: 401 }, Fault::NotAHub),
        (
            Mode::Redirect(format!("{}/login", fake.origin)),
            Fault::NotAHub,
        ),
        (
            Mode::Redirect(format!("{}/login", other.origin)),
            Fault::Redirected(Some(other.origin.parse().unwrap())),
        ),
        (
            Mode::Redirect("http://portal.example/".into()),
            Fault::Redirected(None),
        ),
    ] {
        fake.become_(mode.clone());
        app.sign_in(&fake.origin, PASSWORD);
        assert_eq!(app.fault().await, fault, "{mode:?}");
    }
    assert_eq!(fake.requests("POST", "").len(), 0);
    assert_eq!(other.with(|world| world.connections), 0);
}

#[tokio::test]
async fn a_write_whose_answer_is_lost_is_sent_once_and_its_outcome_is_unknown() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    fake.with(|world| world.mode = Mode::CutWrites);
    app.core.act(Write::Acknowledge(app.open_incident()));
    assert_eq!(app.outcome(SOON).await, Outcome::Unknown);
    tokio::time::sleep(Duration::from_secs(7)).await;
    assert_eq!(fake.requests("POST", "/acknowledge").len(), 1);
}

#[tokio::test]
async fn a_portal_that_answers_everything_is_not_believed() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    fake.with(|world| world.mode = Mode::Portal { status: 200 });
    app.core.act(Write::Acknowledge(app.open_incident()));
    assert_eq!(app.outcome(SOON).await, Outcome::Unknown);
    fake.become_(Mode::Portal { status: 401 });
    app.until(SOON, Connection::Offline).await;
    fake.become_(Mode::Hub);
    app.until(Duration::from_secs(8), Connection::Live).await;
}

#[tokio::test]
async fn a_redirect_never_carries_the_cookie_to_another_host() {
    let (fake, other) = (Fake::start().await, Fake::start().await);
    let mut app = App::live(&fake).await;
    fake.become_(Mode::Redirect(other.origin.clone()));
    app.until(SOON, Connection::Offline).await;
    assert_eq!(other.with(|world| world.connections), 0);
}

#[tokio::test]
async fn a_hub_that_starts_or_restores_is_waited_for_and_comes_back_within_five_seconds() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    fake.become_(Mode::Starting);
    app.until(SOON, Connection::Stale).await;
    tokio::time::sleep(Duration::from_secs(8)).await;
    fake.with(|world| world.hub.restart(true));
    fake.become_(Mode::Hub);
    let took = app.until(Duration::from_secs(8), Connection::Live).await;
    assert!(took < Duration::from_millis(5_500), "{took:?}");
}

#[tokio::test]
async fn a_stream_that_was_refused_waits_as_long_as_the_hub_asks() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    fake.become_(Mode::TooMany { seconds: 7 });
    let streams = || fake.requests("GET", "/api/v1/stream").len();
    app.until(SOON, Connection::Stale).await;
    let before = streams();
    tokio::time::sleep(Duration::from_secs(3)).await;
    assert_eq!(streams(), before);
    fake.become_(Mode::Hub);
    app.until(Duration::from_secs(8), Connection::Live).await;
}

#[tokio::test]
async fn behind_a_proxy_that_holds_the_stream_back_the_app_reads_instead() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    fake.become_(Mode::Buffering);
    app.until(SOON, Connection::Stale).await;
    fake.with(|world| world.hub.open_alert());
    app.hear(Duration::from_secs(7), |app, _| {
        (app.picture.data.as_ref()?.open.items.len() == 3).then_some(())
    })
    .await;
    let given_up = fake.requests("GET", "/api/v1/stream").len();
    app.hear(Duration::from_secs(14), |_, _| {
        (fake.requests("GET", "/api/v1/stream").len() > given_up).then_some(())
    })
    .await;
}

#[tokio::test]
async fn a_network_that_went_silent_is_stale_in_45_seconds_and_old_connections_are_left() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    fake.with(|world| world.frozen_up_to = world.connections);
    let took = app.until(Duration::from_secs(47), Connection::Stale).await;
    assert!(took > Duration::from_secs(30), "{took:?}");
    app.until(SOON, Connection::Live).await;
}

#[tokio::test]
async fn an_ended_session_is_said_once_and_the_entry_is_not_deleted() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    fake.with(|world| world.hub.revoked = true);
    app.hear(SOON, |app, news| {
        assert!(!matches!(
            news,
            News::Forget { .. } | News::SignedOut { .. }
        ));
        (app.picture.connection == Connection::SessionEnded).then_some(())
    })
    .await;
    fake.with(|world| world.hub.revoked = false);
    app.sign_in(&fake.origin, PASSWORD);
    app.until(SOON, Connection::Live).await;
    let login = &fake.requests("POST", "/auth/login")[0];
    assert_eq!(login.headers["cookie"], "hw_session=TESTONE");
}

#[tokio::test]
async fn a_session_that_the_hub_replaces_is_kept_and_used() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    fake.with(|world| world.next_cookie = Some("hw_session=TESTTWO".into()));
    app.core.act(Write::Acknowledge(app.open_incident()));
    let session = app
        .hear(SOON, |_, news| match news {
            News::Keep { session, .. } => Some(session.reveal().to_owned()),
            _ => None,
        })
        .await;
    assert_eq!(session, "hw_session=TESTTWO");
    app.hear(SOON, |_, _| {
        let last = fake.with(|world| world.seen.last().unwrap().headers["cookie"].clone());
        (last == "hw_session=TESTTWO").then_some(())
    })
    .await;
    assert_eq!(app.picture.connection, Connection::Live);
}

#[tokio::test]
async fn signing_out_ends_the_session_at_the_hub_or_says_that_it_could_not() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    app.core.sign_out();
    let (finished, done) = mpsc::channel();
    app.core.finish(move || finished.send(()).unwrap());
    let start = Instant::now();
    while done.try_recv().is_err() {
        assert!(
            start.elapsed() < Duration::from_secs(3),
            "it waits too long"
        );
        tokio::time::sleep(Duration::from_millis(5)).await;
    }
    let logout = &fake.requests("POST", "/auth/logout")[0];
    assert_eq!(logout.headers["cookie"], "hw_session=TESTONE");
    assert_eq!(logout.headers["x-csrf-token"], "csrf-of-me");
    assert_eq!(logout.headers["origin"], fake.origin);
    assert_eq!(app.until(SOON, Connection::SignedOut).await.as_secs(), 0);

    for (mode, expected) in [(Mode::Hub, true), (Mode::CutWrites, false)] {
        let fake = Fake::start().await;
        let mut app = App::live(&fake).await;
        fake.with(|world| world.mode = mode);
        app.core.sign_out();
        app.hear(SOON, |_, news| {
            matches!(news, News::Forget { .. }).then_some(())
        })
        .await;
        let hub_knows = app
            .hear(SOON, |_, news| match news {
                News::SignedOut { hub_knows } => Some(*hub_knows),
                _ => None,
            })
            .await;
        assert_eq!(hub_knows, expected);
        assert!(app.picture.data.is_none());
    }
}

#[tokio::test]
async fn another_hub_takes_over_and_the_first_one_is_signed_out() {
    let (one, two) = (Fake::start().await, Fake::start().await);
    let mut app = App::live(&one).await;
    app.sign_in(&two.origin, PASSWORD);
    app.hear(SOON, |_, news| matches!(news, News::SignedIn).then_some(()))
        .await;
    app.hear(SOON, |_, news| {
        assert!(!matches!(news, News::Notify(_)), "{news:?}");
        matches!(news, News::SignedOut { hub_knows: true }).then_some(())
    })
    .await;
    app.until(SOON, Connection::Live).await;
    assert_eq!(one.requests("POST", "/auth/logout").len(), 1);
    assert!(two.requests("GET", "/api/v1/hosts").len() > 0);
}

#[tokio::test]
async fn an_incident_notifies_at_once_and_is_withdrawn_when_it_ends() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    let incident = app.open_incident();
    fake.with(|world| {
        world.hub.alerts.get_mut(&incident).unwrap().count = 1;
        world.hub.tell_alert(&incident, "updated");
    });
    let rang = app
        .hear(SOON, |_, news| match news {
            News::Notify(Notice::Incident(incident)) => Some(incident.id.clone()),
            _ => None,
        })
        .await;
    assert_eq!(rang, incident);
    fake.with(|world| world.hub.move_alert(&incident, "resolved"));
    app.hear(SOON, |_, news| {
        matches!(news, News::Withdraw(_)).then_some(())
    })
    .await;
}

#[tokio::test]
async fn servers_that_did_not_change_are_not_sent_again() {
    let fake = Fake::start().await;
    let mut app = App::live(&fake).await;
    app.core.retry();
    app.hear(SOON, |_, _| {
        let reads = fake.requests("GET", "/api/v1/hosts?");
        (reads
            .iter()
            .any(|read| read.headers.contains_key("if-none-match")))
        .then_some(())
    })
    .await;
    app.until(SOON, Connection::Live).await;
    assert_eq!(app.picture.data.as_ref().unwrap().hosts.len(), 3);
}

#[test]
fn an_address_is_https_unless_it_is_close_by() {
    let origin = |typed: &str| typed.parse::<Address>().map(|found| found.to_string());
    for (typed, expected) in [
        ("hub.example.net", "https://hub.example.net"),
        (
            "  hub.example.net:8443/#/overview ",
            "https://hub.example.net:8443",
        ),
        (
            "HTTPS://Hub.Example.net:443/x?y=1",
            "https://hub.example.net",
        ),
        ("192.168.1.5:8080", "https://192.168.1.5:8080"),
        ("http://192.168.1.5:8080", "http://192.168.1.5:8080"),
        ("http://10.0.0.1", "http://10.0.0.1"),
        ("http://172.31.0.1", "http://172.31.0.1"),
        ("http://100.64.0.1", "http://100.64.0.1"),
        ("http://100.127.9.1", "http://100.127.9.1"),
        ("http://[fd00::1]:8080", "http://[fd00::1]:8080"),
        ("http://localhost:8080", "http://localhost:8080"),
        ("http://127.0.0.1:8080", "http://127.0.0.1:8080"),
        ("http://[::1]:8080", "http://[::1]:8080"),
    ] {
        assert_eq!(origin(typed).as_deref(), Ok(expected), "{typed}");
    }
    use hw_core::AddressFault::*;
    for (typed, fault) in [
        ("", Empty),
        ("   ", Empty),
        ("ftp://hub.example.net", Unreadable),
        ("https://", Unreadable),
        ("two words", Unreadable),
        ("https://ada:secret@hub.example.net", HasPassword),
        ("https://ada@hub.example.net", HasPassword),
        ("http://hub.example.net", PlainHttp),
        ("http://nas.local", PlainHttp),
        ("http://8.8.8.8", PlainHttp),
        ("http://100.128.0.1", PlainHttp),
        ("http://172.32.0.1", PlainHttp),
        ("http://[2001:db8::1]", PlainHttp),
        ("http://127.0.0.1.example.net", PlainHttp),
        ("http://localhost.example.net", PlainHttp),
    ] {
        assert_eq!(origin(typed), Err(fault), "{typed}");
    }
    let warns = |typed: &str| typed.parse::<Address>().unwrap().warning().is_some();
    assert!(warns("http://192.168.1.5:8080") && warns("http://[fd00::1]"));
    assert!(!warns("http://127.0.0.1:8080") && !warns("http://localhost"));
    assert!(!warns("192.168.1.5"));
}

#[test]
fn a_secret_is_not_in_debug_text() {
    let secret = Secret::from(PASSWORD.to_owned());
    let news = News::Keep {
        address: "hub.example.net".parse().unwrap(),
        session: secret.clone(),
    };
    for text in [
        format!("{secret:?}"),
        format!("{news:?}"),
        format!("{news:#?}"),
    ] {
        assert!(!text.contains("TESTTEST"), "{text}");
    }
}

#[cfg(target_os = "linux")]
#[test]
fn a_crash_writes_no_core_dump() {
    let _core = Core::start(|_| {}).unwrap();
    thread::sleep(Duration::from_millis(10));
    let limits = std::fs::read_to_string("/proc/self/limits").unwrap();
    let core = limits
        .lines()
        .find(|line| line.contains("core file"))
        .unwrap();
    let mut numbers = core.split_whitespace().skip(4);
    assert_eq!(
        (numbers.next(), numbers.next()),
        (Some("0"), Some("0")),
        "{core}"
    );
}
