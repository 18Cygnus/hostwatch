#![cfg(target_os = "linux")]

#[path = "../../hw-core/tests/net/app.rs"]
#[allow(dead_code)]
mod app;

use std::time::{Duration, Instant};

use app::{App, SOON};
use hw_core::{Fault, News};
use hw_lab::{EMAIL, LabHub, PASSWORD, SERVERS, binary};
use hw_state::{Connection, Notice, Outcome, Write};
use reqwest::Client;
use serde_json::{Value, json};

const OTHER: &str = "TESTTESTTEST-another-one";

async fn answers(url: &str) {
    let start = Instant::now();
    let client = Client::new();
    while client.get(url).send().await.is_err() {
        assert!(start.elapsed() < Duration::from_secs(30), "no hub");
        tokio::time::sleep(Duration::from_millis(20)).await;
    }
}

async fn is_ended(app: &mut App) {
    app.hear(SOON, |_, news| {
        assert!(!matches!(news, News::Forget { .. }));
        matches!(news, News::Notify(Notice::SessionEnded)).then_some(())
    })
    .await;
    assert_eq!(app.picture.connection, Connection::SessionEnded);
    assert!(app.picture.data.is_some());
}

async fn desktops(lab: &LabHub) -> usize {
    let sessions = lab.admin.get("/me/sessions").await.unwrap();
    let agents = sessions["items"].as_array().unwrap().iter();
    let is_app = |one: &&Value| {
        let agent = one["user_agent"].as_str().unwrap_or_default();
        agent.starts_with("hostwatch-desktop/")
    };
    agents.filter(is_app).count()
}

async fn the_app_lives_with(wanted: &str) {
    let mut lab = LabHub::start(&binary::obtain(wanted).unwrap())
        .await
        .unwrap();
    let mut app = App::new();
    app.sign_in(&lab.url, "not-the-password");
    assert_eq!(app.fault().await, Fault::WrongPassword);
    let https = lab.url.replace("http://", "https://");
    app.sign_in(&https, PASSWORD);
    assert_eq!(app.fault().await, Fault::NotHttps);
    app.sign_in_as(&lab.url, EMAIL, PASSWORD);
    app.until(SOON, Connection::Live).await;
    assert_eq!(
        app.picture.data.as_ref().unwrap().hosts.len(),
        SERVERS.len()
    );
    assert_eq!(desktops(&lab).await, 1);

    lab.open_incident(SERVERS[1]).await.unwrap();
    let start = Instant::now();
    let incident = app
        .hear(SOON, |_, news| match news {
            News::Notify(Notice::Incident(incident)) => Some(incident.clone()),
            _ => None,
        })
        .await;
    println!("{wanted}: rang {:?} after the hub knew", start.elapsed());
    assert_eq!(incident.host.as_ref().unwrap().name, SERVERS[1]);
    app.core.act(Write::Acknowledge(incident.id.clone()));
    let outcome = app.outcome(SOON).await;
    assert!(matches!(outcome, Outcome::Done(Some(_))), "{outcome:?}");
    let path = format!("/incidents/{}", incident.id);
    let found = lab.admin.get(&path).await.unwrap();
    assert_eq!(found["incident"]["status"], "ack", "{found}");

    for away in [2, 12] {
        let started_at = app.picture.data.as_ref().unwrap().hub.started_at;
        lab.stop_hub().unwrap();
        tokio::time::sleep(Duration::from_secs(away)).await;
        lab.start_hub().unwrap();
        answers(&lab.url).await;
        let start = Instant::now();
        app.hear(SOON, |app, _| {
            let is_new = app.picture.data.as_ref()?.hub.started_at != started_at;
            (is_new && app.picture.connection == Connection::Live).then_some(())
        })
        .await;
        println!("{wanted}: live {:?} after a restart", start.elapsed());
    }

    app.core.sign_out();
    app.hear(SOON, |_, news| {
        matches!(news, News::SignedOut { hub_knows: true }).then_some(())
    })
    .await;
    assert_eq!(desktops(&lab).await, 0);

    app.sign_in_as(&lab.url, EMAIL, PASSWORD);
    app.until(SOON, Connection::Live).await;
    let change = json!({ "current_password": PASSWORD, "new_password": OTHER });
    lab.admin.post("/me/password", change).await.unwrap();
    is_ended(&mut app).await;
    lab.admin.sign_in(EMAIL, OTHER).await.unwrap();

    let invite = json!({ "role": "admin", "email": "second@example.test" });
    let invite = lab.admin.post("/invites", invite).await.unwrap();
    let accept = json!({
        "token": invite["secret"], "display_name": "Second", "password": PASSWORD,
    });
    let second = lab.admin.post("/invites/accept", accept).await.unwrap();
    app.sign_in_as(&lab.url, "second@example.test", PASSWORD);
    app.until(SOON, Connection::Live).await;
    let id = second["user"]["id"].as_str().unwrap();
    let path = format!("/users/{id}");
    let disabled = json!({ "disabled": true });
    lab.admin.patch(&path, disabled).await.unwrap();
    is_ended(&mut app).await;
    app.sign_in_as(&lab.url, "second@example.test", PASSWORD);
    assert_eq!(app.fault().await, Fault::WrongPassword);

    app.sign_in_as(&lab.url, EMAIL, OTHER);
    app.until(SOON, Connection::Live).await;
    lab.stop_hub().unwrap();
    let reset = ["user", "reset-password", "--email", EMAIL];
    lab.run(&reset, PASSWORD).unwrap();
    lab.start_hub().unwrap();
    answers(&lab.url).await;
    is_ended(&mut app).await;
    app.sign_in_as(&lab.url, EMAIL, PASSWORD);
    app.until(SOON, Connection::Live).await;
}

#[tokio::test]
async fn the_app_lives_with_the_oldest_supported_hub() {
    the_app_lives_with("0.1.1").await;
}

#[tokio::test]
async fn the_app_lives_with_hub_0_1_2() {
    the_app_lives_with("0.1.2").await;
}

#[tokio::test]
#[ignore = "builds main"]
async fn the_app_lives_with_main() {
    the_app_lives_with("main").await;
}
