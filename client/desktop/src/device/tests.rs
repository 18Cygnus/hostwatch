use std::{
    fs,
    path::PathBuf,
    sync::{
        Arc,
        atomic::{AtomicU32, Ordering},
        mpsc,
    },
    thread,
    time::{Duration, Instant},
};

use rune::{
    AppSpec, Env, QuitCleanupStatus, QuitReason, QuitResponse, Runtime,
    credentials::{CredentialError, Credentials},
    prefs::Prefs,
    tray::{TrayEvent, TrayItem},
};

use hw_core::{Distrust, Fault, News, Secret};
use hw_state::{
    Clock, Effect, Event, Failure, Notice as Rung, Outcome, Picture, Reply, State, Subject, Write,
    step,
};

#[path = "../../../hw-state/tests/worlds/hub.rs"]
#[allow(dead_code)]
mod fake;

use super::{
    Device, app, feed, hub, link,
    notice::{self, Notice, Notices, Say},
    on_signal,
    settings::{Settings, Theme},
    stays_in_the_tray,
    tray::{self, Health, Wish},
    view,
    wallet::{Job, SignIn, account},
};

const INCIDENT: &str = "inc_01JFD3X8Q4M2K9Z7V5T1R6N0BC";
const HUB: &str = "https://hub.example.net";
const SESSION: &str = "hw_session=TESTTESTTEST";

fn running(store: Credentials) -> Runtime<Device> {
    running_with(store, Prefs::memory(), Notices::start(|_| true, |_| {}))
}

fn running_with(store: Credentials, prefs: Prefs, notices: Notices) -> Runtime<Device> {
    let spec = AppSpec::new("hostwatch", (900.0, 700.0), || unreachable!(), view);
    let app = app(spec);
    let handle = app.handle();
    let mut rt = app
        .init(move || Device::new(handle, Settings::new(prefs), store, None, notices))
        .headless_runtime((900.0, 700.0), Env::default());
    rt.frame(0.0);
    rt
}

fn keep(rt: &mut Runtime<Device>, session: &str) {
    rt.state.hear(News::Keep {
        address: HUB.parse().unwrap(),
        session: session.to_owned().into(),
    });
}

fn stored(store: &Credentials, hub: &str) -> Option<String> {
    let found = store.read_account(super::ID, &account(hub)).unwrap()?;
    Some(String::from_utf8(found.secret().into()).unwrap())
}

fn until(rt: &mut Runtime<Device>, done: impl Fn(&Device) -> bool) {
    let start = Instant::now();
    while !done(&rt.state) {
        assert!(
            start.elapsed() < Duration::from_secs(5),
            "it never happened"
        );
        thread::sleep(Duration::from_millis(2));
        rt.frame(start.elapsed().as_secs_f64());
    }
}

fn scratch() -> PathBuf {
    static NEXT: AtomicU32 = AtomicU32::new(0);
    let dir = std::env::temp_dir().join(format!(
        "hw-device-{}-{}",
        std::process::id(),
        NEXT.fetch_add(1, Ordering::Relaxed)
    ));
    fs::create_dir_all(&dir).unwrap();
    dir.join("prefs.json")
}

#[test]
fn a_link_carries_one_incident_id_and_nothing_else() {
    let good = format!("hostwatch://incident/{INCIDENT}");
    assert_eq!(link::incident(&good), Some(INCIDENT));
    for bad in [
        format!("{good}/acknowledge"),
        format!("{good}?token=x"),
        format!("{good}#x"),
        format!("{good}0"),
        good[..good.len() - 1].to_owned(),
        good.replace("BC", "bc"),
        good.replace("BC", "IL"),
        good.replace("BC", "B."),
        good.replace("inc_", "chn_"),
        good.replace("incident", "host"),
        good.replace("hostwatch", "https"),
        "hostwatch://incident/".to_owned(),
        "hostwatch://quit".to_owned(),
    ] {
        assert_eq!(link::incident(&bad), None, "{bad}");
    }
}

