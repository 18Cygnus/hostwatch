use std::{
    collections::HashMap,
    sync::{Arc, Mutex},
    time::{Duration, SystemTime, UNIX_EPOCH},
};

use serde_json::{Value, json};
use tokio::{
    io::{AsyncBufReadExt, AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, BufReader},
    net::TcpListener,
    time::sleep,
};

use tokio_rustls::TlsAcceptor;

use crate::hub::Hub;

trait Wire: AsyncRead + AsyncWrite + Unpin + Send {}

impl<T: AsyncRead + AsyncWrite + Unpin + Send> Wire for T {}

pub const PASSWORD: &str = "TESTTESTTEST-not-a-secret";

#[derive(Clone, Debug)]
pub struct Request {
    pub method: String,
    pub path: String,
    pub headers: HashMap<String, String>,
    pub body: String,
}

#[derive(Clone, Debug, PartialEq)]
pub enum Mode {
    Hub,
    Portal { status: u16 },
    Json(&'static str),
    Redirect(String),
    Buffering,
    Starting,
    CutWrites,
    TooMany { seconds: u64 },
}

pub struct World {
    pub hub: Hub,
    pub mode: Mode,
    pub seen: Vec<Request>,
    pub cookie: String,
    pub password: String,
    pub next_cookie: Option<String>,
    pub connections: usize,
    pub frozen_up_to: usize,
    pub streams_end: usize,
}

#[derive(Clone)]
pub struct Fake {
    pub origin: String,
    pub world: Arc<Mutex<World>>,
}

fn now() -> i64 {
    let since = SystemTime::now().duration_since(UNIX_EPOCH).unwrap();
    since.as_millis() as i64
}

fn answer(status: u16, headers: &str, body: &str) -> Vec<u8> {
    let kind = if headers.to_lowercase().contains("content-type") {
        ""
    } else {
        "Content-Type: application/json\r\n"
    };
    let length = body.len();
    format!("HTTP/1.1 {status} X\r\n{kind}{headers}Content-Length: {length}\r\n\r\n{body}").into()
}

fn problem(status: u16, code: &str) -> String {
    json!({ "code": code, "request_id": "req_TEST", "title": code, "status": status }).to_string()
}

impl Fake {
    pub async fn start() -> Self {
        Self::start_behind(None).await
    }

    pub async fn start_behind(tls: Option<TlsAcceptor>) -> Self {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let scheme = if tls.is_some() { "https" } else { "http" };
        let origin = format!("{scheme}://{}", listener.local_addr().unwrap());
        let world = World {
            hub: Hub::new(),
            mode: Mode::Hub,
            seen: vec![],
            cookie: "hw_session=TESTONE".into(),
            password: PASSWORD.into(),
            next_cookie: None,
            connections: 0,
            frozen_up_to: 0,
            streams_end: 0,
        };
        let fake = Self {
            origin,
            world: Arc::new(Mutex::new(world)),
        };
        let serving = fake.clone();
        tokio::spawn(async move {
            while let Ok((stream, _)) = listener.accept().await {
                let connection = serving.with(|world| {
                    world.connections += 1;
                    world.connections
                });
                let (serving, tls) = (serving.clone(), tls.clone());
                tokio::spawn(async move {
                    match tls {
                        None => serving.serve(stream, connection).await,
                        Some(tls) => {
                            let stream = tls.accept(stream).await.ok()?;
                            serving.serve(stream, connection).await
                        }
                    }
                });
            }
        });
        fake
    }

    pub fn with<T>(&self, change: impl FnOnce(&mut World) -> T) -> T {
        change(&mut self.world.lock().unwrap())
    }

    pub fn become_(&self, mode: Mode) {
        self.with(|world| {
            world.mode = mode;
            world.streams_end += 1;
        });
    }

    pub fn requests(&self, method: &str, path: &str) -> Vec<Request> {
        let wanted = |one: &&Request| one.method == method && one.path.contains(path);
        self.with(|world| world.seen.iter().filter(wanted).cloned().collect())
    }

    fn is_frozen(&self, connection: usize) -> bool {
        self.with(|world| connection <= world.frozen_up_to)
    }

    async fn serve(self, stream: impl Wire, connection: usize) -> Option<()> {
        let mut stream = BufReader::new(stream);
        loop {
            let request = read(&mut stream).await?;
            while self.is_frozen(connection) {
                sleep(Duration::from_millis(50)).await;
            }
            let mode = self.with(|world| {
                world.seen.push(request.clone());
                world.hub.now = now();
                world.mode.clone()
            });
            let writes = request.method != "GET";
            let portal = "Content-Type: text/html\r\n";
            let said = match mode {
                Mode::CutWrites if writes => return None,
                Mode::Portal { status } => {
                    answer(status, portal, "<html>Welcome to the hotel</html>")
                }
                Mode::Json(body) => answer(200, "", body),
                Mode::Redirect(to) => answer(302, &format!("Location: {to}\r\n"), ""),
                Mode::Starting => answer(503, "Retry-After: 5\r\n", &problem(503, "unavailable")),
                Mode::TooMany { seconds } => answer(
                    429,
                    &format!("Retry-After: {seconds}\r\n"),
                    &problem(429, "rate_limited"),
                ),
                _ if request.path == "/api/v1/stream" && self.knows(&request) => {
                    return self.feed(stream, &request, connection).await;
                }
                _ => self.with(|world| said_by_the_hub(world, &request)),
            };
            stream.write_all(&said).await.ok()?;
        }
    }

