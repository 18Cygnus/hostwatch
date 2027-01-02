use std::{fs, sync::atomic::AtomicUsize, sync::atomic::Ordering::Relaxed};

use tokio::{
    io::{AsyncBufReadExt, AsyncWriteExt, BufReader},
    net::{TcpListener, TcpStream},
    time::sleep,
};

use super::*;

const HEAD: &str = "HTTP/1.1 200 OK\r\nContent-Type:";

async fn serve(stream: TcpStream) -> Option<()> {
    let mut stream = BufReader::new(stream);
    loop {
        let mut request = String::new();
        while !request.ends_with("\r\n\r\n") {
            if stream.read_line(&mut request).await.ok()? == 0 {
                return None;
            }
        }
        if request.starts_with("GET /api/v1/stream ") {
            let answer = format!("{HEAD} text/event-stream\r\n\r\n:hello\n\n");
            stream.write_all(answer.as_bytes()).await.ok()?;
            return None;
        }
        let answer = format!("{HEAD} application/json\r\nContent-Length: 2\r\n\r\n{{}}");
        stream.write_all(answer.as_bytes()).await.ok()?;
    }
}

async fn linked() -> (Engine<impl Fn(News)>, Arc<AtomicUsize>) {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = format!("http://{}", listener.local_addr().unwrap());
    let accepted = Arc::new(AtomicUsize::new(0));
    let count = accepted.clone();
    tokio::spawn(async move {
        while let Ok((stream, _)) = listener.accept().await {
            count.fetch_add(1, Relaxed);
            tokio::spawn(serve(stream));
        }
    });
    let mut engine = Engine::new(|_| {});
    let entry = Entry {
        cookie: Secret::from("hw_session=TEST".to_owned()),
        csrf: Secret::default(),
    };
    engine.link = Some(Link::new(address.parse().unwrap(), entry));
    (engine, accepted)
}

async fn read_one(engine: &mut Engine<impl Fn(News)>, id: u32) {
    engine.perform(Effect::Read {
        id,
        path: "/api/v1/me".into(),
    });
    loop {
        let arrived = engine.arrived.recv().await.unwrap();
        let is_answer = matches!(arrived, Arrived::Answer { got: Ok(_), .. });
        engine.take_in(arrived);
        if is_answer {
            return;
        }
    }
}

fn held() -> (usize, usize) {
    let count = |folder: &str| fs::read_dir(folder).map_or(0, Iterator::count);
    (count("/dev/fd"), count("/proc/self/task"))
}

#[tokio::test]
async fn connections_are_used_again_until_they_may_be_dead() {
    let (mut engine, accepted) = linked().await;
    read_one(&mut engine, 1).await;
    read_one(&mut engine, 2).await;
    assert_eq!(accepted.load(Relaxed), 1);
    engine.perform(Effect::DropConnections);
    read_one(&mut engine, 3).await;
    assert_eq!(accepted.load(Relaxed), 2);
}

#[tokio::test]
async fn a_thousand_disconnects_leave_no_socket_and_no_thread_behind() {
    let (mut engine, accepted) = linked().await;
    let mut before = (0, 0);
    for n in 1..=1_010 {
        engine.perform(Effect::OpenStream {
            conn: n,
            last_event_id: None,
        });
        while !matches!(
            engine.arrived.recv().await,
            Some(Arrived::Stream(Event::StreamEnded {
                status: Some(200),
                ..
            }))
        ) {}
        read_one(&mut engine, n).await;
        if n == 10 {
            sleep(Duration::from_millis(200)).await;
            before = held();
        }
    }
    assert!(accepted.load(Relaxed) >= 2_000);
    sleep(Duration::from_millis(500)).await;
    let after = held();
    assert!(
        after.0 <= before.0 + 2 && after.1 <= before.1,
        "sockets and threads went from {before:?} to {after:?}"
    );
    assert!(engine.asked.is_empty(), "{} are kept", engine.asked.len());
}

#[tokio::test]
async fn a_network_that_changes_or_comes_back_is_looked_at_again() {
    let (mut engine, _) = linked().await;
    engine.step(Event::SignedIn);
    let mut last = engine.stream.as_ref().unwrap().id();
    let mut is_opened_again = |engine: &Engine<_>| {
        let id = engine.stream.as_ref().unwrap().id();
        std::mem::replace(&mut last, id) != id
    };
    engine.here = || [None, None];
    engine.tick();
    assert!(!is_opened_again(&engine), "a network that is gone");
    engine.here = || [Some([192, 0, 2, 7].into()), None];
    engine.tick();
    assert!(is_opened_again(&engine), "a network that is back");
    engine.tick();
    assert!(!is_opened_again(&engine), "the same network");
    engine.here = || [Some([192, 0, 2, 8].into()), None];
    engine.tick();
    assert!(is_opened_again(&engine), "another network");
}