#[test]
fn a_new_settings_file_has_a_version_and_keeps_what_it_does_not_know() {
    let path = scratch();
    fs::write(&path, r#"{"later":[1,2],"theme":"Sepia"}"#).unwrap();
    let mut settings = Settings::new(Prefs::at(&path));
    assert_eq!(settings.theme(), Theme::System);
    settings.set_theme(Theme::System);
    settings.set_start_at_login(true);
    settings.set_window((800.0, 600.0), false);
    let file = fs::read_to_string(&path).unwrap();
    for kept in ["\"later\"", "Sepia", "\"version\""] {
        assert!(file.contains(kept), "{kept} is gone from {file}");
    }
    settings.set_theme(Theme::Light);
    let again = Settings::new(Prefs::at(&path));
    assert_eq!(again.theme(), Theme::Light);
    assert!(again.start_at_login());
    assert_eq!(again.window().unwrap().content_size, (800, 600));
    assert!(fs::read_to_string(&path).unwrap().contains("\"later\""));
}

#[test]
fn a_newer_version_number_is_left_alone() {
    let path = scratch();
    fs::write(&path, r#"{"version":7}"#).unwrap();
    Settings::new(Prefs::at(&path));
    assert_eq!(Prefs::at(&path).get::<u32>("version"), Some(7));
}

#[test]
fn a_broken_settings_file_falls_back_to_defaults() {
    let path = scratch();
    fs::write(&path, "{\"theme\":\"Light\",").unwrap();
    let mut settings = Settings::new(Prefs::at(&path));
    assert_eq!(settings.theme(), Theme::System);
    assert!(!settings.start_at_login());
    assert!(settings.window().is_none());
    settings.set_theme(Theme::Dark);
    assert_eq!(Settings::new(Prefs::at(&path)).theme(), Theme::Dark);
}

#[test]
fn a_maximised_window_keeps_its_plain_size() {
    let mut settings = Settings::new(Prefs::memory());
    settings.set_window((900.0, 640.0), false);
    settings.set_window((1920.0, 1040.0), true);
    let window = settings.window().unwrap();
    assert_eq!((window.content_size, window.maximized), ((900, 640), true));
    settings.set_window((700.0, 500.0), false);
    let window = settings.window().unwrap();
    assert_eq!((window.content_size, window.maximized), ((700, 500), false));
}

#[test]
fn the_window_size_is_kept_when_it_closes_and_when_the_app_quits() {
    let mut rt = running(Credentials::memory());
    assert!(rt.state.settings.window().is_none());
    rt.request_close();
    assert!(!rt.quitted(), "closing the window only hides it");
    assert_eq!(rt.state.settings.window().unwrap().content_size, (900, 700));

    let mut rt = running(Credentials::memory());
    assert_eq!(rt.request_quit(QuitReason::User), QuitResponse::Quit);
    assert_eq!(rt.state.settings.window().unwrap().content_size, (900, 700));
}

#[test]
fn leaving_asks_when_something_holds_it_and_only_then() {
    let asked = "Some(Request { after: Exit, reason: User })";
    let mut rt = running(Credentials::memory());
    rt.click("quit");
    assert_eq!(format!("{:?}", rt.quit_consent.take()), asked);

    for reason in [QuitReason::User, QuitReason::Update] {
        let mut rt = running(Credentials::memory());
        rt.state.hold = Some("2 terminals are open.".into());
        assert_eq!(rt.request_quit(reason), QuitResponse::Defer);
        rt.frame(1.0);
        assert!(!rt.quitted());
        assert!(rt.find("question").is_some());
        rt.click("stay");
        assert_eq!(format!("{:?}", rt.quit_consent.take()), "Some(Cancel)");
        rt.frame(2.0);
        assert!(rt.find("question").is_none());
        assert_eq!(rt.request_quit(reason), QuitResponse::Defer);
        rt.frame(3.0);
        rt.click("leave");
        assert_eq!(format!("{:?}", rt.shell_request.take()), "Some(Quit)");
        assert_eq!(rt.request_quit(reason), QuitResponse::Quit);
    }
}

#[test]
fn one_yes_lets_one_quit_through() {
    let mut rt = running(Credentials::memory());
    rt.state.hold = Some("2 terminals are open.".into());
    assert_eq!(rt.request_quit(QuitReason::Update), QuitResponse::Defer);
    rt.frame(1.0);
    rt.click("leave");
    assert_eq!(rt.request_quit(QuitReason::Update), QuitResponse::Quit);

    let mut rt = running(Credentials::memory());
    rt.state.hold = Some("2 terminals are open.".into());
    rt.state.agreed = true;
    assert_eq!(rt.state.leave(QuitReason::User), QuitResponse::Quit);
    assert_eq!(rt.state.leave(QuitReason::User), QuitResponse::Defer);
}

#[test]
fn closing_the_window_on_the_question_means_stay() {
    let mut rt = running(Credentials::memory());
    rt.state.hold = Some("2 terminals are open.".into());
    assert_eq!(rt.request_quit(QuitReason::User), QuitResponse::Defer);
    rt.frame(1.0);
    rt.request_close();
    assert!(!rt.state.asking);
    assert_eq!(format!("{:?}", rt.quit_consent.take()), "Some(Cancel)");
}

#[test]
fn the_end_of_a_session_does_not_wait_for_an_answer() {
    let mut rt = running(Credentials::memory());
    rt.state.hold = Some("2 terminals are open.".into());
    assert_eq!(rt.request_quit(QuitReason::SessionEnd), QuitResponse::Quit);
    assert!(!rt.state.asking);
}

#[test]
fn the_tray_opens_and_asks_to_quit() {
    let pick = |id: &str| tray::wish(TrayEvent::Menu(id.into()));
    assert_eq!(pick("quit"), Some(Wish::Quit));
    assert_eq!(pick("open"), Some(Wish::Open(None)));
    assert_eq!(pick("summary"), None);
    assert_eq!(
        tray::wish(TrayEvent::Activate {
            token: Some("t".into())
        }),
        Some(Wish::Open(Some("t".into())))
    );
    assert_eq!(tray::wish(TrayEvent::MenuOpened), None);
}

#[test]
fn the_menu_tells_the_open_incidents_and_never_a_stale_number() {
    assert_eq!(tray::summary(Health::Ok, 0), "0 open incidents");
    assert_eq!(tray::summary(Health::Warn, 1), "1 open incident");
    assert_eq!(tray::summary(Health::Crit, 3), "3 open incidents");
    assert_eq!(tray::summary(Health::Offline, 3), "Not connected");
    let menu: Vec<_> = tray::menu(Health::Crit, 3)
        .into_iter()
        .filter_map(|item| match item {
            TrayItem::Action {
                id, label, enabled, ..
            } => Some((id, label, enabled)),
            _ => None,
        })
        .collect();
    let row = |id: &str, label: &str, enabled| (id.to_owned(), label.to_owned(), enabled);
    assert_eq!(
        menu,
        [
            row("summary", "3 open incidents", false),
            row("open", "Open hostwatch", true),
            row("quit", "Quit", true),
        ]
    );
}

#[test]
fn the_four_tray_pictures_differ_in_shape() {
    let shape = |health: Health| {
        let mut reader = png::Decoder::new(std::io::Cursor::new(health.picture()))
            .read_info()
            .unwrap();
        let mut pixels = vec![0; reader.output_buffer_size().unwrap()];
        reader.next_frame(&mut pixels).unwrap();
        pixels
            .chunks(4)
            .map(|pixel| pixel[3] > 127)
            .collect::<Vec<_>>()
    };
    let shapes = [Health::Ok, Health::Warn, Health::Crit, Health::Offline].map(shape);
    for (i, one) in shapes.iter().enumerate() {
        for other in &shapes[i + 1..] {
            let differ = one.iter().zip(other).filter(|(a, b)| a != b).count();
            assert!(differ > one.len() / 10, "{differ} pixels of {}", one.len());
        }
    }
}

#[test]
fn it_starts_as_not_connected() {
    let rt = running(Credentials::memory());
    assert_eq!(rt.state.health, Health::Offline);
}

#[test]
fn a_feed_line_sets_the_tray_state_and_what_holds_a_quit() {
    let mut rt = running(Credentials::memory());
    for (line, health, open) in [
        ("health ok", Health::Ok, 0),
        ("health warn 2", Health::Warn, 2),
        ("health crit 3", Health::Crit, 3),
        ("health offline 3", Health::Offline, 3),
    ] {
        feed::apply(&mut rt.state, line);
        assert_eq!((rt.state.health, rt.state.open), (health, open), "{line}");
    }
    feed::apply(&mut rt.state, "hold 2 terminals are open.");
    assert_eq!(rt.state.hold.as_deref(), Some("2 terminals are open."));
    feed::apply(&mut rt.state, "hold");
    assert_eq!(rt.state.hold, None);
}

#[test]
fn a_notification_has_both_buttons_and_the_incident_as_its_id() {
    use rune_notify::{Notification, Urgency};

    let mut notice = Notice {
        id: INCIDENT.into(),
        title: "web-1".into(),
        body: "CPU at 97%".into(),
        urgent: false,
        can_acknowledge: true,
    };
    let expected = |urgency| {
        Notification::new(INCIDENT, "web-1")
            .body("CPU at 97%")
            .action("acknowledge", "Acknowledge")
            .action("open", "Open")
            .urgency(urgency)
    };
    assert_eq!(notice::notification(&notice), expected(Urgency::Normal));
    notice.urgent = true;
    assert_eq!(notice::notification(&notice), expected(Urgency::Critical));
    notice.can_acknowledge = false;
    let text = format!("{:?}", notice::notification(&notice));
    assert!(
        text.contains("Open") && !text.contains("Acknowledge"),
        "{text}"
    );
}

#[test]
fn a_click_acknowledges_or_opens_the_incident() {
    let (post, posted) = mpsc::channel();
    let notices = Notices::start(move |one| post.send(one.clone()).is_ok(), |_| {});
    let mut rt = running_with(Credentials::memory(), Prefs::memory(), notices);
    rt.state.clicked(INCIDENT.into(), Some("acknowledge"));
    assert_eq!(rt.state.incident, None);
    let start = Instant::now();
    let refusal = loop {
        rt.frame(start.elapsed().as_secs_f64());
        if let Ok(notice) = posted.try_recv() {
            break notice;
        }
        assert!(start.elapsed() < Duration::from_secs(5), "nothing was said");
        thread::sleep(Duration::from_millis(2));
    };
    assert_eq!((refusal.id.as_str(), refusal.urgent), (INCIDENT, true));
    assert_eq!(refusal.title, "Not acknowledged");
    assert!(refusal.body.contains("connection"), "{}", refusal.body);
    for action in [Some("open"), None] {
        rt.state.incident = None;
        rt.state.clicked(INCIDENT.into(), action);
        assert_eq!(rt.state.incident.as_deref(), Some(INCIDENT));
        rt.state.clicked(notice::SUMMARY.into(), action);
        rt.state.clicked(notice::SESSION.into(), action);
        assert_eq!(rt.state.incident.as_deref(), Some(INCIDENT));
    }
}

#[test]
fn only_a_good_link_changes_what_is_shown() {
    let mut rt = running(Credentials::memory());
    rt.state.open_link("hostwatch://incident/nonsense");
    assert_eq!(rt.state.incident, None);
    rt.state
        .open_link(&format!("hostwatch://incident/{INCIDENT}"));
    assert_eq!(rt.state.incident.as_deref(), Some(INCIDENT));
}

#[test]
fn a_session_is_kept_under_the_name_of_its_hub_and_used_at_the_next_start() {
    let (store, path) = (Credentials::memory(), scratch());
    let quiet = || Notices::start(|_| true, |_| {});
    let mut rt = running_with(store.clone(), Prefs::at(&path), quiet());
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Absent));
    keep(&mut rt, SESSION);
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Kept));
    assert_eq!(stored(&store, HUB).as_deref(), Some(SESSION));
    assert_eq!(stored(&store, "https://other.example.net"), None);
    assert!(!fs::read_to_string(&path).unwrap().contains("TESTTEST"));

    let mut rt = running_with(store.clone(), Prefs::at(&path), quiet());
    until(&mut rt, |d| d.session.is_some());
    until(&mut rt, |d| {
        d.picture.connection != hw_state::Connection::SignedOut
    });
    assert!(
        rt.state.sign_in_says().contains(HUB),
        "{}",
        rt.state.sign_in_says()
    );
    rt.frame(9.0);
    rt.click("sign-out");
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Absent));
    assert_eq!(stored(&store, HUB), None);
    assert!(rt.state.session.is_none() && rt.state.settings.hub().is_none());
}