    fn knows(&self, request: &Request) -> bool {
        self.with(|world| {
            request.headers.get("cookie") == Some(&world.cookie) && !world.hub.revoked
        })
    }

    async fn feed(
        &self,
        mut stream: BufReader<impl Wire>,
        request: &Request,
        connection: usize,
    ) -> Option<()> {
        if self.with(|world| world.mode == Mode::Buffering) {
            sleep(Duration::from_secs(300)).await;
        }
        let seen = request.headers.get("last-event-id");
        let seen = seen.and_then(|id| id.parse().ok());
        let (hello, mut cursor) = self.with(|world| world.hub.greet(seen));
        let head =
            "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nConnection: close\r\n\r\n";
        stream.write_all(head.as_bytes()).await.ok()?;
        stream.write_all(hello.as_bytes()).await.ok()?;
        let ending = self.with(|world| world.streams_end);
        loop {
            sleep(Duration::from_millis(20)).await;
            if self.is_frozen(connection) {
                continue;
            }
            if self.with(|world| world.streams_end != ending || world.hub.revoked) {
                return None;
            }
            for (id, text) in self.with(|world| world.hub.after(cursor)) {
                stream.write_all(text.as_bytes()).await.ok()?;
                cursor = id;
            }
        }
    }
}

fn said_by_the_hub(world: &mut World, request: &Request) -> Vec<u8> {
    let path = request.path.as_str();
    match (request.method.as_str(), path) {
        (_, "/api/v1/setup/status") => {
            return answer(200, "", r#"{"needs_setup":false,"version":"0.1.2"}"#);
        }
        (_, "/api/v1/auth/login") => {
            let sent: Value = serde_json::from_str(&request.body).unwrap();
            if sent["password"] != world.password {
                return answer(401, "", &problem(401, "invalid_credentials"));
            }
            let cookie = format!("Set-Cookie: {}; Path=/; HttpOnly\r\n", world.cookie);
            return answer(200, &cookie, r#"{"csrf_token":"csrf-of-login"}"#);
        }
        _ => {}
    }
    if request.headers.get("cookie") != Some(&world.cookie) {
        return answer(401, "", &problem(401, "unauthenticated"));
    }
    if path == "/api/v1/auth/logout" {
        world.hub.revoked = true;
        return answer(204, "Set-Cookie: hw_session=; Max-Age=0\r\n", "");
    }
    if request.method != "GET" {
        let (status, body) = world.hub.write(path);
        let mut headers = String::new();
        if let Some(next) = world.next_cookie.take() {
            headers = format!("Set-Cookie: {next}; Path=/\r\n");
            world.cookie = next;
        }
        return answer(status, &headers, &body);
    }
    let (status, mut body) = world.hub.answer(path);
    if path == "/api/v1/me" && status == 200 {
        let mut me: Value = serde_json::from_str(&body).unwrap();
        me["csrf_token"] = "csrf-of-me".into();
        body = me.to_string();
    }
    if path.starts_with("/api/v1/hosts?") && status == 200 {
        let tag = format!(
            "W/\"{:x}\"",
            body.len() * 31 + body.bytes().map(usize::from).sum::<usize>()
        );
        if request.headers.get("if-none-match") == Some(&tag) {
            return answer(304, &format!("ETag: {tag}\r\n"), "");
        }
        return answer(200, &format!("ETag: {tag}\r\n"), &body);
    }
    answer(status, "", &body)
}

async fn read(stream: &mut BufReader<impl Wire>) -> Option<Request> {
    let mut lines = vec![];
    loop {
        let mut line = vec![];
        if stream.read_until(b'\n', &mut line).await.ok()? == 0 {
            return None;
        }
        let Ok(line) = String::from_utf8(line) else {
            let refusal = b"HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\nClient sent an HTTPS request to an HTTP server.\n";
            stream.write_all(refusal).await.ok()?;
            return None;
        };
        if line.trim().is_empty() {
            break;
        }
        lines.push(line.trim().to_owned());
    }
    let mut first = lines[0].split(' ').map(str::to_owned);
    let (method, path) = (first.next()?, first.next()?);
    let headers: HashMap<_, _> = lines[1..]
        .iter()
        .filter_map(|line| line.split_once(": "))
        .map(|(name, value)| (name.to_lowercase(), value.to_owned()))
        .collect();
    let length = headers
        .get("content-length")
        .map_or(0, |n| n.parse().unwrap());
    let mut body = vec![0; length];
    stream.read_exact(&mut body).await.ok()?;
    Some(Request {
        method,
        path,
        headers,
        body: String::from_utf8(body).unwrap(),
    })
}