#[test]
fn a_new_hub_takes_the_place_of_the_old_one_in_the_wallet() {
    let store = Credentials::memory();
    let mut rt = running(store.clone());
    keep(&mut rt, SESSION);
    rt.state.hear(News::Forget {
        address: HUB.parse().unwrap(),
    });
    rt.state.hear(News::Keep {
        address: "https://other.example.net".parse().unwrap(),
        session: SESSION.to_owned().into(),
    });
    rt.state.hear(News::Forget {
        address: HUB.parse().unwrap(),
    });
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Kept));
    assert_eq!(stored(&store, HUB), None);
    assert!(stored(&store, "https://other.example.net").is_some());
}

#[test]
fn without_a_wallet_the_app_says_how_long_you_stay_signed_in() {
    let mut rt = running(Credentials::memory());
    keep(&mut rt, SESSION);
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Kept));
    for trouble in [SignIn::Missing, SignIn::Locked, SignIn::Refused] {
        rt.state.wallet.sign_in = trouble;
        let says = rt.state.sign_in_says();
        assert!(says.contains("until hostwatch quits"), "{says}");
    }
    rt.frame(9.0);
    for button in ["retry", "sign-out"] {
        let (x, _) = rt.find(button).unwrap();
        assert!(x < 588.0, "{button} is pushed off the page to {x}");
    }
    rt.click("retry");
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Kept));
    assert!(!rt.state.sign_in_says().contains("quits"));
}

#[test]
fn a_write_and_a_delete_happen_in_the_order_they_were_asked() {
    let store = Credentials::memory();
    let mut rt = running(store.clone());
    for _ in 0..50 {
        let session = Secret::from(SESSION.to_owned());
        rt.state.wallet.ask(Job::Write(HUB.into(), session));
        rt.state.wallet.ask(Job::Delete(HUB.into()));
    }
    let last = Secret::from("hw_session=LAST".to_owned());
    rt.state.wallet.ask(Job::Write(HUB.into(), last));
    until(&mut rt, |_| {
        stored(&store, HUB).as_deref() == Some("hw_session=LAST")
    });
}

#[test]
fn a_quit_waits_for_what_the_wallet_was_asked() {
    let store = Credentials::memory();
    let mut rt = running(store.clone());
    for _ in 0..500 {
        keep(&mut rt, SESSION);
    }
    rt.state.sign_out();
    assert_eq!(rt.request_quit(QuitReason::User), QuitResponse::Quit);
    let start = Instant::now();
    while rt.quit_cleanup_status() != QuitCleanupStatus::Completed {
        assert!(start.elapsed() < Duration::from_secs(4), "it never quit");
        thread::sleep(Duration::from_millis(2));
        rt.frame(start.elapsed().as_secs_f64());
    }
    assert_eq!(stored(&store, HUB), None);
}

fn shown(change: impl FnOnce(&mut fake::Hub)) -> Arc<Picture> {
    let (mut state, mut hub) = (State::default(), fake::Hub::new());
    hub.page = 200;
    hub.now += 1_000;
    change(&mut hub);
    let clock = Clock {
        mono_ms: 1,
        wall_ms: hub.now,
    };
    let mut todo = step(&mut state, Event::SignedIn, clock);
    while let Some(effect) = todo.pop() {
        let event = match effect {
            Effect::OpenStream { conn, .. } => Event::Bytes {
                conn,
                bytes: hub.greet(None).0.into(),
            },
            Effect::Read { id, path } => {
                let (status, body) = hub.answer(&path);
                let retry_after_seconds = None;
                let reply = Reply {
                    status,
                    retry_after_seconds,
                    body,
                };
                Event::Answered {
                    id,
                    reply: Ok(reply),
                }
            }
            _ => continue,
        };
        todo.extend(step(&mut state, event, clock));
    }
    state.picture()
}

#[test]
fn the_tray_shows_the_worst_of_what_is_known_and_never_a_false_calm() {
    use hw_state::Connection::*;

    let calm = |hub: &mut fake::Hub| hub.alerts.clear();
    assert_eq!(hub::health(&shown(calm)), (Health::Ok, 0));
    assert_eq!(hub::health(&shown(|_| {})), (Health::Crit, 2));
    for (status, expected) in [
        ("warn", Health::Warn),
        ("crit", Health::Crit),
        ("new", Health::Warn),
    ] {
        let sick = shown(|hub| {
            calm(hub);
            hub.servers.first_entry().unwrap().get_mut().status = status;
        });
        assert_eq!(hub::health(&sick), (expected, 0), "{status}");
    }
    let cut_off = shown(|hub| {
        calm(hub);
        hub.offline = true;
    });
    assert_eq!(hub::health(&cut_off), (Health::Warn, 0));
    for connection in [SignedOut, Loading, Stale, Offline, SessionEnded, HubTooOld] {
        let mut picture = Picture::clone(&shown(calm));
        picture.connection = connection;
        assert_eq!(
            hub::health(&picture),
            (Health::Offline, 0),
            "{connection:?}"
        );
    }
    let mut rt = running(Credentials::memory());
    rt.state.hear(News::Picture(shown(|_| {})));
    assert_eq!((rt.state.health, rt.state.open), (Health::Crit, 2));
}

#[test]
fn an_incident_becomes_a_notice_and_many_become_one() {
    let (post, posted) = mpsc::channel();
    let (gone, withdrawn) = mpsc::channel();
    let notices = Notices::start(
        move |one| post.send(one.clone()).is_ok(),
        move |id| gone.send(id.to_owned()).unwrap(),
    );
    let mut rt = running_with(Credentials::memory(), Prefs::memory(), notices);
    let wait = Duration::from_secs(5);
    let picture = shown(|hub| (0..3).for_each(|_| hub.open_alert()));
    let open = picture.data.as_ref().unwrap().open.items.clone();
    rt.state.hear(News::Notify(Rung::Incident(open[0].clone())));
    let one = posted.recv_timeout(wait).unwrap();
    assert_eq!((one.id.as_str(), one.body.as_str()), ("inc_004", "l"));
    assert!(one.urgent && one.can_acknowledge);
    rt.state
        .hear(News::Notify(Rung::Summary { incidents: open }));
    let many = posted.recv_timeout(wait).unwrap();
    assert_eq!(many.title, "5 incidents are open");
    assert_eq!(many.body, "inc_004\ninc_005\ninc_006\nand 2 more");
    assert!(!many.can_acknowledge);
    rt.state
        .hear(News::Withdraw(Subject::Incident("inc_004".into())));
    rt.state.hear(News::Withdraw(Subject::Summary));
    rt.state.hear(News::Notify(Rung::SessionEnded));
    rt.state.hear(News::Withdraw(Subject::SessionEnded));
    let ended = posted.recv_timeout(wait).unwrap();
    assert!(ended.title.contains("session ended") && !ended.can_acknowledge);
    assert_eq!(withdrawn.recv_timeout(wait).unwrap(), "inc_004");
    assert_eq!(withdrawn.recv_timeout(wait).unwrap(), "summary");
    assert_eq!(withdrawn.recv_timeout(wait).unwrap(), "session");

    let mut viewer = Picture::clone(&picture);
    let data = viewer.data.as_mut().unwrap();
    Arc::make_mut(&mut data.me).permissions.can_write = false;
    let incident = data.open.items[0].clone();
    rt.state.hear(News::Picture(viewer.into()));
    rt.state.hear(News::Notify(Rung::Incident(incident)));
    assert!(!posted.recv_timeout(wait).unwrap().can_acknowledge);

    for (outcome, says) in [
        (Outcome::Done(None), None),
        (Outcome::Unknown, Some("did not answer")),
        (
            Outcome::Refused(Failure {
                status: 403,
                code: "forbidden".into(),
                message: "No.".into(),
                retry_after_seconds: None,
            }),
            Some("No."),
        ),
    ] {
        let write = Write::Acknowledge("inc_005".into());
        rt.state.hear(News::Acted { write, outcome });
        let said = posted.recv_timeout(Duration::from_millis(300)).ok();
        assert_eq!(said.is_some(), says.is_some());
        if let (Some(said), Some(says)) = (said, says) {
            assert_eq!(said.title, "Not acknowledged: inc_005");
            assert!(said.body.contains(says), "{}", said.body);
        }
    }
}

#[test]
fn a_notice_that_nobody_took_is_sent_again_unless_it_is_over() {
    let (post, tried) = mpsc::channel();
    let taken = Arc::new(AtomicU32::new(0));
    let takes = taken.clone();
    let notices = Notices::start(
        move |one| {
            post.send(one.id.clone()).unwrap();
            takes.load(Ordering::Relaxed) == 1
        },
        |_| {},
    );
    let notice = |id: &str| {
        Say::Post(Notice {
            id: id.into(),
            title: "t".into(),
            body: "b".into(),
            urgent: false,
            can_acknowledge: true,
        })
    };
    let wait = Duration::from_secs(5);
    notices.say(notice("one"));
    assert_eq!(tried.recv_timeout(wait).unwrap(), "one");
    notices.say(notice("two"));
    notices.say(Say::Withdraw("one".into()));
    while tried.recv_timeout(wait).unwrap() == "one" {}
    assert_eq!(tried.recv_timeout(wait).unwrap(), "two");
    taken.store(1, Ordering::Relaxed);
    assert_eq!(tried.recv_timeout(wait).unwrap(), "two");
    assert!(tried.recv_timeout(Duration::from_secs(3)).is_err());
}

#[test]
fn what_went_wrong_with_signing_in_or_out_is_said_on_the_page() {
    let mut rt = running(Credentials::memory());
    rt.state.hear(News::SignInFailed {
        address: HUB.parse().unwrap(),
        fault: Fault::Certificate(Distrust::Expired),
    });
    assert!(rt.state.sign_in_says().contains("expired"));
    keep(&mut rt, SESSION);
    rt.state.hear(News::SignedIn);
    assert!(rt.state.sign_in_says().starts_with("Signed in to"));
    rt.state.hear(News::SignedOut { hub_knows: false });
    assert!(rt.state.sign_in_says().contains("did not hear"));
    rt.state.hear(News::SignedOut { hub_knows: true });
    assert!(rt.state.sign_in_says().starts_with("Signed in to"));
}

#[test]
fn a_signal_is_handed_to_the_app_and_does_not_kill_it() {
    let (sent, told) = mpsc::channel();
    on_signal(move || sent.send(()).unwrap());
    signal_hook::low_level::raise(signal_hook::consts::SIGTERM).unwrap();
    told.recv_timeout(Duration::from_secs(5)).unwrap();
}

#[test]
fn each_wallet_trouble_has_its_own_words_and_a_way_to_try_again() {
    let cases = [
        (CredentialError::Unsupported, false, "No wallet answers."),
        (CredentialError::Unsupported, true, "No wallet answers."),
        (CredentialError::Denied, false, "The wallet refused."),
        (CredentialError::Denied, true, "The wallet stayed locked,"),
        (CredentialError::Failed("boom".into()), false, "boom"),
    ];
    for (error, locked, words) in cases {
        let sign_in = SignIn::trouble(error, locked);
        assert!(
            sign_in.says().contains(words),
            "{sign_in:?}: {}",
            sign_in.says()
        );
        let mut rt = running(Credentials::memory());
        until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Absent));
        rt.state.wallet.sign_in = sign_in;
        rt.frame(9.0);
        assert!(rt.find("sign-out").is_none());
        rt.click("retry");
        until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Absent));
    }
    assert_ne!(
        SignIn::Asking { locked: true }.says(),
        SignIn::Asking { locked: false }.says()
    );
}

#[test]
fn the_theme_and_start_at_login_are_chosen_on_the_page() {
    let mut rt = running(Credentials::memory());
    rt.click("Light");
    assert_eq!(rt.state.settings.theme(), Theme::Light);
    rt.click("Dark");
    assert_eq!(rt.state.settings.theme(), Theme::Dark);
    rt.click("login");
    until(&mut rt, |d| d.settings.start_at_login());
    rt.frame(9.0);
    rt.click("login");
    until(&mut rt, |d| !d.settings.start_at_login());
    assert_eq!(rt.state.login_trouble, None);
}

#[test]
fn a_start_for_the_tray_opens_no_window_also_when_the_app_already_runs() {
    let args = |list: &[&str]| {
        list.iter()
            .map(std::ffi::OsString::from)
            .collect::<Vec<_>>()
    };
    assert!(stays_in_the_tray(args(&["--tray"])));
    assert!(!stays_in_the_tray(args(&[])));
    assert!(!stays_in_the_tray(args(&["hostwatch://incident/x"])));
}
